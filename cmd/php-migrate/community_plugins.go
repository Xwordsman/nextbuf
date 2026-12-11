package main

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed enhancements.sql
var enhancementsSQL string

//go:embed shop.sql
var shopSQL string

func importCommunityPlugins(ctx context.Context, pool *pgxpool.Pool) error {
	for _, step := range []struct {
		name string
		sql  string
	}{
		{"enhancements", enhancementsSQL},
		{"shop", shopSQL},
	} {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
				return err
			}
			var complete bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM php_legacy.import_steps WHERE name = $1)`, step.name).Scan(&complete); err != nil || complete {
				return err
			}
			if _, err := tx.Exec(ctx, step.sql); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO php_legacy.import_steps (name) VALUES ($1)`, step.name)
			return err
		})
		if err != nil {
			return importError(step.name, err)
		}
		fmt.Printf("Verified PHP %s import step.\n", step.name)
	}
	return nil
}
