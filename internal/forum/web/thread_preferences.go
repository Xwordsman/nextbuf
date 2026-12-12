package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/topics"
)

type topicNotificationLevel struct {
	Value, Label, Description, Icon string
}

var topicNotificationLevels = []topicNotificationLevel{
	{"watching", "关注", "每条新回帖都通知你，并显示新回帖数。", "ti-bell-ringing"},
	{"tracking", "追踪", "显示新回帖数。有人 @ 你或回复你时通知。", "ti-bell-plus"},
	{"normal", "普通", "有人 @ 你或回复你时通知（默认）。", "ti-bell"},
	{"muted", "静音", "停止接收此主题的通知，并在列表中隐藏它。", "ti-bell-off"},
}

type threadPresentation struct {
	Reading, AuthorBlocked bool
	NodeOwner              bool
	ToggleReadingURL       string
	ActionQuery            string
	ReplyLayoutQuery       string
	ReplyLayout            string
	LegacyFlat             bool
	ReplyView              topics.ReplyView
	AuthorReplies          int
	AscendingURL           string
	DescendingURL          string
	ToggleAuthorURL        string
	ToggleLotteryURL       string
	Level                  topicNotificationLevel
	Levels                 []topicNotificationLevel
}

func (t threadPresentation) Link(path string) string {
	if !t.Reading {
		return path
	}
	link, err := url.Parse(path)
	if err != nil {
		return path
	}
	query := link.Query()
	query.Set("reading", "1")
	link.RawQuery = query.Encode()
	return link.String()
}

func replyPresentation(r *http.Request) threadPresentation {
	params := r.URL.Query()
	return threadPresentation{
		Reading:    params.Get("reading") == "1",
		LegacyFlat: params.Get("view") == "flat",
		ReplyView:  topics.ReplyView{Descending: params.Get("order") == "desc", AuthorOnly: params.Get("author") == "op", HideLottery: params.Get("hide-lottery") == "1"},
	}
}

func (t threadPresentation) moreRepliesURL(path string, root, cursor int) string {
	if cursor == 0 {
		return ""
	}
	position := strconv.Itoa(root)
	return t.ViewURL(path, "floor-replies-"+position, url.Values{
		"post": {position}, "branch": {position}, "child-after": {strconv.Itoa(cursor)},
	})
}

func (t threadPresentation) viewQuery(params url.Values) url.Values {
	if params == nil {
		params = make(url.Values)
	}
	if t.Reading {
		params.Set("reading", "1")
	}
	if t.ReplyView.Descending {
		params.Set("order", "desc")
	}
	if t.ReplyView.AuthorOnly {
		params.Set("author", "op")
	}
	if t.ReplyView.HideLottery {
		params.Set("hide-lottery", "1")
	}
	if t.LegacyFlat {
		params.Set("view", "flat")
	}
	return params
}

func (t threadPresentation) ViewPath(path string) string { return t.ViewURL(path, "", nil) }

func (t threadPresentation) ViewURL(path, fragment string, params url.Values) string {
	return (&url.URL{Path: path, RawQuery: t.viewQuery(params).Encode(), Fragment: fragment}).String()
}

func (t threadPresentation) ReplyURL(links linkSettings, id int64, position int, compose bool) string {
	params := make(url.Values)
	fragment := "post-" + strconv.Itoa(position)
	if position > 1 {
		params.Set("post", strconv.Itoa(position))
	}
	if compose {
		fragment = "reply"
		if position > 1 {
			params.Set("reply-to", strconv.Itoa(position))
		}
	}
	return t.ViewURL(links.TopicPath(id), fragment, params)
}

func threadCursorQuery(query pagination.Request) url.Values {
	params := make(url.Values)
	if query.Cursor != "" {
		key := "after"
		if query.Before {
			key = "before"
		}
		params.Set(key, query.Cursor)
	}
	return params
}

func (s store) threadPresentation(ctx context.Context, r *http.Request, topicID, userID int64, visible bool, query pagination.Request) (threadPresentation, error) {
	path := currentSite(r).Links.TopicPath(topicID)
	data := replyPresentation(r)
	params := data.viewQuery(threadCursorQuery(query))
	if len(params) > 0 {
		data.ActionQuery = "?" + params.Encode()
	}
	reading := data
	reading.Reading = !data.Reading
	data.ToggleReadingURL = reading.ViewURL(path, "", threadCursorQuery(query))
	asc, desc, author := data, data, data
	asc.ReplyView.Descending = false
	desc.ReplyView.Descending = true
	author.ReplyView.AuthorOnly = !data.ReplyView.AuthorOnly
	data.AscendingURL = asc.ViewURL(path, "thread-replies", nil)
	data.DescendingURL = desc.ViewURL(path, "thread-replies", nil)
	data.ToggleAuthorURL = author.ViewURL(path, "thread-replies", nil)
	lottery := data
	lottery.ReplyView.HideLottery = !data.ReplyView.HideLottery
	data.ToggleLotteryURL = lottery.ViewURL(path, "thread-replies", nil)
	if data.ReplyView.AuthorOnly {
		count, err := topics.CountAuthorReplies(ctx, s.pool, topicID)
		if err != nil {
			return data, err
		}
		data.AuthorReplies = count
	}
	if !visible {
		return data, nil
	}
	level := "normal"
	if userID != 0 {
		if err := s.pool.QueryRow(ctx, `SELECT COALESCE(settings.level, 'normal'), b.blocked_id IS NOT NULL,
			EXISTS (SELECT 1 FROM node_memberships m WHERE m.node_id = t.node_id AND m.user_id = $2 AND m.is_owner)
			FROM topics t LEFT JOIN topic_notification_preferences settings ON settings.topic_id = t.id AND settings.user_id = $2
			LEFT JOIN user_blocks b ON b.user_id = $2 AND b.blocked_id = t.author_id WHERE t.id = $1`, topicID, userID).
			Scan(&level, &data.AuthorBlocked, &data.NodeOwner); err != nil {
			return data, err
		}
	}
	data.Levels = topicNotificationLevels
	for _, option := range data.Levels {
		if option.Value == level {
			data.Level = option
			break
		}
	}
	return data, nil
}

func (app *web) setTopicNotification(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	level := r.PostForm.Get("level")
	switch level {
	case "watching", "tracking", "normal", "muted":
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	query, err := pagination.ReadRequest(r.URL.Query())
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		topic, err := lockTopic(ctx, tx, topicID)
		if err != nil {
			return err
		}
		if topic.hidden {
			return pgx.ErrNoRows
		}
		if level == "normal" {
			_, err = tx.Exec(ctx, `DELETE FROM topic_notification_preferences WHERE user_id = $1 AND topic_id = $2`, actor.ID, topicID)
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO topic_notification_preferences (user_id, topic_id, level) VALUES ($1, $2, $3)
			ON CONFLICT (user_id, topic_id) DO UPDATE SET level = EXCLUDED.level,
			tracking_since = CASE WHEN topic_notification_preferences.level = 'muted' AND EXCLUDED.level <> 'muted'
			THEN EXCLUDED.tracking_since ELSE topic_notification_preferences.tracking_since END`, actor.ID, topicID, level)
		return err
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	presentation := replyPresentation(r)
	seeOther(w, r, presentation.ViewURL(currentSite(r).Links.TopicPath(topicID), "", threadCursorQuery(query)))
}
