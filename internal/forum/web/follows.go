package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/follows"
)

const followPath = "/preferences/follow/"

func (app *web) followMember(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	username := r.PathValue("username")
	if !usernamePattern.MatchString(username) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	state := r.PostForm.Get("enabled")
	section := r.PostForm.Get("section")
	parsedSection, page, valid := profileRoute(section)
	if (state != "true" && state != "false") || !valid || parsedSection != section || page != 1 {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if err := app.store.changeMemberFollow(r.Context(), actor.ID, username, state == "true"); err != nil {
		if errors.Is(err, follows.ErrBlocked) {
			app.problem(w, r, http.StatusForbidden)
		} else {
			app.contentError(w, r, err)
		}
		return
	}
	seeOther(w, r, currentSite(r).Links.userActivityPath(username, section, 1))
}

func (s store) changeMemberFollow(ctx context.Context, actorID int64, username string, enabled bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var targetID int64
		if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username = $1 AND NOT is_bot`, username).Scan(&targetID); err != nil {
			return err
		}
		if targetID == actorID {
			return errTrustPermission
		}
		if err := follows.LockPair(ctx, tx, actorID, targetID); err != nil {
			return err
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		if policy.suspended || (enabled && policy.silenced) {
			return errTrustPermission
		}
		return follows.Set(ctx, tx, actorID, targetID, enabled)
	})
}

func setMemberBlock(ctx context.Context, tx pgx.Tx, actorID, targetID int64, enabled bool) error {
	if err := follows.LockPair(ctx, tx, actorID, targetID); err != nil {
		return err
	}
	policy, err := lockTrustPolicy(ctx, tx, actorID)
	if err != nil {
		return err
	}
	if policy.suspended {
		return errTrustPermission
	}
	if !enabled {
		result, err := tx.Exec(ctx, `DELETE FROM user_blocks WHERE user_id = $1 AND blocked_id = $2`, actorID, targetID)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return recordMemberBlockEvent(ctx, tx, "user_unblocked", actorID, targetID)
	}
	result, err := tx.Exec(ctx, `INSERT INTO user_blocks (user_id, blocked_id)
		SELECT $1, id FROM users WHERE id = $2 AND account_closed_at IS NULL ON CONFLICT DO NOTHING`, actorID, targetID)
	if err != nil || result.RowsAffected() == 0 {
		return err
	}
	if err := follows.ClearBetween(ctx, tx, actorID, targetID); err != nil {
		return err
	}
	return recordMemberBlockEvent(ctx, tx, "user_blocked", actorID, targetID)
}

func recordMemberBlockEvent(ctx context.Context, tx pgx.Tx, event string, actorID, targetID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, target_user_id)
		VALUES ($1, 0, 0, 0, $2, $3)`, event, actorID, targetID)
	return err
}
