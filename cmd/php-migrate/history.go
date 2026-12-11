package main

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed history.sql
var historySQL string

func importHistory(ctx context.Context, pool *pgxpool.Pool) error {
	var notifications, badgeGrants, missingTopics, missingTips int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('nextbuf:php-import'))`); err != nil {
			return err
		}
		var completed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'history')`).Scan(&completed); err != nil {
			return err
		}
		if !completed {
			if _, err := tx.Exec(ctx, historySQL); err != nil {
				return err
			}
		}
		var consistent bool
		if err := tx.QueryRow(ctx, `WITH missing AS (
			SELECT count(*) FILTER (WHERE t.id IS NULL AND source.table_name = 'bbs_topic_user') AS topics,
				count(*) FILTER (WHERE p.post_id IS NULL AND source.table_name = 'bbs_tip_log') AS tips
			FROM php_legacy.source_rows source CROSS JOIN LATERAL jsonb_to_record(source.payload::jsonb) AS data (topic_id bigint, reply_id bigint)
			LEFT JOIN topics t ON t.id = data.topic_id
			LEFT JOIN php_legacy.post_map p ON p.topic_id = t.id AND source.table_name = 'bbs_tip_log'
				AND p.source_table = CASE WHEN data.reply_id = 0 THEN 'bbs_topic' ELSE 'bbs_reply' END
				AND p.source_id = COALESCE(NULLIF(data.reply_id, 0), data.topic_id)
			WHERE source.table_name IN ('bbs_topic_user', 'bbs_tip_log')
		) SELECT (SELECT count(*) FROM legacy_member_notifications), (SELECT count(*) FROM badge_grants WHERE imported), topics, tips,
			NOT EXISTS (SELECT FROM php_legacy.source_tables source JOIN (VALUES
				('bbs_notification', (SELECT count(*) FROM legacy_member_notifications)),
				('bbs_user_badge', (SELECT count(*) FROM badge_grants WHERE imported)),
				('bbs_invite_code', (SELECT count(*) FROM user_invites)),
				('bbs_report', (SELECT count(*) FROM post_reports)),
				('bbs_topic_user', topics + (SELECT count(*) FROM trust_topic_visits)),
				('bbs_tip_log', tips + (SELECT count(*) FROM post_tips WHERE imported))
			) mapped(name, total) USING (name) WHERE source.row_count <> mapped.total)
		FROM missing`).Scan(&notifications, &badgeGrants, &missingTopics, &missingTips, &consistent); err != nil {
			return err
		}
		if !consistent {
			return fmt.Errorf("member history verification failed")
		}
		if !completed {
			_, err := tx.Exec(ctx, `INSERT INTO php_legacy.import_steps (name) VALUES ('history')`)
			return err
		}
		return nil
	})
	if err != nil {
		return importError("member history", err)
	}
	fmt.Printf("Verified %d historical notifications, %d badge grants, and the invite, report, reading and tip imports. Source-only records: %d visits to missing topics and %d tips for missing replies.\n",
		notifications, badgeGrants, missingTopics, missingTips)
	return nil
}
