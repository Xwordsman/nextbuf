package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/plugins/markdown"
)

//go:embed core.sql
var coreSQL string

func importCore(ctx context.Context, pool *pgxpool.Pool, digest string) error {
	var counts [5]int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
			return err
		}
		var archived string
		var completed bool
		if err := tx.QueryRow(ctx, `SELECT sha256, EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'core')
			FROM php_legacy.snapshot WHERE singleton`).Scan(&archived, &completed); err != nil {
			return err
		}
		if archived != digest {
			return errors.New("core import does not match the source archive")
		}
		if !completed {
			if _, err := tx.Exec(ctx, coreSQL); err != nil {
				return err
			}
			if err := projectImportedPosts(ctx, tx); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM nodes),
			(SELECT count(*) FROM topics), (SELECT count(*) FROM posts WHERE position > 1),
			(SELECT count(*) FROM member_penalties)`).Scan(&counts[0], &counts[1], &counts[2], &counts[3], &counts[4]); err != nil {
			return err
		}
		for i, name := range [...]string{"bbs_user", "bbs_node", "bbs_topic", "bbs_reply", "bbs_blackhouse"} {
			var expected int64
			if err := tx.QueryRow(ctx, `SELECT row_count FROM php_legacy.source_tables WHERE name = $1`, name).Scan(&expected); err != nil {
				return err
			}
			if counts[i] != expected {
				return fmt.Errorf("core count mismatch for %s", name)
			}
		}
		if !completed {
			_, err := tx.Exec(ctx, `INSERT INTO php_legacy.import_steps (name) VALUES ('core')`)
			return err
		}
		return nil
	})
	if err != nil {
		return importError("core", err)
	}
	fmt.Printf("Verified core tables: %d members, %d nodes, %d topics, %d replies, %d penalties.\n",
		counts[0], counts[1], counts[2], counts[3], counts[4])
	return nil
}

func importError(step string, err error) error {
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) {
		return fmt.Errorf("%s import rolled back (SQLSTATE %s, table %s, column %s, constraint %s, statement position %d)",
			step, dbErr.Code, dbErr.TableName, dbErr.ColumnName, dbErr.ConstraintName, dbErr.Position)
	}
	return err
}

func projectImportedPosts(ctx context.Context, tx pgx.Tx) error {
	type post struct {
		ID   int64
		Body string
	}
	rows, err := tx.Query(ctx, `SELECT id, body FROM posts WHERE body ~ $1`, markdown.VisibilityOpenPattern)
	if err != nil {
		return err
	}
	protected, err := pgx.CollectRows(rows, pgx.RowToStructByPos[post])
	if err != nil {
		return err
	}
	var batch pgx.Batch
	for _, p := range protected {
		batch.Queue(`UPDATE posts SET public_body = $2 WHERE id = $1`, p.ID, markdown.PublicProjection(p.Body, true))
	}
	return tx.SendBatch(ctx, &batch).Close()
}
