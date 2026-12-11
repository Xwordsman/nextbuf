package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/trust"
)

//go:embed settings.sql
var settingsSQL string

func importSettings(ctx context.Context, pool *pgxpool.Pool, file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(data, &config); err != nil || len(config["plugin.inc.php"]) == 0 {
		return errors.New("invalid legacy plugin settings export")
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
			return err
		}
		var complete, matches bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'settings'),
			COALESCE((SELECT jsonb_object_agg(filename, settings) FROM php_legacy.plugin_settings_archive) = $1::jsonb, false)`, data).
			Scan(&complete, &matches); err != nil {
			return err
		}
		if complete {
			if !matches {
				return errors.New("the target archive contains a different plugin settings export")
			}
			return nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO php_legacy.plugin_settings_archive SELECT key, value FROM jsonb_each($1::jsonb)`, data); err != nil {
			return err
		}
		for level, rules := range trust.DefaultRules() {
			if _, err := tx.Exec(ctx, `INSERT INTO trust_settings (level, settings) VALUES ($1, $2) ON CONFLICT (level) DO NOTHING`, level, rules); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, settingsSQL); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO php_legacy.import_steps (name) VALUES ('settings')`)
		return err
	})
	if err != nil {
		return importError("site and plugin settings", err)
	}
	fmt.Printf("Verified %d archived plugin configuration files and imported site and plugin settings.\n", len(config))
	return nil
}
