package main

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed activity.sql
var activitySQL string

func importActivity(ctx context.Context, pool *pgxpool.Pool) error {
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
			return err
		}
		var completed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'activity')`).Scan(&completed); err != nil {
			return err
		}
		if !completed {
			if _, err := tx.Exec(ctx, activitySQL); err != nil {
				return err
			}
		}
		var consistent bool
		if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (
			SELECT FROM php_legacy.source_tables s JOIN (VALUES
				('bbs_conversation', (SELECT count(*) FROM private_conversations)),
				('bbs_message', (SELECT count(*) FROM private_messages)),
				('bbs_checkin', (SELECT count(*) FROM daily_checkins)),
				('bbs_balance_log', (SELECT count(*) FROM legacy_point_entries)),
				('bbs_user_follow', (SELECT count(*) FROM user_follows)),
				('bbs_like', (SELECT count(*) FROM reply_reactions WHERE kind = 'like')),
				('bbs_like_reward_claim', (SELECT count(*) FROM point_first_likes))
			) mapped(name, total) USING (name) WHERE s.row_count <> mapped.total
		) AND NOT EXISTS (
			SELECT FROM php_legacy.source_rows src
			JOIN users u ON u.id = (src.payload::jsonb->>'uid')::bigint
			WHERE table_name = 'bbs_user' AND u.copper_balance <> (src.payload::jsonb->>'balance')::bigint
		)`).Scan(&consistent); err != nil {
			return err
		}
		if !consistent {
			return fmt.Errorf("member activity verification failed")
		}
		if !completed {
			_, err := tx.Exec(ctx, `INSERT INTO php_legacy.import_steps (name) VALUES ('activity')`)
			return err
		}
		return nil
	})
	if err != nil {
		return importError("member activity", err)
	}
	fmt.Println("Verified private messages, check-ins, historical point entries, balances, follows and likes.")
	return nil
}
