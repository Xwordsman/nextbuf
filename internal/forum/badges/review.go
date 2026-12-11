package badges

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/topics"
)

// Badge writes share a transaction lock so automatic awards, definition edits,
// and manual grants or revocations always see each other's committed changes.
const badgeWriteLock = 74261094

func Review(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		batch, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := reviewBatch(batch, pool)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "review badges", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func reviewBatch(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var acquired bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, badgeWriteLock).Scan(&acquired); err != nil || !acquired {
			return err
		}
		rows, err := tx.Query(ctx, `WITH claimed AS (
			DELETE FROM badge_review_queue WHERE id IN (SELECT id FROM badge_review_queue ORDER BY id LIMIT 64)
			RETURNING user_id)
			SELECT DISTINCT user_id FROM claimed`)
		if err != nil {
			return err
		}
		queued, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		scanned, err := nextBadgeScan(ctx, tx)
		if err != nil {
			return err
		}
		if len(queued)+len(scanned) == 0 {
			return nil
		}
		_, err = tx.Exec(ctx, awardBadgesSQL, append(queued, scanned...))
		return err
	})
}

func nextBadgeScan(ctx context.Context, tx pgx.Tx) ([]int64, error) {
	const batchSize = 32
	_, err := tx.Exec(ctx, `UPDATE badge_review_scan SET through_user_id = COALESCE((SELECT max(id) FROM users), 0)
		WHERE through_user_id = 0 AND (checked_at IS NULL OR checked_at < now() - interval '1 day')`)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT u.id FROM users u CROSS JOIN badge_review_scan s
		WHERE u.id > s.after_user_id AND u.id <= s.through_user_id AND NOT u.is_bot ORDER BY u.id LIMIT $1`, batchSize)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	if len(ids) < batchSize {
		_, err = tx.Exec(ctx, `UPDATE badge_review_scan SET after_user_id = 0, through_user_id = 0, checked_at = now()
			WHERE through_user_id > 0 OR checked_at IS NULL`)
	} else {
		_, err = tx.Exec(ctx, `UPDATE badge_review_scan SET after_user_id = $1`, ids[len(ids)-1])
	}
	return ids, err
}

func LockWrites(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, badgeWriteLock)
	return err
}

func ResetScan(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `UPDATE badge_review_scan SET after_user_id = 0, through_user_id = 0, checked_at = NULL`)
	return err
}

const awardBadgesSQL = `
WITH members AS MATERIALIZED (
	SELECT id, trust_level, registered_at FROM users
	WHERE id = ANY($1::bigint[]) AND NOT is_bot AND (suspended_until > now()) IS NOT TRUE
), rules AS MATERIALIZED (
	SELECT b.*, m.id AS member_id FROM badges b CROSS JOIN members m
	WHERE b.enabled AND b.rule <> 'manual'
	AND NOT EXISTS (SELECT 1 FROM badge_grants g WHERE g.badge_id = b.id AND g.user_id = m.id
		AND NOT b.repeatable AND (g.revoked_at IS NULL OR g.automatic))
), authored AS MATERIALIZED (
	SELECT p.id, p.author_id, p.position, p.revision, p.created_at, t.is_featured, p.body
	FROM members m JOIN posts p ON p.author_id = m.id
	JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
	WHERE ` + topics.PublicFilter + ` AND NOT p.is_hidden AND p.deleted_at IS NULL
), received AS MATERIALIZED (
	SELECT a.id, a.author_id, a.position, count(*) AS likes
	FROM authored a JOIN reply_reactions l ON l.post_id = a.id AND l.kind = 'like' AND l.user_id <> a.author_id
	JOIN users voter ON voter.id = l.user_id AND NOT voter.is_bot
	GROUP BY a.id, a.author_id, a.position
), sent AS MATERIALIZED (
	SELECT l.user_id, l.created_at FROM members m JOIN reply_reactions l ON l.user_id = m.id AND l.kind = 'like'
	JOIN posts p ON p.id = l.post_id AND p.author_id <> m.id
	JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
	WHERE ` + topics.PublicFilter + ` AND NOT p.is_hidden AND p.deleted_at IS NULL
), read_topics AS (
	SELECT DISTINCT r.user_id, p.topic_id FROM members m JOIN trust_post_reads r ON r.user_id = m.id
	JOIN posts p ON p.id = r.post_id
), visit_streaks AS (
	SELECT user_id, count(*) AS days FROM (
		SELECT v.user_id, day - (row_number() OVER (PARTITION BY v.user_id ORDER BY day))::int AS streak
		FROM members m JOIN trust_visit_days v ON v.user_id = m.id
	) days GROUP BY user_id, streak
), like_days AS (
	SELECT user_id, count(*) AS likes FROM sent WHERE created_at IS NOT NULL
	GROUP BY user_id, (created_at AT TIME ZONE 'UTC')::date
), candidates AS (
	SELECT b.id AS badge_id, b.member_id AS user_id, 'once' AS occurrence, NULL::bigint AS post_id
	FROM rules b JOIN members m ON m.id = b.member_id
	WHERE CASE b.rule
		WHEN 'trust' THEN m.trust_level >= b.threshold
		WHEN 'topics' THEN (SELECT count(*) FROM authored WHERE author_id = m.id AND position = 1) >= b.threshold
		WHEN 'replies' THEN (SELECT count(*) FROM authored WHERE author_id = m.id AND position > 1) >= b.threshold
		WHEN 'edits' THEN (SELECT count(*) FROM authored WHERE author_id = m.id AND revision > 0) >= b.threshold
		WHEN 'links' THEN (SELECT count(*) FROM authored WHERE author_id = m.id AND body ~* 'https?://[[:alnum:]]') >= b.threshold
		WHEN 'emoji' THEN (SELECT count(*) FROM authored WHERE author_id = m.id AND body ~ U&'[\+01F300-\+01FAFF\2600-\27BF]') >= b.threshold
		WHEN 'reports' THEN (SELECT count(*) FROM post_reports WHERE reporter_id = m.id) >= b.threshold
		WHEN 'likes_given' THEN (SELECT count(*) FROM sent WHERE user_id = m.id) >= b.threshold
		WHEN 'liked_posts' THEN (SELECT count(*) FROM received WHERE author_id = m.id AND likes >= b.secondary_threshold) >= b.threshold
		WHEN 'mutual_likes' THEN (SELECT count(*) FROM received WHERE author_id = m.id) >= b.threshold
			AND (SELECT count(*) FROM sent WHERE user_id = m.id) >= b.secondary_threshold
		WHEN 'visit_streak' THEN EXISTS (SELECT 1 FROM visit_streaks WHERE user_id = m.id AND days >= b.threshold)
		WHEN 'like_days' THEN (SELECT count(*) FROM like_days WHERE user_id = m.id AND likes >= b.secondary_threshold) >= b.threshold
		WHEN 'long_read' THEN EXISTS (
			SELECT 1 FROM read_topics rt JOIN topics t ON t.id = rt.topic_id JOIN nodes n ON n.id = t.node_id
			WHERE rt.user_id = m.id AND ` + topics.PublicFilter + ` AND t.reply_count >= b.threshold
			AND NOT EXISTS (SELECT 1 FROM posts p WHERE p.topic_id = t.id AND NOT p.is_hidden AND p.deleted_at IS NULL
				AND NOT EXISTS (SELECT 1 FROM trust_post_reads r WHERE r.user_id = m.id AND r.post_id = p.id)))
		ELSE false END
	UNION ALL
	SELECT b.id, b.member_id, CASE WHEN b.repeatable THEN 'post:' || r.id ELSE 'once' END, r.id
	FROM rules b JOIN received r ON r.author_id = b.member_id AND r.likes >= b.threshold
	WHERE b.rule = 'post_likes' OR (b.rule = 'topic_likes' AND r.position = 1) OR (b.rule = 'reply_likes' AND r.position > 1)
	UNION ALL
	SELECT b.id, b.member_id, CASE WHEN b.repeatable THEN 'post:' || a.id ELSE 'once' END, a.id
	FROM rules b JOIN authored a ON a.author_id = b.member_id
	WHERE b.rule = 'featured' AND a.position = 1 AND a.is_featured
	UNION ALL
	SELECT b.id, b.member_id, CASE WHEN b.repeatable THEN 'year:' || y.year ELSE 'once' END, NULL
	FROM rules b JOIN members m ON m.id = b.member_id AND b.rule = 'anniversary'
	CROSS JOIN LATERAL generate_series(b.threshold, extract(year FROM age(now() AT TIME ZONE 'UTC', m.registered_at AT TIME ZONE 'UTC'))::int) AS y(year)
	WHERE EXISTS (SELECT 1 FROM authored a WHERE a.author_id = m.id
		AND a.created_at AT TIME ZONE 'UTC' >= (m.registered_at AT TIME ZONE 'UTC') + make_interval(years => y.year - 1)
		AND a.created_at AT TIME ZONE 'UTC' < (m.registered_at AT TIME ZONE 'UTC') + make_interval(years => y.year))
)
INSERT INTO badge_grants (badge_id, user_id, occurrence, post_id, automatic)
SELECT DISTINCT ON (badge_id, user_id, occurrence) badge_id, user_id, occurrence, post_id, true
FROM candidates ORDER BY badge_id, user_id, occurrence, post_id
ON CONFLICT (badge_id, user_id, occurrence) DO NOTHING`
