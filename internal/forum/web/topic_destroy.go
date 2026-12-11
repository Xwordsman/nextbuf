package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/points"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/postenhance"
)

func (app *web) adminTopicDestroy(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	topic, ok := app.loadAdminTopic(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	data := view{Kind: "admin-topic-destroy", Title: "彻底销毁主题", User: actor, AdminPage: true, AdminForumPath: adminTopicsPath,
		AdminTopics: adminTopicsView{Topic: topic, Back: adminTopicsURL(query, parseAdminNodeID(query.Get("page")))}}
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if parseAdminNodeID(strings.TrimSpace(r.PostForm.Get("confirmation"))) != topic.ID {
		data.AdminTopics.Error = "请输入这篇主题的 ID。"
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if err := app.store.destroyTopic(r.Context(), topic.ID, actor.ID); err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, adminTopicResult(query, parseAdminNodeID(query.Get("page")), "destroyed"))
}

func (s store) destroyTopic(ctx context.Context, id, actorID int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := lockTopicForWrite(ctx, tx, id, true); err != nil {
			return err
		}
		activity, err := postenhance.Lock(ctx, tx, id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if activity.Status == "open" {
			if err := postenhance.LockCancellationUsers(ctx, tx, id, actorID, true); err != nil {
				return err
			}
		}
		topic, post, err := lockAdminTopic(ctx, tx, id, actorID, true)
		if err != nil {
			return err
		}
		if err := points.RevokePost(ctx, tx, id, 0); err != nil {
			return err
		}
		if activity.Status == "open" {
			if _, err := postenhance.Cancel(ctx, tx, activity); err != nil {
				return err
			}
			if err := recordForumEvent(ctx, tx, "post_enhancement_cancelled", topic.nodeID, id, post.id, actorID); err != nil {
				return err
			}
		}
		// Detach files immediately while reserving their names until cleanup.
		if _, err := tx.Exec(ctx, `UPDATE uploads SET post_id = NULL, content_review_id = NULL, delete_after = statement_timestamp()
			WHERE NOT is_avatar AND (post_id IN (SELECT id FROM posts WHERE topic_id = $1)
			OR content_review_id IN (SELECT id FROM content_reviews WHERE topic_id = $1))`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM posts WHERE topic_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM topics WHERE id = $1`, id); err != nil {
			return err
		}
		if err := aiagents.CancelTopicJobs(ctx, tx, id); err != nil {
			return err
		}
		return recordForumEvent(ctx, tx, "topic_destroyed", topic.nodeID, id, post.id, actorID)
	})
}
