package web

import (
	"context"
	"errors"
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

const adminTopicsPath = adminPath + "/forum/topics"
const adminTopicPageSize = 25

type adminTopic struct {
	ID, Views                                                              int64
	Title, Node, Author, Username                                          string
	CreatedAt                                                              time.Time
	Replies                                                                int
	NodeOpen, Pinned, Featured, Locked, Hidden, Deleted, Promoted, Demoted bool
	NodePinned                                                             bool
	DeletedAt                                                              *time.Time
	LastReplyAt                                                            *time.Time
	LastReplyAuthor                                                        string
}

func (t adminTopic) Path() string { return adminTopicsPath + "/" + strconv.FormatInt(t.ID, 10) }

type adminTopicOption struct {
	Value, Label string
}

var adminTopicStates = []adminTopicOption{
	{"visible", "可见"}, {"hidden", "已隐藏"}, {"closed", "节点已关闭"},
	{"pinned", "已置顶"}, {"node-pinned", "节点置顶"}, {"featured", "精华"}, {"locked", "已锁定"},
	{"promoted", "已提升"}, {"demoted", "已下沉"}, {"trash", "回收站"},
}

type adminTopicsView struct {
	Items                                  []adminTopic
	Nodes                                  []adminTopicOption
	States                                 []adminTopicOption
	Total                                  int64
	Query, Author, ID, Node, State, Notice string
	Topic                                  adminTopic
	Back, Error                            string
}

const adminTopicFilters = topics.Source + ` WHERE ($1::bigint = 0 OR t.id = $1)
	AND ($2::bigint = 0 OR n.id = $2) AND ($3 = '' OR strpos(lower(t.title), lower($3)) > 0)
	AND ($4 = '' OR lower(u.username) = lower($4)) AND CASE $5::text
	WHEN 'visible' THEN NOT t.is_hidden AND t.deleted_at IS NULL AND n.is_public WHEN 'hidden' THEN t.is_hidden AND t.deleted_at IS NULL
	WHEN 'closed' THEN NOT n.is_public AND t.deleted_at IS NULL WHEN 'pinned' THEN t.is_pinned AND t.deleted_at IS NULL
	WHEN 'node-pinned' THEN t.is_node_pinned AND t.deleted_at IS NULL
	WHEN 'featured' THEN t.is_featured AND t.deleted_at IS NULL WHEN 'locked' THEN t.is_locked AND t.deleted_at IS NULL
	WHEN 'promoted' THEN isfinite(t.feed_rank_at) AND NOT t.lottery_rank_held AND t.deleted_at IS NULL WHEN 'demoted' THEN t.feed_rank_at = '-infinity' AND t.deleted_at IS NULL
	WHEN 'trash' THEN t.deleted_at IS NOT NULL
	ELSE true END`

const adminTopicColumns = `SELECT t.id, t.view_count, t.title, n.name, u.display_name, u.username,
	t.created_at, t.reply_count, n.is_public, t.is_pinned, t.is_featured, t.is_locked, t.is_hidden,
	(t.deleted_at IS NOT NULL), COALESCE(isfinite(t.feed_rank_at), false) AND NOT t.lottery_rank_held, COALESCE(t.feed_rank_at = '-infinity', false), t.is_node_pinned, t.deleted_at,
	last_reply.created_at, COALESCE(last_reply.display_name, '')`

const adminTopicLastReply = ` LEFT JOIN LATERAL (
	SELECT p.created_at, author.display_name FROM posts p JOIN users author ON author.id = p.author_id
	WHERE p.topic_id = t.id AND p.position > 1 AND NOT p.is_hidden
	ORDER BY p.position DESC LIMIT 1) last_reply ON true`

func adminTopicsURL(query url.Values, page int64) string {
	filters := make(url.Values)
	for _, key := range []string{"id", "node", "state", "q", "author"} {
		if value := strings.TrimSpace(query.Get(key)); value != "" && validFeedFilter(value) {
			filters.Set(key, value)
		}
	}
	if page > 1 {
		filters.Set("page", strconv.FormatInt(page, 10))
	}
	return (&url.URL{Path: adminTopicsPath, RawQuery: filters.Encode()}).RequestURI()
}

func (app *web) adminTopics(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx, query := r.Context(), r.URL.Query()
	data := adminTopicsView{ID: strings.TrimSpace(query.Get("id")), Node: query.Get("node"), State: query.Get("state"),
		Query: strings.TrimSpace(query.Get("q")), Author: strings.TrimSpace(query.Get("author")), States: adminTopicStates}
	stateValid := data.State == ""
	for _, option := range adminTopicStates {
		stateValid = stateValid || data.State == option.Value
	}
	id, node := parseAdminNodeID(data.ID), parseAdminNodeID(data.Node)
	if !stateValid || data.ID != "" && id == 0 || data.Node != "" && node == 0 ||
		!validFeedFilter(data.Query) || !validFeedFilter(data.Author) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	page := max(1, parseAdminNodeID(query.Get("page")))
	args := []any{id, node, data.Query, strings.TrimPrefix(data.Author, "@"), data.State}
	if err := app.store.pool.QueryRow(ctx, `SELECT count(*)`+adminTopicFilters, args...).Scan(&data.Total); err != nil {
		app.databaseError(w, r, err)
		return
	}
	last := max(1, (data.Total+adminTopicPageSize-1)/adminTopicPageSize)
	result := query.Get("result")
	data.Notice = adminTopicActions[result].Notice
	if result == "destroyed" {
		data.Notice = "主题已彻底销毁。"
	}
	if page > last {
		if data.Notice == "" {
			result = ""
		}
		seeOther(w, r, adminTopicResult(query, last, result))
		return
	}
	rows, err := app.store.pool.Query(ctx, `WITH page_topics AS (SELECT t.id`+adminTopicFilters+`
		ORDER BY t.id DESC LIMIT $6 OFFSET $7) `+adminTopicColumns+topics.Source+
		` JOIN page_topics ON page_topics.id = t.id `+adminTopicLastReply+` ORDER BY t.id DESC`,
		append(args, adminTopicPageSize, (page-1)*adminTopicPageSize)...)
	if err == nil {
		data.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminTopic])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	rows, err = app.store.pool.Query(ctx, `SELECT id::text, name || CASE WHEN is_public THEN '' ELSE '（关闭）' END FROM nodes ORDER BY sort_order, id`)
	if err == nil {
		data.Nodes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminTopicOption])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	canonical, _ := url.Parse(adminTopicsURL(query, page))
	if canonical.RawQuery != "" {
		data.Back = "?" + canonical.RawQuery
	}
	app.render(w, r, http.StatusOK, view{Kind: "admin-topics", Title: "主题管理", User: actor,
		AdminPage: true, AdminForumPath: adminTopicsPath, AdminTopics: data,
		FeedPages: pagination.Numbered(page, last, func(number int64) string { return adminTopicsURL(query, number) })})
}

func (app *web) loadAdminTopic(w http.ResponseWriter, r *http.Request) (adminTopic, bool) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return adminTopic{}, false
	}
	rows, err := app.store.pool.Query(r.Context(), adminTopicColumns+topics.Source+adminTopicLastReply+` WHERE t.id = $1`, id)
	if err == nil {
		var topic adminTopic
		topic, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[adminTopic])
		if err == nil {
			return topic, true
		}
	}
	app.contentError(w, r, err)
	return adminTopic{}, false
}

func (app *web) adminTopicPreview(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	topic, ok := app.loadAdminTopic(w, r)
	if !ok {
		return
	}
	query, err := pagination.ReadRequest(r.URL.Query())
	var position int64
	if err == nil && query.Cursor != "" {
		position, err = strconv.ParseInt(query.Cursor, 10, 32)
		if position < 1 {
			err = pagination.ErrCursor
		}
	}
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	items, err := topics.ReadPosts(r.Context(), app.store.pool, topic.ID, int(position), query.Before, topics.Reader{Admin: true}, true, false)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	filters := r.URL.Query()
	back := adminTopicsURL(filters, parseAdminNodeID(filters.Get("page")))
	path := strings.Replace(back, adminTopicsPath, topic.Path(), 1)
	section := adminTopicsPath
	if filters.Has("reports") {
		reportFilters, err := url.ParseQuery(filters.Get("reports"))
		if err != nil {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		back = adminReportsURL(reportFilters, parseAdminNodeID(reportFilters.Get("page")), "")
		rawFilters := strings.TrimPrefix(strings.TrimPrefix(back, adminReportsPath), "?")
		path = topic.Path() + "?" + url.Values{"reports": {rawFilters}}.Encode()
		section = adminReportsPath
	} else if filters.Has("attachments") {
		attachmentFilters, err := url.ParseQuery(filters.Get("attachments"))
		if err != nil {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		back = adminAttachmentsURL(attachmentFilters, parseAdminNodeID(attachmentFilters.Get("page")))
		rawFilters := strings.TrimPrefix(strings.TrimPrefix(back, adminAttachmentsPath), "?")
		path = topic.Path() + "?" + url.Values{"attachments": {rawFilters}}.Encode()
		section = adminAttachmentsPath
	} else if filters.Has("replies") {
		replyFilters, err := url.ParseQuery(filters.Get("replies"))
		if err != nil {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		back = adminRepliesURL(replyFilters, parseAdminNodeID(replyFilters.Get("page")), "")
		rawFilters := strings.TrimPrefix(strings.TrimPrefix(back, adminRepliesPath), "?")
		path = topic.Path() + "?" + url.Values{"replies": {rawFilters}}.Encode()
		section = adminRepliesPath
	}
	posts, links := pagination.Slice(items, topics.PostPageSize, query, path, func(p topics.Post) string { return strconv.Itoa(p.Position) })
	app.render(w, r, http.StatusOK, view{Kind: "admin-topic-preview", Title: topic.Title, User: actor,
		AdminPage: true, AdminForumPath: section, Posts: posts, Links: links,
		AdminTopics: adminTopicsView{Topic: topic, Back: back}})
}

type adminTopicAction struct {
	Column, Value, Event, Notice string
}

var adminTopicActions = map[string]adminTopicAction{
	"pin":         {"is_pinned", "true", "topic_pinned", "已置顶主题。"},
	"unpin":       {"is_pinned", "false", "topic_unpinned", "已取消置顶。"},
	"node-pin":    {"is_node_pinned", "true", "topic_node_pinned", "主题已在所属节点内置顶。"},
	"node-unpin":  {"is_node_pinned", "false", "topic_node_unpinned", "已取消节点内置顶。"},
	"feature":     {"is_featured", "true", "topic_featured", "已设为精华。"},
	"unfeature":   {"is_featured", "false", "topic_unfeatured", "已取消精华。"},
	"highlight":   {Event: "topic_highlighted", Notice: "已高亮主题。"},
	"unhighlight": {Event: "topic_unhighlighted", Notice: "已取消高亮。"},
	"promote":     {"feed_rank_at", "clock_timestamp()", "topic_promoted", "已提升主题。"},
	"demote":      {"feed_rank_at", "'-infinity'::timestamptz", "topic_demoted", "已下沉主题。"},
	"reset-rank":  {"feed_rank_at", "NULL", "topic_rank_reset", "已恢复默认排序。"},
	"hide":        {Notice: "已隐藏主题。"}, "restore": {Notice: "已恢复主题。"},
	"trash": {Notice: "主题已移入回收站。"}, "restore-trash": {Notice: "主题已从回收站恢复。"},
	"lock": {Notice: "已锁定主题。"}, "unlock": {Notice: "已解锁主题。"},
}

func (app *web) adminTopicAction(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	action := r.PostForm.Get("action")
	if _, ok := adminTopicActions[action]; !ok {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if err := app.store.updateAdminTopic(r.Context(), id, actor.ID, action); err != nil {
		app.contentError(w, r, err)
		return
	}
	query := r.URL.Query()
	seeOther(w, r, adminTopicResult(query, parseAdminNodeID(query.Get("page")), action))
}

func adminTopicResult(query url.Values, page int64, result string) string {
	destination, _ := url.Parse(adminTopicsURL(query, page))
	if result == "" {
		return destination.RequestURI()
	}
	filters := destination.Query()
	filters.Set("result", result)
	destination.RawQuery = filters.Encode()
	return destination.RequestURI()
}

func (s store) updateAdminTopic(ctx context.Context, id, actorID int64, action string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		topic, post, err := lockAdminTopic(ctx, tx, id, actorID, action == "hide")
		if err != nil {
			return err
		}
		return applyAdminTopicAction(ctx, tx, topic, post, actorID, action)
	})
}

func applyAdminTopicAction(ctx context.Context, tx pgx.Tx, topic lockedTopic, post moderationPost, actorID int64, action string) error {
	if validModerationAction(action, 1) {
		return applyModeration(ctx, tx, topic, post, actorID, action)
	}
	change, ok := adminTopicActions[action]
	if !ok {
		return errors.New("unknown topic action")
	}
	if action == "highlight" || action == "unhighlight" {
		return applyTopicHighlight(ctx, tx, topic, post, actorID, action, nil)
	}
	if action == "trash" || action == "restore-trash" {
		deleted := action == "trash"
		updated, err := tx.Exec(ctx, `UPDATE topics SET deleted_at = CASE WHEN $2::boolean THEN clock_timestamp() ELSE NULL END,
			deleted_by = CASE WHEN $2::boolean THEN $3::bigint ELSE NULL END
			WHERE id = $1 AND (deleted_at IS NULL) = $2`, topic.id, deleted, actorID)
		if err != nil || updated.RowsAffected() == 0 {
			return err
		}
		return recordForumEvent(ctx, tx, changeEvent(action), topic.nodeID, topic.id, post.id, actorID)
	}
	condition := change.Column + " IS DISTINCT FROM " + change.Value
	if change.Column == "feed_rank_at" {
		change.Value += ", lottery_rank_held = false"
	}
	updated, err := tx.Exec(ctx, `UPDATE topics SET `+change.Column+` = `+change.Value+` WHERE id = $1 AND `+condition, topic.id)
	if err != nil || updated.RowsAffected() == 0 {
		return err
	}
	return recordForumEvent(ctx, tx, change.Event, topic.nodeID, topic.id, post.id, actorID)
}

func changeEvent(action string) string {
	if action == "trash" {
		return "topic_trashed"
	}
	return "topic_restored_from_trash"
}

func lockAdminTopic(ctx context.Context, tx pgx.Tx, id, actorID int64, reversePoints bool) (lockedTopic, moderationPost, error) {
	topic, err := lockTopicForWrite(ctx, tx, id, true)
	post := moderationPost{position: 1}
	if err != nil {
		return topic, post, err
	}
	if reversePoints {
		if err := points.LockReversalUsers(ctx, tx, id, 1, actorID); err != nil {
			return topic, post, err
		}
	}
	policy, err := lockTrustPolicy(ctx, tx, actorID)
	if err != nil {
		return topic, post, err
	}
	if !policy.canManageForum() {
		return topic, post, errTrustPermission
	}
	err = tx.QueryRow(ctx, `SELECT id, is_hidden FROM posts WHERE topic_id = $1 AND position = 1`, id).Scan(&post.id, &post.hidden)
	return topic, post, err
}
