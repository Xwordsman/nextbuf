package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/points"
)

var errTopicLocked = errors.New("topic is locked")

type lockedTopic struct {
	id, nodeID, authorID int64
	title                string
	nodeSlug             string
	locked, hidden       bool
	deleted, nodePublic  bool
	nodeShowOnHome       bool
}

type moderationPost struct {
	id       int64
	position int
	hidden   bool
}

// Use the same topic lock for all writes, and hold node visibility through commit.
func lockTopic(ctx context.Context, tx pgx.Tx, topicID int64) (lockedTopic, error) {
	return lockTopicForWrite(ctx, tx, topicID, false)
}

func lockTopicForWrite(ctx context.Context, tx pgx.Tx, topicID int64, allowClosed bool) (lockedTopic, error) {
	var topic lockedTopic
	err := tx.QueryRow(ctx, `
		SELECT t.id, t.node_id, t.author_id, t.title, n.slug, t.is_locked, t.is_hidden, t.deleted_at IS NOT NULL, n.is_public, n.show_on_home
		FROM topics t JOIN nodes n ON n.id = t.node_id
		WHERE t.id = $1 AND (n.is_public OR $2) AND (t.deleted_at IS NULL OR $2) FOR UPDATE OF t FOR SHARE OF n
	`, topicID, allowClosed).Scan(&topic.id, &topic.nodeID, &topic.authorID, &topic.title, &topic.nodeSlug, &topic.locked, &topic.hidden, &topic.deleted,
		&topic.nodePublic, &topic.nodeShowOnHome)
	return topic, err
}

func (app *web) contentError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		app.problem(w, r, http.StatusNotFound)
	case errors.Is(err, errPostOwner), errors.Is(err, errTrustPermission):
		app.problem(w, r, http.StatusForbidden)
	default:
		app.databaseError(w, r, err)
	}
}

func (app *web) moderate(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	position, err := strconv.ParseInt(r.PostForm.Get("position"), 10, 32)
	action := r.PostForm.Get("action")
	if err != nil || position < 1 || !validModerationAction(action, int(position)) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	if err := app.store.moderate(r.Context(), topicID, actor.ID, action, int(position)); err != nil {
		app.contentError(w, r, err)
		return
	}
	if position == 1 {
		redirectAfterThreadManagement(w, r, currentSite(r).Links.TopicPath(topicID), actor.ID, action)
		return
	}
	seeOther(w, r, currentSite(r).Links.ReplyLocation(topicID, int(position)))
}

func validModerationAction(action string, position int) bool {
	switch action {
	case "hide", "restore":
		return true
	case "lock", "unlock":
		return position == 1
	default:
		return false
	}
}

func (s store) moderate(ctx context.Context, topicID, actorID int64, action string, position int) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		topic, err := lockTopic(ctx, tx, topicID)
		if err != nil {
			return err
		}
		if action == "hide" {
			if err := points.LockReversalUsers(ctx, tx, topic.id, position, actorID); err != nil {
				return err
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		closing := position == 1 && (action == "lock" || action == "unlock")
		patrol, err := policy.canPatrol(ctx, tx, topic.nodeID)
		if err != nil {
			return err
		}
		if !patrol && !(closing && policy.level == 4 && !policy.silenced && !policy.suspended && !topic.hidden) {
			return errTrustPermission
		}
		post := moderationPost{position: position}
		if err := tx.QueryRow(ctx, `SELECT id, is_hidden FROM posts WHERE topic_id = $1 AND position = $2
			AND deleted_at IS NULL AND destroyed_at IS NULL`,
			topic.id, position).Scan(&post.id, &post.hidden); err != nil {
			return err
		}
		return applyModeration(ctx, tx, topic, post, actorID, action)
	})
}

func applyModeration(ctx context.Context, tx pgx.Tx, topic lockedTopic, post moderationPost, actorID int64, action string) error {
	var event string
	var err error
	switch {
	case action == "lock" || action == "unlock":
		locked := action == "lock"
		if topic.locked == locked {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE topics SET is_locked = $2 WHERE id = $1`, topic.id, locked)
		event = visibilityEvent(locked, "topic_locked", "topic_unlocked")
	case post.position == 1:
		hidden := action == "hide"
		if topic.hidden == hidden {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE topics SET is_hidden = $2 WHERE id = $1`, topic.id, hidden)
		event = visibilityEvent(hidden, "topic_hidden", "topic_restored")
	default:
		hidden := action == "hide"
		if post.hidden == hidden {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE posts SET is_hidden = $2 WHERE id = $1`, post.id, hidden); err != nil {
			return err
		}
		err = refreshReplyActivity(ctx, tx, topic.id)
		event = visibilityEvent(hidden, "post_hidden", "post_restored")
	}
	if err != nil {
		return err
	}
	if action == "hide" {
		if err := points.RevokePost(ctx, tx, topic.id, points.HideScope(post.id, post.position)); err != nil {
			return err
		}
	}
	return recordForumEvent(ctx, tx, event, topic.nodeID, topic.id, post.id, actorID)
}

func refreshReplyActivity(ctx context.Context, tx pgx.Tx, topicID int64) error {
	_, err := tx.Exec(ctx, `
		UPDATE topics t SET reply_count = visible.replies,
			last_activity_at = GREATEST(t.created_at, visible.last_reply_at)
		FROM (SELECT count(*) AS replies, max(created_at) AS last_reply_at
		      FROM posts WHERE topic_id = $1 AND position > 1 AND NOT is_hidden AND deleted_at IS NULL AND destroyed_at IS NULL) visible
		WHERE t.id = $1
	`, topicID)
	return err
}

func visibilityEvent(enabled bool, on, off string) string {
	if enabled {
		return on
	}
	return off
}
