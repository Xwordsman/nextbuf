package database

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"path"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/plugins/markdown"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed demo.sql
var demoSQL string

func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:migrations'))`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			CREATE TABLE IF NOT EXISTS nextbuf_migrations (
				version text PRIMARY KEY,
				applied_at timestamptz NOT NULL DEFAULT now()
			)
		`); err != nil {
			return err
		}
		for _, file := range files {
			version := path.Base(file)
			var applied bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM nextbuf_migrations WHERE version = $1)`, version).Scan(&applied); err != nil {
				return err
			}
			if applied {
				continue
			}
			sql, err := migrations.ReadFile(file)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("migration %s: %w", version, err)
			}
			if version == "106_post_visibility.sql" {
				if err := backfillPublicPostBodies(ctx, tx); err != nil {
					return fmt.Errorf("migration %s: %w", version, err)
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO nextbuf_migrations (version) VALUES ($1)`, version); err != nil {
				return err
			}
		}
		return nil
	})
}

func backfillPublicPostBodies(ctx context.Context, tx pgx.Tx) error {
	type postBody struct {
		ID   int64
		Body string
	}
	var cursor int64
	for {
		rows, err := tx.Query(ctx, `SELECT id, body FROM posts
			WHERE id > $1 AND body_markdown AND body ~ $2 ORDER BY id LIMIT 200`, cursor, markdown.VisibilityOpenPattern)
		if err != nil {
			return err
		}
		batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[postBody])
		if err != nil || len(batch) == 0 {
			return err
		}
		for _, post := range batch {
			if _, err := tx.Exec(ctx, `UPDATE posts SET public_body = $2 WHERE id = $1`, post.ID, markdown.PublicProjection(post.Body, true)); err != nil {
				return err
			}
		}
		cursor = batch[len(batch)-1].ID
	}
}

func SeedDemo(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:demo'))`); err != nil {
			return err
		}
		var empty bool
		if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM nodes WHERE slug <> 'general')
			AND NOT EXISTS (SELECT 1 FROM topics)`).Scan(&empty); err != nil {
			return err
		}
		if !empty {
			return nil
		}
		_, err := tx.Exec(ctx, demoSQL)
		return err
	})
}
