package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

func phpTopicID(query string) (int64, bool) {
	ref, ok := strings.CutPrefix(query, "topic-show-id-")
	if !ok {
		return 0, false
	}
	ref, ok = strings.CutSuffix(strings.SplitN(ref, "&", 2)[0], ".htm")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseUint(ref, 10, 63)
	return int64(id), err == nil && id != 0
}

func (app *web) redirectPHPFloor(w http.ResponseWriter, r *http.Request, topicID int64, rawFloor string, actor sessionUser, canPatrol bool) {
	floor, err := strconv.ParseUint(rawFloor, 10, 31)
	if err != nil || floor == 0 {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	var position int
	err = app.store.pool.QueryRow(r.Context(), `SELECT p.position
		FROM php_legacy.post_map m JOIN posts p ON p.id = m.post_id
		WHERE m.topic_id = $1 AND m.source_table = 'bbs_reply' AND m.source_floor = $2
		AND p.destroyed_at IS NULL AND (NOT p.is_hidden OR $3) AND (p.deleted_at IS NULL OR $4)
		AND NOT EXISTS (SELECT 1 FROM user_blocks WHERE user_id = $5 AND blocked_id = p.author_id)
		ORDER BY m.source_id LIMIT 1`, topicID, floor, canPatrol, actor.IsAdmin, actor.ID).Scan(&position)
	if errors.Is(err, pgx.ErrNoRows) {
		// The explicit fragment replaces the old browser hash when no reply remains.
		redirectLinkAddress(w, r, currentSite(r).Links.TopicPath(topicID)+"#thread-replies")
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	redirectLinkAddress(w, r, replyPresentation(r).ReplyURL(currentSite(r).Links, topicID, position, false))
}
