package oauth

import (
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Client struct {
	ID, Name           string
	Redirects, Scopes  []string
	Status, Owner      string
	Revision           int64
	Description        string
	MinTrust           int
	RejectReason       string
	Total              int64
	LegacyOptionalPKCE bool
	CreatedAt          time.Time
}

const PageSize = 20

var ErrEmailScope = errors.New("站点暂未开放邮箱授权，请取消选择邮箱地址。")

type Grant struct {
	Total                 int64
	ClientID, Name, Scope string
	Revoked, Available    bool
	CreatedAt             *time.Time
	LastUsed              *time.Time
	AccountIdentity       bool
}

func (c Client) RedirectText() string     { return strings.Join(c.Redirects, "\n") }
func (c Client) Allows(scope string) bool { return slices.Contains(c.Scopes, scope) }
func (g Grant) Scopes() []string          { return strings.Fields(g.Scope) }

func (c Client) AllowsChallenge(challenge string) bool {
	return challengePattern.MatchString(challenge) || challenge == "" && c.LegacyOptionalPKCE
}

func (c Client) AllowsRequest(r Request, email bool) bool {
	for _, scope := range strings.Fields(r.Scope) {
		if !c.Allows(scope) || scope == "email" && !email {
			return false
		}
	}
	return true
}

func (c Client) Valid() bool {
	if len(c.Name) == 0 || !validDescription(c.Name, 80) || !validDescription(c.Description, 255) || c.MinTrust < 0 || c.MinTrust > 4 || len(c.Redirects) < 1 || len(c.Redirects) > 10 || !validScopes(c.Scopes) {
		return false
	}
	for i, raw := range c.Redirects {
		if !SafeWebURL(raw, true) || slices.Contains(c.Redirects[:i], raw) {
			return false
		}
		u, _ := url.Parse(raw)
		if q, err := url.ParseQuery(u.RawQuery); err != nil || q.Has("code") || q.Has("error") || q.Has("state") {
			return false
		}
	}
	return true
}

func validDescription(value string, limit int) bool {
	return utf8.RuneCountInString(value) <= limit && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func Lists(ctx context.Context, pool *pgxpool.Pool, owner, page int64) ([]Client, error) {
	rows, err := pool.Query(ctx, `SELECT c.id,c.name,c.redirect_uris,c.scopes,c.status,u.username,c.revision,c.description,c.min_trust,c.reject_reason,count(*) OVER (),c.legacy_optional_pkce,c.created_at
        FROM oauth_clients c JOIN users u ON u.id=c.owner_id
        WHERE ($1::bigint=0 OR c.owner_id=$1) AND c.status<>'withdrawn'
        ORDER BY (c.status='pending') DESC,c.created_at DESC,c.id LIMIT $3 OFFSET $2`, owner, (page-1)*PageSize, PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Client])
}

func Grants(ctx context.Context, pool *pgxpool.Pool, user, page int64) ([]Grant, error) {
	rows, err := pool.Query(ctx, `SELECT count(*) OVER (),g.client_id,c.name,g.scope,g.revoked,c.status='active',g.created_at,g.last_used_at,g.account_identity
        FROM oauth_grants g JOIN oauth_clients c ON c.id=g.client_id
        WHERE g.user_id=$1 ORDER BY g.last_used_at DESC NULLS LAST,g.client_id LIMIT $3 OFFSET $2`, user, (page-1)*PageSize, PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Grant])
}

func ClientForRequest(ctx context.Context, pool *pgxpool.Pool, input Request) (Client, error) {
	var c Client
	err := pool.QueryRow(ctx, `SELECT id,name,redirect_uris,scopes,status,revision,description,min_trust,legacy_optional_pkce FROM oauth_clients WHERE id=$1`, input.ClientID).
		Scan(&c.ID, &c.Name, &c.Redirects, &c.Scopes, &c.Status, &c.Revision, &c.Description, &c.MinTrust, &c.LegacyOptionalPKCE)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (c.Status != "active" || !slices.Contains(c.Redirects, input.Redirect)) {
		return c, ErrUnavailable
	}
	return c, err
}

func SaveClient(ctx context.Context, tx pgx.Tx, owner int64, c Client) (string, string, error) {
	if !c.Allows("openid") {
		c.Scopes = append([]string{"openid"}, c.Scopes...)
	}
	if !c.Valid() || c.ID != "" && !ValidClientID(c.ID) {
		return "", "", ErrInvalid
	}
	var settings ApplicationSettings
	var trust int
	var email bool
	if err := tx.QueryRow(ctx, `SELECT oauth_application_settings, trust_level, oauth_email_enabled FROM site_settings JOIN users ON users.id=$1
		WHERE singleton AND NOT is_bot AND account_closed_at IS NULL FOR SHARE OF site_settings FOR NO KEY UPDATE OF users`, owner).Scan(&settings, &trust, &email); err != nil {
		return "", "", unavailable(err, ErrUnavailable)
	}
	if c.ID == "" && trust < settings.MinTrust {
		return "", "", ErrApplicationTrust
	}
	if !email && c.Allows("email") {
		if c.ID == "" {
			return "", "", ErrEmailScope
		}
		var alreadyConfigured bool
		err := tx.QueryRow(ctx, `SELECT 'email'=ANY(scopes) FROM oauth_clients
			WHERE id=$1 AND owner_id=$2 AND status IN ('pending','active','rejected') FOR NO KEY UPDATE`, c.ID, owner).Scan(&alreadyConfigured)
		if err != nil {
			return "", "", unavailable(err, ErrUnavailable)
		}
		if !alreadyConfigured {
			return "", "", ErrEmailScope
		}
	}
	status := "pending"
	if settings.AutoApprove {
		status = "active"
	}
	if c.ID != "" {
		update, err := tx.Exec(ctx, `UPDATE oauth_clients SET name=$3,redirect_uris=$4,scopes=$5,status=CASE WHEN status='rejected' THEN 'pending' ELSE $6 END,
            revision=revision+1,description=$7,min_trust=$8,reject_reason='',updated_at=now()
            WHERE id=$1 AND owner_id=$2 AND status IN ('pending','active','rejected')`, c.ID, owner, c.Name, c.Redirects, c.Scopes, status, c.Description, c.MinTrust)
		if err != nil {
			return "", "", err
		}
		if update.RowsAffected() == 0 {
			return "", "", ErrUnavailable
		}
		return c.ID, "", revoke(ctx, tx, c.ID, 0, true)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM oauth_clients WHERE owner_id=$1 AND status<>'withdrawn'`, owner).Scan(&count); err != nil {
		return "", "", err
	}
	if count >= 20 {
		return "", "", ErrLimit
	}
	id, secret := "nb_"+strings.ToLower(rand.Text()), "nbs_"+rand.Text()+rand.Text()
	_, err := tx.Exec(ctx, `INSERT INTO oauth_clients (id,owner_id,name,redirect_uris,scopes,secret_hash,status,description,min_trust,updated_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,now())`, id, owner, c.Name, c.Redirects, c.Scopes, Hash(secret), status, c.Description, c.MinTrust)
	return id, secret, err
}

func ChangeClient(ctx context.Context, tx pgx.Tx, user int64, id, action, reason string, admin bool) (string, error) {
	if !ValidClientID(id) || action == "reject" && !validDescription(reason, 255) {
		return "", ErrInvalid
	}
	if !admin && action == "revoke" {
		if _, err := tx.Exec(ctx, `SELECT id FROM oauth_clients WHERE id=$1 FOR NO KEY UPDATE`, id); err != nil {
			return "", err
		}
		return "", revoke(ctx, tx, id, user, true)
	}
	var status string
	var owner int64
	err := tx.QueryRow(ctx, `SELECT status,owner_id FROM oauth_clients WHERE id=$1 FOR NO KEY UPDATE`, id).Scan(&status, &owner)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (status == "withdrawn" || !admin && owner != user) {
		return "", ErrUnavailable
	}
	if err != nil {
		return "", err
	}
	var secret string
	if !admin && action == "rotate" && status != "disabled" {
		secret = "nbs_" + rand.Text() + rand.Text()
		_, err = tx.Exec(ctx, `UPDATE oauth_clients SET secret_hash=$2,revision=revision+1,updated_at=now() WHERE id=$1`, id, Hash(secret))
	} else {
		switch {
		case admin && action == "approve" && (status == "pending" || status == "disabled"):
			status = "active"
		case admin && action == "reject" && status == "pending":
			status = "rejected"
		case admin && action == "disable" && status == "active":
			status = "disabled"
		case !admin && action == "withdraw":
			status = "withdrawn"
		default:
			return "", ErrChanged
		}
		_, err = tx.Exec(ctx, `UPDATE oauth_clients SET status=$2,revision=revision+1,
            reject_reason=CASE WHEN $2='rejected' THEN $3 ELSE '' END,updated_at=now() WHERE id=$1`, id, status, reason)
	}
	if err != nil {
		return "", err
	}
	return secret, revoke(ctx, tx, id, 0, action == "withdraw")
}

func revoke(ctx context.Context, tx pgx.Tx, id string, user int64, consent bool) error {
	_, err := tx.Exec(ctx, `WITH codes AS (DELETE FROM oauth_codes WHERE client_id=$1 AND ($2::bigint=0 OR user_id=$2)),
        tokens AS (DELETE FROM oauth_tokens WHERE client_id=$1 AND ($2::bigint=0 OR user_id=$2))
        UPDATE oauth_grants SET revoked=true WHERE $3 AND client_id=$1 AND ($2::bigint=0 OR user_id=$2) AND NOT revoked`, id, user, consent)
	return err
}
