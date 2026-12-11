package web

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/points"
)

func (app *web) adminReplyDestroy(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	rows, err := app.store.pool.Query(r.Context(), adminReplyColumns+adminReplySource+` AND p.id = $1 AND p.deleted_at IS NOT NULL`, id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	post, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[adminReply])
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	query := r.URL.Query()
	page := parseAdminNodeID(query.Get("page"))
	data := view{Kind: "admin-reply-destroy", Title: "彻底销毁回帖", User: actor, AdminPage: true, AdminForumPath: adminRepliesPath,
		AdminReplies: adminRepliesView{Reply: post, Back: adminRepliesURL(query, page, "")}}
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if parseAdminNodeID(strings.TrimSpace(r.PostForm.Get("confirmation"))) != id {
		data.AdminReplies.Error = "请输入这条回帖的 ID。"
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if err := app.store.destroyReply(r.Context(), id, actor.ID); err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, adminRepliesURL(query, page, "destroyed"))
}

func (s store) destroyReply(ctx context.Context, id, actorID int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		topic, post, err := lockAdminReply(ctx, tx, id, actorID, true)
		if err != nil {
			return err
		}
		if post.wasHidden == nil {
			return pgx.ErrNoRows
		}
		if err := points.RevokePost(ctx, tx, topic.id, id); err != nil {
			return err
		}
		// The floor and its ID remain valid for incoming links and directed replies.
		if _, err := tx.Exec(ctx, `UPDATE posts SET body = '', public_body = NULL, reply_to_position = NULL, revision = 0,
			deleted_at = NULL, hidden_before_trash = NULL, destroyed_at = statement_timestamp() WHERE id = $1`, id); err != nil {
			return err
		}
		position := strconv.Itoa(post.position)
		if _, err := tx.Exec(ctx, `UPDATE uploads SET post_id = NULL, content_review_id = NULL, delete_after = statement_timestamp()
			WHERE NOT is_avatar AND (post_id = $1 OR content_review_id IN (
				SELECT id FROM content_reviews WHERE topic_id = $2 AND kind = 'edit' AND payload->>'Position' = $3
			))`, id, topic.id, position); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM content_reviews WHERE topic_id = $1 AND kind = 'edit' AND payload->>'Position' = $2`,
			topic.id, position); err != nil {
			return err
		}
		for _, statement := range []string{
			`DELETE FROM reply_notifications WHERE post_id = $1`,
			`DELETE FROM reply_reactions WHERE post_id = $1`,
			`DELETE FROM point_first_likes WHERE post_id = $1`,
			`DELETE FROM post_reports WHERE post_id = $1`,
			`DELETE FROM trust_post_reads WHERE post_id = $1`,
		} {
			if _, err := tx.Exec(ctx, statement, id); err != nil {
				return err
			}
		}
		return recordForumEvent(ctx, tx, "post_destroyed", topic.nodeID, topic.id, id, actorID)
	})
}
