package pay

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"nextbuf/internal/plugins/oauth"
)

type Merchant struct {
	ID                                                            int64
	Name, Website, NotifyURL, ReturnURL, PublicKey, Status, Owner string
	Description, RejectReason, Currency                           string
	Rate, Fee                                                     *int64
	Total                                                         int64
}

type Overview struct {
	Applications, PaidOrders, Net int64
}

func MemberOverview(ctx context.Context, pool *pgxpool.Pool, owner int64) (Overview, error) {
	var overview Overview
	err := pool.QueryRow(ctx, `SELECT
        (SELECT count(*) FROM epay_merchants WHERE owner_id=$1 AND status<>'withdrawn'),
        count(*), COALESCE(sum(o.coins-o.fee),0)
        FROM epay_merchants m JOIN epay_orders o ON o.merchant_id=m.id
        WHERE m.owner_id=$1 AND o.paid_at IS NOT NULL`, owner).Scan(&overview.Applications, &overview.PaidOrders, &overview.Net)
	return overview, err
}

func (m Merchant) RateText() string {
	if m.Rate == nil {
		return ""
	}
	return Decimal(*m.Rate)
}
func (m Merchant) FeeText() string {
	if m.Fee == nil {
		return ""
	}
	return Decimal(*m.Fee)
}

func (m Merchant) Valid() bool {
	return m.Name != "" && text(m.Name, 80) && text(strings.ReplaceAll(m.Description, "\n", " "), 500) && m.Currency != "" && text(m.Currency, 16) && publicURL(m.Website) && SameOrigin(m.NotifyURL, m.Website) &&
		(m.ReturnURL == "" || SameOrigin(m.ReturnURL, m.Website)) && (m.PublicKey == "" || len(m.PublicKey) <= 4096 && ParsePublicKey(m.PublicKey) != nil) &&
		(m.Rate == nil || *m.Rate >= 1 && *m.Rate <= MaxRate) && (m.Fee == nil || *m.Fee >= 0 && *m.Fee <= 10000)
}

func Merchants(ctx context.Context, pool *pgxpool.Pool, owner, page int64) ([]Merchant, error) {
	rows, err := pool.Query(ctx, `SELECT m.id,m.name,m.website,m.notify_url,m.return_url,m.rsa_public_key,m.status,COALESCE(u.username,''),m.description,m.reject_reason,m.currency,m.rate,m.fee,count(*) OVER ()
        FROM epay_merchants m LEFT JOIN users u ON u.id=m.owner_id WHERE ($1::bigint=0 OR m.owner_id=$1) AND m.status<>'withdrawn'
        ORDER BY (m.status='pending') DESC,m.id DESC LIMIT $3 OFFSET $2`, owner, (page-1)*PageSize, PageSize)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Merchant])
}

func SaveMerchant(ctx context.Context, tx pgx.Tx, owner int64, trustLevel int, m Merchant, settings Settings, previousRSA string, updateRate, updateReturnURL bool) (int64, string, error) {
	if m.Currency == "" {
		m.Currency = "CNY"
	}
	if !m.Valid() {
		return 0, "", ErrInvalid
	}
	status := "pending"
	if settings.AutoApprove {
		status = "active"
	}
	if m.ID != 0 {
		var current Merchant
		err := tx.QueryRow(ctx, `SELECT rsa_public_key,return_url FROM epay_merchants WHERE id=$1 AND owner_id=$2
			AND status IN ('pending','active','rejected') FOR NO KEY UPDATE`, m.ID, owner).Scan(&current.PublicKey, &current.ReturnURL)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, "", ErrUnavailable
		}
		if err != nil {
			return 0, "", err
		}
		if current.RSAFingerprint() != previousRSA && current.PublicKey != m.PublicKey {
			return 0, "", ErrRSAConfirmation
		}
		if !updateReturnURL {
			m.ReturnURL = current.ReturnURL
			if m.ReturnURL != "" && !SameOrigin(m.ReturnURL, m.Website) {
				return 0, "", ErrInvalid
			}
		}
		result, err := tx.Exec(ctx, `UPDATE epay_merchants SET name=$3,website=$4,notify_url=$5,return_url=$6,rsa_public_key=$7,
			status=$8,description=$9,currency=$10,rate=CASE WHEN $11 THEN $12 ELSE rate END,reject_reason='',updated_at=now()
            WHERE id=$1 AND owner_id=$2 AND status IN ('pending','active','rejected')`, m.ID, owner, m.Name, m.Website, m.NotifyURL, m.ReturnURL, m.PublicKey, status, m.Description, m.Currency, updateRate, m.Rate)
		if err != nil {
			return 0, "", err
		}
		if result.RowsAffected() == 0 {
			return 0, "", ErrUnavailable
		}
		return m.ID, "", nil
	}
	if trustLevel < settings.MinTrust {
		return 0, "", ErrTrust
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM epay_merchants WHERE owner_id=$1 AND status<>'withdrawn'`, owner).Scan(&count); err != nil {
		return 0, "", err
	}
	if count >= 20 {
		return 0, "", ErrLimit
	}
	key := strings.ToLower(rand.Text() + rand.Text())
	err := tx.QueryRow(ctx, `INSERT INTO epay_merchants (owner_id,name,website,notify_url,return_url,signing_key,rsa_public_key,status,description,currency,rate,updated_at)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,now()) RETURNING id`, owner, m.Name, m.Website, m.NotifyURL, m.ReturnURL, key, m.PublicKey, status, m.Description, m.Currency, m.Rate).Scan(&m.ID)
	return m.ID, key, err
}

func (m Merchant) RSAFingerprint() string {
	if m.PublicKey == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(m.PublicKey))
	return hex.EncodeToString(digest[:])
}

func GenerateMerchantRSA(ctx context.Context, tx pgx.Tx, id, owner int64, replace string) (string, error) {
	var merchant Merchant
	err := tx.QueryRow(ctx, `SELECT rsa_public_key FROM epay_merchants WHERE id=$1 AND owner_id=$2
		AND status IN ('pending','active','rejected') FOR NO KEY UPDATE`, id, owner).Scan(&merchant.PublicKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrUnavailable
	}
	if err != nil {
		return "", err
	}
	if merchant.RSAFingerprint() != replace {
		return "", ErrRSAConfirmation
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}
	publicDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", err
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER})
	if _, err := tx.Exec(ctx, `UPDATE epay_merchants SET rsa_public_key=$2,updated_at=now() WHERE id=$1`, id, string(publicPEM)); err != nil {
		return "", err
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})), nil
}

func ChangeMerchant(ctx context.Context, tx pgx.Tx, actor, id int64, action string, admin bool, rate, fee *int64, reason string) (string, error) {
	var owner *int64
	var status string
	err := tx.QueryRow(ctx, `SELECT owner_id,status FROM epay_merchants WHERE id=$1 FOR NO KEY UPDATE`, id).Scan(&owner, &status)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (owner == nil || status == "withdrawn" || !admin && *owner != actor) {
		return "", ErrUnavailable
	}
	if err != nil {
		return "", err
	}
	if !admin && action == "rotate" && status != "disabled" {
		key := strings.ToLower(rand.Text() + rand.Text())
		_, err = tx.Exec(ctx, `UPDATE epay_merchants SET signing_key=$2,updated_at=now() WHERE id=$1`, id, key)
		return key, err
	}
	if admin && action == "terms" {
		if rate != nil && (*rate < 1 || *rate > MaxRate) || fee != nil && (*fee < 0 || *fee > 10000) {
			return "", ErrInvalid
		}
		_, err = tx.Exec(ctx, `UPDATE epay_merchants SET rate=$2,fee=$3,updated_at=now() WHERE id=$1`, id, rate, fee)
		return "", err
	}
	switch {
	case admin && action == "approve" && (status == "pending" || status == "disabled"):
		status = "active"
	case admin && action == "reject" && status == "pending":
		if !text(reason, 200) {
			return "", ErrInvalid
		}
		status = "rejected"
	case admin && action == "disable" && status == "active":
		status = "disabled"
	case !admin && action == "withdraw":
		var pending bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM epay_orders WHERE merchant_id=$1 AND paid_at IS NULL AND NOT closed)`, id).Scan(&pending); err != nil {
			return "", err
		}
		if pending {
			return "", ErrPendingOrders
		}
		status = "withdrawn"
	default:
		return "", ErrInvalid
	}
	_, err = tx.Exec(ctx, `UPDATE epay_merchants SET status=$2,reject_reason=CASE WHEN $2='rejected' THEN $3 ELSE '' END,updated_at=now() WHERE id=$1`, id, status, reason)
	return "", err
}

func SaveSettings(ctx context.Context, pool *pgxpool.Pool, s Settings, actor int64) error {
	if !s.Valid() {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if s.TreasuryUID != 0 {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM users WHERE id = $1 AND NOT is_bot AND account_closed_at IS NULL)`, s.TreasuryUID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrTreasury
			}
		}
		if s.Enabled {
			if err := CheckEnableRequirements(ctx, tx); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE site_settings SET epay_settings=$1 WHERE singleton`, s); err != nil {
			return err
		}
		return Event(ctx, tx, "epay_settings_changed", actor)
	})
}

func CheckEnableRequirements(ctx context.Context, tx pgx.Tx) error {
	var origin string
	var points bool
	err := tx.QueryRow(ctx, `SELECT site_origin,point_settings @> '{"enabled":true}' FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&origin, &points)
	if err == nil && (!points || !oauth.ValidIssuer(origin)) {
		return ErrConfiguration
	}
	return err
}

func LockSettings(ctx context.Context, tx pgx.Tx) (Settings, error) {
	var s Settings
	var enabled bool
	var origin string
	err := tx.QueryRow(ctx, `SELECT epay_settings,site_open AND point_settings @> '{"enabled":true}',site_origin
        FROM site_settings WHERE singleton FOR SHARE`).Scan(&s, &enabled, &origin)
	if err == nil && (!enabled || !s.Enabled || !oauth.ValidIssuer(origin)) {
		err = ErrUnavailable
	}
	return s, err
}

func Event(ctx context.Context, tx pgx.Tx, event string, actor int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type,node_id,topic_id,post_id,actor_id) VALUES ($1,0,0,0,$2)`, event, actor)
	return err
}

type merchantTerms struct {
	ID, Owner, Rate, Fee                                        int64
	Name, Website, NotifyURL, ReturnURL, Key, PublicKey, Status string
	Currency                                                    string
}

func terms(ctx context.Context, tx pgx.Tx, id int64, settings Settings) (merchantTerms, error) {
	var m merchantTerms
	err := tx.QueryRow(ctx, `SELECT id,COALESCE(owner_id,0),COALESCE(rate,$2),COALESCE(fee,$3),name,website,notify_url,return_url,signing_key,rsa_public_key,status,currency
        FROM epay_merchants WHERE id=$1 FOR SHARE`, id, settings.Rate, settings.Fee).
		Scan(&m.ID, &m.Owner, &m.Rate, &m.Fee, &m.Name, &m.Website, &m.NotifyURL, &m.ReturnURL, &m.Key, &m.PublicKey, &m.Status, &m.Currency)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (m.Owner == 0 || m.Status == "withdrawn") {
		return m, ErrUnavailable
	}
	return m, err
}

func (m merchantTerms) validKey(key string) bool {
	return key != "" && subtle.ConstantTimeCompare([]byte(key), []byte(m.Key)) == 1
}
