package trust

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/topics"
)

// Review runs until the server shuts down. Each pass claims a bounded
// set of accounts so concurrent instances can share the same queue.
func Review(ctx context.Context, pool *pgxpool.Pool) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		batchCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := reviewBatch(batchCtx, pool)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "review trust levels", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type trustCandidate struct {
	id         int64
	level      int
	registered *time.Time
	promoted   *time.Time
	override   *Rules
}

type trustStats struct {
	topics, posts, seconds, days, replies         int
	likesGiven, likesGot, likeUsers, likeDays     int
	windowTopics, windowPosts, flagged, reporters int
	penalized                                     bool
}

func trustReviewCutoff(now time.Time) time.Time {
	now = now.UTC()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 4, 0, 0, 0, time.UTC)
	if now.Before(cutoff) {
		return cutoff.AddDate(0, 0, -1)
	}
	return cutoff
}

const basicCandidates = `SELECT u.id, u.trust_level, u.registered_at, ts.settings
	FROM users u LEFT JOIN trust_settings ts ON ts.level = u.trust_level + 1
	WHERE NOT u.trust_locked AND u.trust_level < 2`

func (user trustCandidate) promoteBasic(ctx context.Context, tx pgx.Tx) (bool, error) {
	rules := ForLevel(user.level+1, user.override)
	if user.registered != nil && time.Since(*user.registered) < time.Duration(rules.Minutes)*time.Minute {
		return false, nil
	}
	stats, err := lifetimeTrustStats(ctx, tx, user.id, rules, user.level+1)
	if err != nil || !basicTrustMet(rules, stats) {
		return false, err
	}
	err = WriteLevel(ctx, tx, user.id, 0, user.level, user.level+1, false)
	return err == nil, err
}

// ReviewBasic checks TL0 and TL1 when a member opens a topic.
func ReviewBasic(ctx context.Context, pool *pgxpool.Pool, id int64) (bool, error) {
	promoted := false
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var user trustCandidate
		err := tx.QueryRow(ctx, basicCandidates+` AND u.id = $1 FOR NO KEY UPDATE OF u`, id).
			Scan(&user.id, &user.level, &user.registered, &user.override)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		promoted, err = user.promoteBasic(ctx, tx)
		return err
	})
	return promoted && err == nil, err
}

// Managed accounts have no browser session to trigger ReviewBasic.
func reviewBasicAgents(ctx context.Context, tx pgx.Tx, cutoff time.Time) error {
	rows, err := tx.Query(ctx, basicCandidates+`
		AND u.is_bot AND u.account_closed_at IS NULL
		AND EXISTS (SELECT FROM ai_agent_accounts a WHERE a.user_id = u.id)
		AND (u.trust_reviewed_at IS NULL OR u.trust_reviewed_at < $1)
		ORDER BY u.trust_reviewed_at NULLS FIRST, u.id LIMIT 40 FOR NO KEY UPDATE OF u SKIP LOCKED`, cutoff)
	if err != nil {
		return err
	}
	candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (trustCandidate, error) {
		var user trustCandidate
		err := row.Scan(&user.id, &user.level, &user.registered, &user.override)
		return user, err
	})
	if err != nil || len(candidates) == 0 {
		return err
	}
	ids := make([]int64, 0, len(candidates))
	for _, user := range candidates {
		if _, err := user.promoteBasic(ctx, tx); err != nil {
			return err
		}
		ids = append(ids, user.id)
	}
	_, err = tx.Exec(ctx, `UPDATE users SET trust_reviewed_at = $2 WHERE id = ANY($1)`, ids, cutoff)
	return err
}

func reviewBatch(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()
	cutoff := trustReviewCutoff(now)
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := reviewBasicAgents(ctx, tx, cutoff); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, trust_level, registered_at, trust_promoted_at
			FROM users WHERE NOT trust_locked AND trust_level IN (2, 3)
			AND (trust_reviewed_at IS NULL OR trust_reviewed_at < $1)
			ORDER BY trust_reviewed_at NULLS FIRST, id LIMIT 40 FOR NO KEY UPDATE SKIP LOCKED`, cutoff)
		if err != nil {
			return err
		}
		candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (trustCandidate, error) {
			var user trustCandidate
			err := row.Scan(&user.id, &user.level, &user.registered, &user.promoted)
			return user, err
		})
		if err != nil {
			return err
		}
		if len(candidates) == 0 {
			return nil
		}
		var override *Rules
		if err := tx.QueryRow(ctx, `SELECT (SELECT settings FROM trust_settings WHERE level = 3)`).Scan(&override); err != nil {
			return err
		}
		rules := ForLevel(3, override)
		since := now.AddDate(0, 0, -rules.WindowDays)
		var windowTopics, windowPosts int
		countsLoaded := false
		for _, user := range candidates {
			level := user.level
			if rules.CumulativePromotion && level == 2 {
				stats, err := lifetimeTrustStats(ctx, tx, user.id, rules, 3)
				if err != nil {
					return err
				}
				if basicTrustMet(rules, stats) {
					level = 3
				}
			} else if !rules.CumulativePromotion && !user.inGrace(now, rules) {
				if !countsLoaded {
					windowTopics, windowPosts, err = windowCounts(ctx, tx, since)
					if err != nil {
						return err
					}
					countsLoaded = true
				}
				stats, err := windowTrustStats(ctx, tx, user.id, since)
				if err != nil {
					return err
				}
				if regularTrustMet(rules, stats, windowTopics, windowPosts, level == 3) {
					level = 3
				} else {
					level = 2
				}
			}
			if level != user.level {
				if err := WriteLevel(ctx, tx, user.id, 0, user.level, level, false); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE users SET trust_reviewed_at = $2 WHERE id = $1`, user.id, cutoff); err != nil {
				return err
			}
		}
		return nil
	})
}

func (user trustCandidate) inGrace(now time.Time, rules Rules) bool {
	return user.level == 3 && user.promoted != nil && !now.After(user.promoted.UTC().AddDate(0, 0, rules.GraceDays))
}

func windowCounts(ctx context.Context, tx pgx.Tx, since time.Time) (int, int, error) {
	var windowTopics, windowPosts int
	err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM topics t JOIN nodes n ON n.id = t.node_id
		 WHERE `+topics.PublicFilter+` AND t.created_at > $1),
		(SELECT count(*) FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		 WHERE `+topics.PublicFilter+` AND NOT p.is_hidden AND p.counts_for_trust AND p.created_at > $1)`, since).Scan(&windowTopics, &windowPosts)
	return windowTopics, windowPosts, err
}

const recentPenalty = `EXISTS (SELECT 1 FROM member_penalties WHERE user_id = $1 AND revoked_at IS NULL
	AND (ends_at > now() OR created_at > now() - interval '6 months'))`

func lifetimeTrustStats(ctx context.Context, tx pgx.Tx, id int64, rules Rules, target int) (trustStats, error) {
	var stats trustStats
	err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM trust_topic_visits v JOIN topics t ON t.id = v.topic_id
		 WHERE v.user_id = $1 AND t.deleted_at IS NULL),
		posts, seconds, visits FROM trust_reading_totals WHERE user_id = $1`, id).
		Scan(&stats.topics, &stats.posts, &stats.seconds, &stats.days)
	if err != nil || target == 1 {
		return stats, err
	}
	err = tx.QueryRow(ctx, `SELECT
		(SELECT CASE WHEN $2 THEN count(*) ELSE count(DISTINCT p.topic_id) END
		 FROM posts p JOIN topics t ON t.id = p.topic_id
		 WHERE p.author_id = $1 AND p.position > 1 AND p.counts_for_trust AND t.deleted_at IS NULL
		 AND ($2 OR t.author_id <> $1)),
		(SELECT count(*) FROM reply_reactions l JOIN posts p ON p.id = l.post_id JOIN topics t ON t.id = p.topic_id
		 WHERE l.user_id = $1 AND l.kind = 'like' AND p.counts_for_trust AND t.deleted_at IS NULL),
		count(*), count(DISTINCT l.user_id), $3 AND `+recentPenalty+`
		FROM posts p JOIN reply_reactions l ON l.post_id = p.id AND l.kind = 'like'
		JOIN topics t ON t.id = p.topic_id WHERE p.author_id = $1 AND p.counts_for_trust AND t.deleted_at IS NULL`,
		id, rules.CumulativePromotion, target == 3).
		Scan(&stats.replies, &stats.likesGiven, &stats.likesGot, &stats.likeUsers, &stats.penalized)
	return stats, err
}

func windowTrustStats(ctx context.Context, tx pgx.Tx, id int64, since time.Time) (trustStats, error) {
	var stats trustStats
	err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM trust_topic_visits v JOIN topics t ON t.id = v.topic_id
		 WHERE v.user_id = $1 AND t.deleted_at IS NULL),
		(SELECT posts FROM trust_reading_totals WHERE user_id = $1),
		(SELECT count(*) FROM trust_topic_visits v JOIN topics t ON t.id = v.topic_id
		 WHERE v.user_id = $1 AND t.deleted_at IS NULL
		 AND (v.first_seen_at AT TIME ZONE 'UTC')::date > ($2::timestamptz AT TIME ZONE 'UTC')::date),
		(SELECT COALESCE(sum(posts_read), 0) FROM trust_visit_days WHERE user_id = $1
		 AND day > ($2::timestamptz AT TIME ZONE 'UTC')::date),
		(SELECT count(*) FROM trust_visit_days WHERE user_id = $1 AND day > ($2::timestamptz AT TIME ZONE 'UTC')::date AND posts_read > 0),
		(SELECT count(DISTINCT p.topic_id) FROM posts p JOIN topics t ON t.id = p.topic_id
		 WHERE p.author_id = $1 AND p.position > 1 AND p.counts_for_trust AND t.deleted_at IS NULL AND t.author_id <> $1 AND p.created_at > $2),
		(SELECT count(*) FROM reply_reactions l JOIN posts p ON p.id = l.post_id JOIN topics t ON t.id = p.topic_id
		 WHERE l.user_id = $1 AND l.kind = 'like' AND p.counts_for_trust AND t.deleted_at IS NULL AND l.created_at > $2),
		received.total, received.users, received.days, flags.posts, flags.reporters,
		`+recentPenalty+`
		FROM (SELECT count(*) AS total, count(DISTINCT l.user_id) AS users,
			count(DISTINCT (l.created_at AT TIME ZONE 'UTC')::date) AS days
			FROM posts p JOIN topics t ON t.id = p.topic_id JOIN reply_reactions l ON l.post_id = p.id AND l.kind = 'like'
			WHERE p.author_id = $1 AND p.counts_for_trust AND t.deleted_at IS NULL AND l.created_at > $2) received
		CROSS JOIN (SELECT count(DISTINCT r.post_id) AS posts, count(DISTINCT r.reporter_id) AS reporters
			FROM posts p JOIN topics t ON t.id = p.topic_id JOIN post_reports r ON r.post_id = p.id
			WHERE p.author_id = $1 AND t.deleted_at IS NULL AND r.resolution IN ('confirmed', 'hidden') AND p.created_at > $2
			AND EXISTS (SELECT 1 FROM post_reports qualifying WHERE qualifying.post_id = p.id
			            AND qualifying.kind IN ('spam', 'inappropriate')
			            AND qualifying.resolution IN ('confirmed', 'hidden'))) flags`, id, since).
		Scan(&stats.topics, &stats.posts, &stats.windowTopics, &stats.windowPosts, &stats.days, &stats.replies,
			&stats.likesGiven, &stats.likesGot, &stats.likeUsers, &stats.likeDays, &stats.flagged, &stats.reporters, &stats.penalized)
	return stats, err
}

func basicTrustMet(r Rules, s trustStats) bool {
	return !s.penalized && s.topics >= r.Topics && s.posts >= r.Posts && s.seconds >= r.Minutes*60 && s.days >= r.Days &&
		s.replies >= r.Replies && s.likesGiven >= r.LikesGiven && s.likesGot >= r.LikesGot
}

func regularTrustMet(r Rules, s trustStats, windowTopics, windowPosts int, retaining bool) bool {
	minimum := regularMinimums(r, windowTopics, windowPosts, retaining)
	return !s.penalized && s.flagged <= r.MaxFlags && s.reporters <= r.MaxFlags &&
		s.topics >= r.Topics && s.posts >= r.Posts && s.days >= minimum.days && s.replies >= minimum.replies &&
		s.windowTopics >= minimum.windowTopics && s.windowPosts >= minimum.windowPosts &&
		s.likesGiven >= minimum.likesGiven && s.likesGot >= minimum.likesGot &&
		s.likeUsers >= minimum.likeUsers && s.likeDays >= minimum.likeDays
}

func regularMinimums(r Rules, windowTopics, windowPosts int, retaining bool) trustStats {
	// Only windowed requirements are relaxed for retention. Round each up to a whole activity.
	required := func(n int) int {
		if retaining {
			return (n*9 + 9) / 10
		}
		return n
	}
	return trustStats{
		days: required(r.Days), replies: required(r.Replies),
		windowTopics: required(min((windowTopics*r.TopicPercent+50)/100, r.TopicCap)),
		windowPosts:  required(min((windowPosts*r.PostPercent+50)/100, r.PostCap)),
		likesGiven:   required(r.LikesGiven), likesGot: required(r.LikesGot),
		likeUsers: required((r.LikesGot + 3) / 4),
		likeDays:  required(min((r.LikesGot+2)/3, (r.WindowDays*3+3)/4)),
	}
}
