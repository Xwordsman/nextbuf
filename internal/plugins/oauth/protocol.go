package oauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const idTokenSeconds = 600

var ErrApplicationTrust = errors.New("达到设定的信任等级后才能申请应用。")

func LockEnabled(ctx context.Context, tx pgx.Tx, issuer string) error {
	_, err := lockIssuer(ctx, tx, issuer)
	return err
}

func lockIssuer(ctx context.Context, tx pgx.Tx, issuer string) (bool, error) {
	var email bool
	err := tx.QueryRow(ctx, `SELECT oauth_email_enabled FROM site_settings WHERE singleton AND oauth_enabled AND site_open AND site_origin=$1 FOR SHARE`, issuer).Scan(&email)
	return email, unavailable(err, ErrUnavailable)
}

func IssueCode(ctx context.Context, pool *pgxpool.Pool, issuer string, input Request, revision, user int64) (string, error) {
	code := "nbc_" + rand.Text() + rand.Text()
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		email, err := lockIssuer(ctx, tx, issuer)
		if err != nil {
			return err
		}
		var c Client
		err = tx.QueryRow(ctx, `SELECT redirect_uris,scopes,GREATEST(min_trust, (s.oauth_application_settings->>'min_authorize')::int),legacy_optional_pkce
			FROM oauth_clients CROSS JOIN site_settings s WHERE id=$1 AND status='active' AND revision=$2 AND s.singleton
			FOR SHARE OF oauth_clients`, input.ClientID, revision).Scan(&c.Redirects, &c.Scopes, &c.MinTrust, &c.LegacyOptionalPKCE)
		if err != nil {
			return unavailable(err, ErrChanged)
		}
		if !slices.Contains(c.Redirects, input.Redirect) || !c.AllowsRequest(input, email) || !c.AllowsChallenge(input.Challenge) {
			return ErrChanged
		}
		result, err := tx.Exec(ctx, `INSERT INTO oauth_subjects (client_id,user_id,subject)
			SELECT $1,id,$3 FROM users WHERE id=$2 AND NOT is_bot AND account_closed_at IS NULL
			AND COALESCE(suspended_until<=now(),true) AND (is_admin OR trust_level >= $4)
			ON CONFLICT (client_id,user_id) DO UPDATE SET subject=oauth_subjects.subject`, input.ClientID, user, "nb_"+strings.ToLower(rand.Text()), c.MinTrust)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return ErrUnavailable
		}
		accountIdentity := slices.Contains(strings.Fields(input.Scope), "openid")
		if _, err = tx.Exec(ctx, `INSERT INTO oauth_codes (hash,client_id,user_id,issuer,redirect_uri,scope,nonce,challenge,expires_at,account_identity)
            VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now()+interval '5 minutes',$9)`, Hash(code), input.ClientID, user, issuer, input.Redirect, input.Scope, input.Nonce, input.Challenge, accountIdentity); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO forum_events (event_type,node_id,topic_id,post_id,actor_id) VALUES ('oauth_authorized',0,0,0,$1)`, user)
		return err
	})
	return code, err
}

type ExchangeRequest struct {
	ClientID, Secret, Code, Redirect, Verifier string
}

type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
	IDToken     string `json:"id_token,omitempty"`
	Scope       string `json:"scope"`
}

type AvatarURL func(username, key string) string

func Exchange(ctx context.Context, pool *pgxpool.Pool, issuer string, input ExchangeRequest, avatar AvatarURL) (TokenResponse, error) {
	var out TokenResponse
	if !ValidClientID(input.ClientID) || input.Secret == "" || len(input.Secret) > 256 {
		return out, ErrClient
	}
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		email, err := lockIssuer(ctx, tx, issuer)
		if err != nil {
			return err
		}
		var secret []byte
		var optionalPKCE bool
		err = tx.QueryRow(ctx, `SELECT secret_hash,legacy_optional_pkce FROM oauth_clients WHERE id=$1 AND status='active' FOR SHARE`, input.ClientID).Scan(&secret, &optionalPKCE)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && subtle.ConstantTimeCompare(Hash(input.Secret), secret) != 1 {
			return ErrClient
		}
		if err != nil {
			return err
		}
		if !tokenPattern.MatchString(input.Code) && !(optionalPKCE && legacyCodePattern.MatchString(input.Code)) {
			return ErrGrant
		}
		var challenge string
		switch {
		case tokenPattern.MatchString(input.Verifier):
			challenge = base64url.EncodeToString(Hash(input.Verifier))
		case input.Verifier == "" && optionalPKCE:
		default:
			return ErrGrant
		}
		var user int64
		var scope, nonce string
		var accountIdentity bool
		err = tx.QueryRow(ctx, `DELETE FROM oauth_codes WHERE hash=$1 AND client_id=$2 AND redirect_uri=$3 AND challenge=$4 AND issuer=$5 AND expires_at>now()
			RETURNING user_id,scope,nonce,account_identity`, Hash(input.Code), input.ClientID, input.Redirect, challenge, issuer).Scan(&user, &scope, &nonce, &accountIdentity)
		if err != nil {
			return unavailable(err, ErrGrant)
		}
		if !email && slices.Contains(strings.Fields(scope), "email") {
			return ErrGrant
		}
		claims, err := userClaims(ctx, tx, input.ClientID, user, issuer, scope, accountIdentity, avatar)
		if err != nil {
			return unavailable(err, ErrGrant)
		}
		access := "nbt_" + rand.Text() + rand.Text()
		now := time.Now().UTC()
		var settings ApplicationSettings
		if err := tx.QueryRow(ctx, `SELECT oauth_application_settings FROM site_settings WHERE singleton`).Scan(&settings); err != nil {
			return err
		}
		lifetime := time.Duration(settings.AccessLifetimeMinutes()) * time.Minute
		if _, err = tx.Exec(ctx, `INSERT INTO oauth_tokens (hash,client_id,user_id,issuer,scope,expires_at,account_identity)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, Hash(access), input.ClientID, user, issuer, scope, now.Add(lifetime), accountIdentity); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO oauth_grants (client_id,user_id,scope,created_at,last_used_at,account_identity)
			VALUES ($1,$2,$3,now(),now(),$4) ON CONFLICT (client_id,user_id) DO UPDATE
			SET scope=EXCLUDED.scope,last_used_at=EXCLUDED.last_used_at,revoked=false,account_identity=EXCLUDED.account_identity`, input.ClientID, user, scope, accountIdentity); err != nil {
			return err
		}
		out = TokenResponse{AccessToken: access, TokenType: "Bearer", ExpiresIn: int(lifetime.Seconds()), Scope: scope}
		if slices.Contains(strings.Fields(scope), "openid") {
			claims["iss"], claims["aud"], claims["iat"], claims["exp"] = issuer, input.ClientID, now.Unix(), now.Unix()+idTokenSeconds
			claims["at_hash"] = base64url.EncodeToString(Hash(access)[:16])
			if nonce != "" {
				claims["nonce"] = nonce
			}
			out.IDToken, err = sign(ctx, tx, claims)
		}
		return err
	})
	return out, err
}

func UserInfo(ctx context.Context, pool *pgxpool.Pool, issuer, token string, avatar AvatarURL) (map[string]any, error) {
	if !tokenPattern.MatchString(token) {
		return nil, ErrToken
	}
	var claims map[string]any
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		email, err := lockIssuer(ctx, tx, issuer)
		if err != nil {
			return err
		}
		var client, scope string
		var user int64
		var accountIdentity bool
		err = tx.QueryRow(ctx, `SELECT t.client_id,t.user_id,t.scope,t.account_identity FROM oauth_tokens t JOIN oauth_clients c ON c.id=t.client_id
			WHERE t.hash=$1 AND t.issuer=$2 AND t.expires_at>now() AND c.status='active' FOR SHARE OF c`, Hash(token), issuer).Scan(&client, &user, &scope, &accountIdentity)
		if err != nil {
			return unavailable(err, ErrToken)
		}
		if !email && slices.Contains(strings.Fields(scope), "email") {
			return ErrToken
		}
		claims, err = userClaims(ctx, tx, client, user, issuer, scope, accountIdentity, avatar)
		if err != nil {
			return unavailable(err, ErrToken)
		}
		// Recheck after locking the client, since consent may have been revoked concurrently.
		result, err := tx.Exec(ctx, `UPDATE oauth_grants SET last_used_at=clock_timestamp()
			WHERE client_id=$1 AND user_id=$2 AND NOT revoked AND EXISTS (SELECT FROM oauth_tokens WHERE hash=$3)`, client, user, Hash(token))
		if err == nil && result.RowsAffected() == 0 {
			return ErrToken
		}
		return err
	})
	return claims, err
}

func userClaims(ctx context.Context, tx pgx.Tx, client string, user int64, issuer, scope string, accountIdentity bool, avatar AvatarURL) (map[string]any, error) {
	var subject, username, name, email, key, bio, website string
	var verified bool
	var level int
	var legacyUID *int64
	var registeredAt *time.Time
	err := tx.QueryRow(ctx, `SELECT s.subject,u.username,u.display_name,COALESCE(u.email,''),u.email_verified_at IS NOT NULL,
		COALESCE(u.avatar_key,''),u.trust_level,u.registered_at,s.legacy_uid,u.profile_bio,u.profile_website
		FROM oauth_subjects s JOIN users u ON u.id=s.user_id WHERE s.client_id=$1 AND s.user_id=$2 AND NOT u.is_bot
		AND u.account_closed_at IS NULL AND COALESCE(u.suspended_until<=now(),true)`, client, user).
		Scan(&subject, &username, &name, &email, &verified, &key, &level, &registeredAt, &legacyUID, &bio, &website)
	if err != nil {
		return nil, err
	}
	claims := map[string]any{"sub": subject}
	scopes := strings.Fields(scope)
	if legacyUID != nil {
		claims["id"], claims["uid"] = *legacyUID, *legacyUID
	}
	profile := slices.Contains(scopes, "profile")
	if accountIdentity || profile || legacyUID != nil {
		claims["username"], claims["preferred_username"] = username, username
	}
	if profile || legacyUID != nil {
		claims["name"], claims["nickname"] = name, name
	}
	if profile {
		claims["avatar"], claims["picture"] = issuer+avatar(username, key), issuer+avatar(username, key)
		claims["trust_level"] = level
		claims["bio"], claims["website"] = bio, website
		if registeredAt != nil {
			claims["registered_at"] = registeredAt.Unix()
		}
	}
	if slices.Contains(scopes, "email") && email != "" {
		claims["email"], claims["email_verified"] = email, verified
	}
	return claims, nil
}
