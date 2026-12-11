package oauth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var base64url = base64.RawURLEncoding

type ApplicationSettings struct {
	MinTrust      int  `json:"min_trust"`
	MinAuthorize  int  `json:"min_authorize"`
	AutoApprove   bool `json:"auto_approve"`
	AccessMinutes int  `json:"access_minutes"`
}

func (s ApplicationSettings) AccessLifetimeMinutes() int {
	if s.AccessMinutes == 0 {
		return 10
	}
	return s.AccessMinutes
}

func (ApplicationSettings) MaxAccessLifetimeMinutes() int { return 365 * 24 * 60 }

func SaveSettings(ctx context.Context, pool *pgxpool.Pool, enabled, email, rotate bool, settings ApplicationSettings) error {
	if !rotate && (settings.MinTrust < 0 || settings.MinTrust > 4 || settings.MinAuthorize < 0 || settings.MinAuthorize > 4 || settings.AccessLifetimeMinutes() < 1 || settings.AccessLifetimeMinutes() > settings.MaxAccessLifetimeMinutes()) {
		return ErrInvalid
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var origin string
		if err := tx.QueryRow(ctx, `SELECT site_origin FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&origin); err != nil {
			return err
		}
		if rotate {
			return writeSigningKey(ctx, tx, true)
		}
		if err := applyAvailability(ctx, tx, origin, enabled, email); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE site_settings SET oauth_enabled=$1,oauth_email_enabled=$2,oauth_application_settings=$3 WHERE singleton`, enabled, email, settings)
		return err
	})
}

func SetEnabled(ctx context.Context, tx pgx.Tx, enabled bool) (bool, error) {
	var origin string
	var current, email bool
	err := tx.QueryRow(ctx, `SELECT site_origin,oauth_enabled,oauth_email_enabled FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&origin, &current, &email)
	if err != nil || current == enabled {
		return false, err
	}
	if err := applyAvailability(ctx, tx, origin, enabled, email); err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE site_settings SET oauth_enabled=$1 WHERE singleton`, enabled)
	return err == nil, err
}

func applyAvailability(ctx context.Context, tx pgx.Tx, origin string, enabled, email bool) error {
	if enabled && !ValidIssuer(origin) {
		return ErrIssuer
	}
	if !enabled || !email {
		if _, err := tx.Exec(ctx, `WITH codes AS (DELETE FROM oauth_codes WHERE NOT $1 OR 'email'=ANY(string_to_array(scope,' ')))
			DELETE FROM oauth_tokens WHERE NOT $1 OR 'email'=ANY(string_to_array(scope,' '))`, enabled); err != nil {
			return err
		}
	}
	if enabled {
		return writeSigningKey(ctx, tx, false)
	}
	return nil
}

// The caller holds the site settings lock for both key initialization and rotation.
func writeSigningKey(ctx context.Context, tx pgx.Tx, rotate bool) error {
	if rotate {
		if _, err := tx.Exec(ctx, `UPDATE oauth_signing_keys SET private_key=NULL,retired_until=now()+interval '24 hours' WHERE private_key IS NOT NULL`); err != nil {
			return err
		}
	} else {
		var exists bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM oauth_signing_keys WHERE private_key IS NOT NULL)`).Scan(&exists)
		if err != nil || exists {
			return err
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO oauth_signing_keys (kid,private_key,modulus,exponent)
		VALUES ($1,$2,$3,$4)`, rand.Text(), x509.MarshalPKCS1PrivateKey(key), base64url.EncodeToString(key.N.Bytes()), base64url.EncodeToString(big.NewInt(int64(key.E)).Bytes()))
	return err
}

type JWK struct {
	Kid       string `json:"kid"`
	N         string `json:"n"`
	E         string `json:"e"`
	Type      string `json:"kty"`
	Use       string `json:"use"`
	Algorithm string `json:"alg"`
}

func Keys(ctx context.Context, pool *pgxpool.Pool) ([]JWK, error) {
	rows, err := pool.Query(ctx, `SELECT kid,modulus,exponent,'RSA','sig','RS256' FROM oauth_signing_keys WHERE private_key IS NOT NULL OR retired_until>now() ORDER BY private_key IS NULL,kid`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[JWK])
}

func sign(ctx context.Context, tx pgx.Tx, claims map[string]any) (string, error) {
	var kid string
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT kid,private_key FROM oauth_signing_keys WHERE private_key IS NOT NULL`).Scan(&kid, &raw); err != nil {
		return "", err
	}
	key, err := x509.ParsePKCS1PrivateKey(raw)
	if err != nil {
		return "", err
	}
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	message := base64url.EncodeToString(header) + "." + base64url.EncodeToString(payload)
	digest := sha256.Sum256([]byte(message))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return message + "." + base64url.EncodeToString(sig), nil
}

func Purge(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `WITH codes AS (DELETE FROM oauth_codes WHERE expires_at<=now()),
        tokens AS (DELETE FROM oauth_tokens WHERE expires_at<=now())
        DELETE FROM oauth_signing_keys WHERE retired_until<=now()`)
	return err
}

func RunCleanup(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := Purge(ctx, pool); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "purge expired OAuth credentials", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func unavailable(err error, fallback error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return fallback
	}
	return err
}
