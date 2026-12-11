package web

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

const maxPenaltyPublicNote = 200

type memberPenaltyStatus struct {
	Label string
	Until string
}

func (s store) memberPenalties(ctx context.Context, username string) ([]memberPenaltyStatus, error) {
	rows, err := s.pool.Query(ctx, `SELECT CASE mp.kind WHEN 'silence' THEN '禁言' WHEN 'login' THEN '限制登录' ELSE '停权' END,
		CASE WHEN max(mp.ends_at) = '9999-12-31 00:00:00+00' THEN '永久' ELSE to_char(max(mp.ends_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI') END
		FROM member_penalties mp JOIN users u ON u.id = mp.user_id
		WHERE u.username = $1 AND mp.revoked_at IS NULL AND mp.ends_at > now() GROUP BY mp.kind`, username)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[memberPenaltyStatus])
}

func (s store) setMemberPenalty(ctx context.Context, username string, actorID int64, kind string, days int, revoke bool, publicNote string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username = $1 AND NOT is_admin FOR NO KEY UPDATE`, username).Scan(&id); err != nil {
			return err
		}
		return writeMemberPenalty(ctx, tx, id, actorID, kind, days, revoke, publicNote)
	})
}

// The caller locks the user row before changing the penalty history and cached status.
func writeMemberPenalty(ctx context.Context, tx pgx.Tx, id, actorID int64, kind string, days int, revoke bool, publicNote string) error {
	return changeMemberPenalty(ctx, tx, id, actorID, kind, days, nil, revoke, false, publicNote, "")
}

func changeMemberPenalty(ctx context.Context, tx pgx.Tx, id, actorID int64, kind string, days int, deadline *time.Time, revoke, replace bool, note, requestKey string) error {
	var changed bool
	if revoke {
		result, err := tx.Exec(ctx, `UPDATE member_penalties SET revoked_at = now(), revoked_by = $3, revoked_note = $4
			WHERE user_id = $1 AND ($2 = '' OR kind = $2) AND revoked_at IS NULL AND ends_at > now()`, id, kind, actorID, note)
		if err != nil {
			return err
		}
		changed = result.RowsAffected() != 0
	} else {
		if replace {
			_, err := tx.Exec(ctx, `UPDATE member_penalties SET revoked_at = now(), revoked_by = $2, revoked_note = '被新处罚覆盖'
				WHERE user_id = $1 AND revoked_at IS NULL AND ends_at > now()
				AND NOT (kind = $3 AND ends_at = $4::timestamptz AND public_note = $5)`, id, actorID, kind, deadline, note)
			if err != nil {
				return err
			}
		}
		result, err := tx.Exec(ctx, `INSERT INTO member_penalties (user_id, kind, actor_id, ends_at, public_note, request_key)
			SELECT $1, $2, $3, COALESCE($6::timestamptz, now() + make_interval(days => $4)), $5, NULLIF($7, '')
			WHERE NOT EXISTS (SELECT 1 FROM member_penalties WHERE user_id = $1 AND kind = $2
			AND revoked_at IS NULL AND ends_at > now())`, id, kind, actorID, days, note, deadline, requestKey)
		if err != nil {
			return err
		}
		changed = result.RowsAffected() != 0
	}
	if _, err := tx.Exec(ctx, `UPDATE users u SET
		silenced_until = active.silenced, suspended_until = active.suspended
		FROM (SELECT max(ends_at) FILTER (WHERE kind = 'silence') AS silenced,
		             max(ends_at) FILTER (WHERE kind IN ('suspend', 'login')) AS suspended
		      FROM member_penalties WHERE user_id = $1 AND revoked_at IS NULL AND ends_at > now()) active
		WHERE u.id = $1`, id); err != nil {
		return err
	}
	if changed && !revoke && (replace || kind == "suspend" || kind == "login") {
		if _, err := tx.Exec(ctx, `WITH codes AS (DELETE FROM oauth_codes WHERE user_id = $1)
			DELETE FROM oauth_tokens WHERE user_id = $1`, id); err != nil {
			return err
		}
		if kind == "suspend" || kind == "login" {
			if _, err := tx.Exec(ctx, `DELETE FROM auth_sessions WHERE user_id = $1`, id); err != nil {
				return err
			}
		}
	}
	if changed && replace {
		event := "member_penalty_applied"
		if revoke {
			event = "member_penalty_revoked"
		}
		_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id)
			VALUES ($1, 0, 0, 0, $2)`, event, actorID)
		return err
	}
	return nil
}
