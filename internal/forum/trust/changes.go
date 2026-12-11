package trust

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func SetLevel(ctx context.Context, pool *pgxpool.Pool, username string, actorID int64, level int, automatic bool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var id int64
		var previous int
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT id, trust_level, trust_locked FROM users WHERE username = $1 FOR NO KEY UPDATE`,
			username).Scan(&id, &previous, &locked); err != nil {
			return err
		}
		if automatic && !locked {
			return nil
		}
		if !automatic && locked && previous == level {
			return nil
		}
		var err error
		if automatic {
			err = RestoreAutomatic(ctx, tx, id, actorID, previous)
		} else {
			err = WriteLevel(ctx, tx, id, actorID, previous, level, true)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE users SET admin_edit_revision = admin_edit_revision + 1 WHERE id = $1`, id)
		return err
	})
}

func RestoreAutomatic(ctx context.Context, tx pgx.Tx, id, actorID int64, previous int) error {
	var level int
	var earnedAt *time.Time
	err := tx.QueryRow(ctx, `SELECT level, changed_at FROM trust_level_changes
		WHERE user_id = $1 AND actor_id IS NULL ORDER BY id DESC LIMIT 1`, id).Scan(&level, &earnedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err := WriteLevel(ctx, tx, id, actorID, previous, level, false); err != nil {
		return err
	}
	if level == 3 {
		_, err = tx.Exec(ctx, `UPDATE users SET trust_promoted_at = $2 WHERE id = $1`, id, earnedAt)
		return err
	}
	return nil
}

func WriteLevel(ctx context.Context, tx pgx.Tx, id, actorID int64, previous, level int, locked bool) error {
	if _, err := tx.Exec(ctx, `UPDATE users SET trust_level = $2::smallint, trust_locked = $3,
		trust_promoted_at = CASE WHEN $2 = 3 AND trust_level = 3 THEN trust_promoted_at WHEN $2 = 3 THEN now() END,
		trust_reviewed_at = CASE WHEN $2 IN (2, 3) AND NOT $3 THEN $4::timestamptz END WHERE id = $1`,
		id, level, locked, trustReviewCutoff(time.Now())); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO trust_level_changes (user_id, actor_id, previous_level, level, locked)
		VALUES ($1, NULLIF($2::bigint, 0), $3, $4, $5)`, id, actorID, previous, level, locked)
	return err
}
