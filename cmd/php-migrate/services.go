package main

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/plugins/oauth"
	"nextbuf/internal/plugins/pay"
)

//go:embed services.sql
var servicesSQL string

func importServiceAccounts(ctx context.Context, pool *pgxpool.Pool, keyFile string) error {
	key, kid, modulus, exponent, err := legacySigningKey(keyFile)
	if err != nil {
		return err
	}
	var clients, grants, tokens, merchants, orders, pendingReview, agents int64
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
			return err
		}
		var completed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'services')`).Scan(&completed); err != nil {
			return err
		}
		if !completed {
			var origin string
			if err := tx.QueryRow(ctx, `SELECT payload::jsonb->>'v' FROM php_legacy.source_rows
				WHERE table_name = 'bbs_setting' AND payload::jsonb->>'k' = 'webdomain'`).Scan(&origin); err != nil {
				return err
			}
			if !oauth.ValidIssuer(origin) {
				return errors.New("invalid legacy OAuth issuer")
			}
			if _, err := tx.Exec(ctx, `UPDATE site_settings SET site_origin = $1 WHERE singleton`, origin); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, servicesSQL); err != nil {
				return err
			}
			if err := approveLegacyPaymentOrigins(ctx, tx); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO oauth_signing_keys (kid, private_key, modulus, exponent) VALUES ($1, $2, $3, $4)`,
				kid, x509.MarshalPKCS1PrivateKey(key), modulus, exponent); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO php_legacy.import_steps (name) VALUES ('services')`); err != nil {
				return err
			}
		}
		var consistent bool
		err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM oauth_clients), (SELECT count(*) FROM oauth_grants),
			(SELECT count(*) FROM oauth_tokens WHERE expires_at > now()), (SELECT count(*) FROM epay_merchants),
			(SELECT count(*) FROM epay_orders),
			(SELECT count(*) FROM epay_orders WHERE paid_at IS NULL AND NOT closed AND callback_origin = ''),
			(SELECT count(*) FROM ai_agent_accounts WHERE legacy_uid IS NOT NULL),
			EXISTS (SELECT FROM oauth_signing_keys WHERE kid = $1 AND modulus = $2 AND exponent = $3 AND private_key IS NOT NULL)
			AND NOT EXISTS (SELECT FROM php_legacy.source_tables s JOIN (VALUES
				('bbs_oauth_client', (SELECT count(*) FROM oauth_clients)), ('bbs_oauth_grant', (SELECT count(*) FROM oauth_grants)),
				('bbs_epay_merchant', (SELECT count(*) FROM epay_merchants)), ('bbs_epay_order', (SELECT count(*) FROM epay_orders)),
				('bbs_ai_agent', (SELECT count(*) FROM ai_agent_accounts WHERE legacy_uid IS NOT NULL))
			) expected(name, total) USING (name) WHERE s.row_count <> expected.total)`, kid, modulus, exponent).
			Scan(&clients, &grants, &tokens, &merchants, &orders, &pendingReview, &agents, &consistent)
		if err == nil && !consistent {
			return errors.New("service account counts or signing key did not match the snapshot")
		}
		return err
	})
	if err != nil {
		return importError("service accounts", err)
	}
	fmt.Printf("Verified %d OAuth clients, %d grants and %d unexpired tokens, %d payment merchants and %d orders, and %d virtual member profiles. %d pending orders need callback review.\n",
		clients, grants, tokens, merchants, orders, agents, pendingReview)
	return nil
}

func legacySigningKey(filename string) (*rsa.PrivateKey, string, string, string, error) {
	invalid := errors.New("invalid historical OAuth signing key")
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, "", "", "", err
	}
	pemData, ok := bytes.CutPrefix(data, []byte("<?php http_response_code(404); exit; ?>\n"))
	block, rest := pem.Decode(pemData)
	if !ok || block == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, "", "", "", invalid
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		var parsed any
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = parsed.(*rsa.PrivateKey)
	}
	if err != nil || key == nil || key.N.BitLen() < 2048 || key.Validate() != nil {
		return nil, "", "", "", invalid
	}
	encoding := base64.RawURLEncoding
	modulus := encoding.EncodeToString(key.N.Bytes())
	exponent := encoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())
	thumbprint := fmt.Sprintf(`{"e":%q,"kty":"RSA","n":%q}`, exponent, modulus)
	digest := sha256.Sum256([]byte(thumbprint))
	return key, encoding.EncodeToString(digest[:]), modulus, exponent, nil
}

func approveLegacyPaymentOrigins(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, `SELECT o.id, m.website, m.notify_url, m.status, o.notify_url, o.return_url, o.trade_no
		FROM epay_orders o JOIN epay_merchants m ON m.id = o.merchant_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var changes pgx.Batch
	for rows.Next() {
		var id int64
		var website, registeredNotify, status, notify, back, trade string
		if err := rows.Scan(&id, &website, &registeredNotify, &status, &notify, &back, &trade); err != nil {
			return err
		}
		if !pay.ValidTrade(trade) {
			return errors.New("legacy trade reference cannot be used at the Go cashier")
		}
		if status == "active" && pay.SameOrigin(website, registeredNotify) && pay.SameOrigin(website, notify) && pay.SameOrigin(website, back) {
			changes.Queue(`UPDATE epay_orders SET callback_origin = $2 WHERE id = $1`, id, website)
		}
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	return tx.SendBatch(ctx, &changes).Close()
}
