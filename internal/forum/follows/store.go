package follows

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrBlocked = errors.New("members have a block between them")

type Summary struct {
	FollowingCount, FollowerCount        int64
	ViewerFollows, ViewerBlocks, Blocked bool
}

func ProfileSummary(ctx context.Context, pool *pgxpool.Pool, userID, viewerID int64) (Summary, error) {
	var summary Summary
	err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM user_follows WHERE follower_id = $1),
		(SELECT count(*) FROM user_follows WHERE followed_id = $1),
		EXISTS (SELECT 1 FROM user_follows WHERE follower_id = $2 AND followed_id = $1),
		EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $2 AND blocked_id = $1),
		EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $1 AND blocked_id = $2)`,
		userID, viewerID).Scan(&summary.FollowingCount, &summary.FollowerCount, &summary.ViewerFollows, &summary.ViewerBlocks, &summary.Blocked)
	summary.Blocked = summary.Blocked || summary.ViewerBlocks
	return summary, err
}

type Member struct {
	Username, Name, Avatar string
}

// List reads one extra row so that callers can determine whether there is a next page.
func List(ctx context.Context, pool *pgxpool.Pool, userID int64, followers bool, size int, offset int64) ([]Member, error) {
	query := `SELECT u.username, u.display_name, COALESCE(u.avatar_key, '')
		FROM user_follows f JOIN users u ON u.id = f.followed_id
		WHERE f.follower_id = $1 ORDER BY f.created_at DESC, f.followed_id DESC LIMIT $2 OFFSET $3`
	if followers {
		query = `SELECT u.username, u.display_name, COALESCE(u.avatar_key, '')
			FROM user_follows f JOIN users u ON u.id = f.follower_id
			WHERE f.followed_id = $1 ORDER BY f.created_at DESC, f.follower_id DESC LIMIT $2 OFFSET $3`
	}
	rows, err := pool.Query(ctx, query, userID, size+1, offset)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Member])
}

// Both follow and block changes lock the same pair in member ID order.
func LockPair(ctx context.Context, tx pgx.Tx, actorID, targetID int64) error {
	locked, err := tx.Exec(ctx, `SELECT id FROM users WHERE id IN ($1, $2) ORDER BY id FOR NO KEY UPDATE`, actorID, targetID)
	if err != nil {
		return err
	}
	if locked.RowsAffected() != 2 {
		return pgx.ErrNoRows
	}
	return nil
}

// Set changes a follow for a pair already locked by the caller.
func Set(ctx context.Context, tx pgx.Tx, actorID, targetID int64, enabled bool) error {
	query, event := `DELETE FROM user_follows WHERE follower_id = $1 AND followed_id = $2`, "user_unfollowed"
	if enabled {
		var allowed bool
		err := tx.QueryRow(ctx, `SELECT allow_followers AND account_closed_at IS NULL
			AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE (user_id, blocked_id) IN (($1, $2), ($2, $1)))
			FROM users WHERE id = $2`, actorID, targetID).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrBlocked
		}
		query, event = `WITH followed AS (
			INSERT INTO user_follows (follower_id, followed_id) VALUES ($1, $2) ON CONFLICT DO NOTHING
			RETURNING follower_id, followed_id
		) INSERT INTO user_follow_notifications (follower_id, followed_id)
		SELECT follower_id, followed_id FROM followed`, "user_followed"
	}
	result, err := tx.Exec(ctx, query, actorID, targetID)
	if err != nil || result.RowsAffected() == 0 {
		return err
	}
	return recordEvent(ctx, tx, event, actorID, targetID)
}

// ClearBetween removes both follows when one member blocks the other.
func ClearBetween(ctx context.Context, tx pgx.Tx, actorID, targetID int64) error {
	result, err := tx.Exec(ctx, `DELETE FROM user_follows WHERE (follower_id, followed_id) IN (($1, $2), ($2, $1))`, actorID, targetID)
	if err != nil || result.RowsAffected() == 0 {
		return err
	}
	return recordEvent(ctx, tx, "user_follows_cleared", actorID, targetID)
}

func recordEvent(ctx context.Context, tx pgx.Tx, event string, actorID, targetID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, target_user_id)
		VALUES ($1, 0, 0, 0, $2, $3)`, event, actorID, targetID)
	return err
}
