package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
)

const adminRepliesPath = adminPath + "/forum/replies"
const adminReplyPageSize = 25

type adminReply struct {
	ID, TopicID, AuthorID               int64
	Position                            int
	Title, Author, Username             string
	Summary                             string
	CreatedAt                           time.Time
	Hidden, Deleted                     bool
	NodeOpen, TopicHidden, TopicDeleted bool
}

func (p adminReply) Path() string { return adminRepliesPath + "/" + strconv.FormatInt(p.ID, 10) }

func (p adminReply) PubliclyVisible() bool {
	return p.NodeOpen && !p.TopicHidden && !p.TopicDeleted && !p.Hidden && !p.Deleted
}

func (p adminReply) Location(links linkSettings, back string) string {
	if p.PubliclyVisible() {
		return links.ReplyLocation(p.TopicID, p.Position)
	}
	query := url.Values{"replies": {strings.TrimPrefix(back, "?")}}
	setReplyPageCursor(query, p.Position)
	return adminTopicsPath + "/" + strconv.FormatInt(p.TopicID, 10) + "?" + query.Encode() + "#post-" + strconv.Itoa(p.Position)
}

var adminReplyStates = []adminTopicOption{{"visible", "可见"}, {"hidden", "已隐藏"}, {"trash", "回收站"}}

type adminRepliesView struct {
	Items                           []adminReply
	States                          []adminTopicOption
	ID, Topic, Author, Query, State string
	Total                           int64
	Back, Notice, Error             string
	Reply                           adminReply
}

const adminReplySource = ` FROM posts p JOIN topics t ON t.id = p.topic_id
	JOIN users u ON u.id = p.author_id JOIN nodes n ON n.id = t.node_id
	WHERE p.position > 1 AND p.destroyed_at IS NULL`

const adminReplyColumns = `SELECT p.id, p.topic_id, p.author_id, p.position, t.title, u.display_name, u.username,
	left(p.body, 160) || CASE WHEN char_length(p.body) > 160 THEN '…' ELSE '' END,
	p.created_at, p.is_hidden, p.deleted_at IS NOT NULL, n.is_public, t.is_hidden, t.deleted_at IS NOT NULL`

const adminReplyFilters = adminReplySource + ` AND ($1::bigint = 0 OR p.id = $1)
	AND ($2::bigint = 0 OR p.topic_id = $2) AND ($3 = '' OR strpos(lower(p.body), lower($3)) > 0)
	AND CASE WHEN $4::bigint > 0 THEN p.author_id = $4 ELSE $5 = '' OR lower(u.username) = lower($5) END
	AND CASE $6::text WHEN 'visible' THEN NOT p.is_hidden AND p.deleted_at IS NULL AND ` + topics.PublicFilter + `
	WHEN 'hidden' THEN p.is_hidden AND p.deleted_at IS NULL
	WHEN 'trash' THEN p.deleted_at IS NOT NULL ELSE true END`

var adminReplyNotices = map[string]string{
	"hide": "已隐藏回帖。", "restore": "已取消隐藏回帖。",
	"trash": "回帖已移入回收站。", "restore-trash": "回帖已从回收站恢复。",
	"destroyed": "回帖已彻底销毁。",
}

func adminRepliesURL(query url.Values, page int64, result string) string {
	filters := make(url.Values)
	for _, key := range []string{"id", "topic", "author", "q", "state"} {
		if value := strings.TrimSpace(query.Get(key)); value != "" && validFeedFilter(value) {
			filters.Set(key, value)
		}
	}
	if page > 1 {
		filters.Set("page", strconv.FormatInt(page, 10))
	}
	if adminReplyNotices[result] != "" {
		filters.Set("result", result)
	}
	return (&url.URL{Path: adminRepliesPath, RawQuery: filters.Encode()}).RequestURI()
}

func (app *web) adminReplies(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx, query := r.Context(), r.URL.Query()
	data := adminRepliesView{ID: strings.TrimSpace(query.Get("id")), Topic: strings.TrimSpace(query.Get("topic")),
		Author: strings.TrimSpace(query.Get("author")), Query: strings.TrimSpace(query.Get("q")),
		State: query.Get("state"), States: adminReplyStates, Notice: adminReplyNotices[query.Get("result")]}
	validState := data.State == ""
	for _, option := range data.States {
		validState = validState || data.State == option.Value
	}
	id, topicID := parseAdminNodeID(data.ID), parseAdminNodeID(data.Topic)
	if !validState || data.ID != "" && id == 0 || data.Topic != "" && topicID == 0 ||
		!validFeedFilter(data.Query) || !validFeedFilter(data.Author) || data.Author == "@" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	authorID := parseAdminNodeID(data.Author)
	args := []any{id, topicID, data.Query, authorID, strings.TrimPrefix(data.Author, "@"), data.State}
	if err := app.store.pool.QueryRow(ctx, `SELECT count(*)`+adminReplyFilters, args...).Scan(&data.Total); err != nil {
		app.databaseError(w, r, err)
		return
	}
	page := max(1, parseAdminNodeID(query.Get("page")))
	last := max(1, (data.Total+adminReplyPageSize-1)/adminReplyPageSize)
	if page > last {
		seeOther(w, r, adminRepliesURL(query, last, query.Get("result")))
		return
	}
	rows, err := app.store.pool.Query(ctx, adminReplyColumns+adminReplyFilters+` ORDER BY p.id DESC LIMIT $7 OFFSET $8`,
		append(args, adminReplyPageSize, (page-1)*adminReplyPageSize)...)
	if err == nil {
		data.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminReply])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Back = strings.TrimPrefix(adminRepliesURL(query, page, ""), adminRepliesPath)
	app.render(w, r, http.StatusOK, view{Kind: "admin-replies", Title: "回帖管理", User: actor,
		AdminPage: true, AdminForumPath: adminRepliesPath, AdminReplies: data,
		FeedPages: pagination.Numbered(page, last, func(number int64) string { return adminRepliesURL(query, number, "") })})
}

func (app *web) adminReplyAction(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action := r.PostForm.Get("action")
	switch action {
	case "hide", "restore", "trash", "restore-trash":
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if err := app.store.updateAdminReply(r.Context(), id, actor.ID, action); err != nil {
		app.contentError(w, r, err)
		return
	}
	query := r.URL.Query()
	seeOther(w, r, adminRepliesURL(query, parseAdminNodeID(query.Get("page")), action))
}

type lockedReply struct {
	moderationPost
	wasHidden *bool
}

func lockAdminReply(ctx context.Context, tx pgx.Tx, id, actorID int64, reversePoints bool) (lockedTopic, lockedReply, error) {
	var topicID int64
	var post lockedReply
	err := tx.QueryRow(ctx, `SELECT topic_id FROM posts WHERE id = $1 AND position > 1 AND destroyed_at IS NULL`, id).Scan(&topicID)
	if err != nil {
		return lockedTopic{}, post, err
	}
	topic, err := lockTopicForWrite(ctx, tx, topicID, true)
	if err != nil {
		return topic, post, err
	}
	err = tx.QueryRow(ctx, `SELECT id, position, is_hidden, hidden_before_trash FROM posts
		WHERE id = $1 AND topic_id = $2 AND destroyed_at IS NULL`, id, topicID).
		Scan(&post.id, &post.position, &post.hidden, &post.wasHidden)
	if err != nil {
		return topic, post, err
	}
	if reversePoints {
		if err := points.LockReversalUsers(ctx, tx, topicID, post.position, actorID); err != nil {
			return topic, post, err
		}
	}
	policy, err := lockTrustPolicy(ctx, tx, actorID)
	if err == nil && !policy.canManageForum() {
		err = errTrustPermission
	}
	return topic, post, err
}

func (s store) updateAdminReply(ctx context.Context, id, actorID int64, action string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		topic, post, err := lockAdminReply(ctx, tx, id, actorID, action == "hide" || action == "trash")
		if err != nil {
			return err
		}
		if action == "hide" || action == "restore" {
			if post.wasHidden != nil {
				return pgx.ErrNoRows
			}
			return applyModeration(ctx, tx, topic, post.moderationPost, actorID, action)
		}
		trash := action == "trash"
		if trash == (post.wasHidden != nil) {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE posts SET
			is_hidden = CASE WHEN $2 THEN true ELSE hidden_before_trash END,
			deleted_at = CASE WHEN $2 THEN statement_timestamp() END,
			hidden_before_trash = CASE WHEN $2 THEN is_hidden END WHERE id = $1`, id, trash); err != nil {
			return err
		}
		if (trash && !post.hidden) || (!trash && !*post.wasHidden) {
			if err := refreshReplyActivity(ctx, tx, topic.id); err != nil {
				return err
			}
		}
		if trash {
			if err := points.RevokePost(ctx, tx, topic.id, post.id); err != nil {
				return err
			}
		}
		return recordForumEvent(ctx, tx, visibilityEvent(trash, "post_trashed", "post_restored_from_trash"), topic.nodeID, topic.id, id, actorID)
	})
}
