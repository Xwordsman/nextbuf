package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/messages"
)

const privatePanelPath = messages.Path + "/panel"

type privatePanelCounts struct {
	Unread        int `json:"unread"`
	Notifications int `json:"notifications"`
}

type privatePanelMember struct {
	Username   string `json:"username"`
	Name       string `json:"name"`
	Avatar     string `json:"avatar"`
	ProfileURL string `json:"profileURL"`
}

type privatePanelTime struct {
	DateTime string `json:"dateTime"`
	Time     string `json:"time"`
	Title    string `json:"timeTitle"`
}

type privatePanelItem struct {
	privatePanelMember
	privatePanelTime
	ID          string `json:"id"`
	LastMessage string `json:"lastMessage"`
	Preview     string `json:"preview"`
	Unread      bool   `json:"unread"`
	Muted       bool   `json:"muted"`
}

type privatePanelMessage struct {
	privatePanelTime
	Author      *privatePanelMember `json:"author,omitempty"`
	ID          string              `json:"id"`
	Body        string              `json:"body"`
	Mine        bool                `json:"mine"`
	Hidden      bool                `json:"hidden"`
	Deleted     bool                `json:"deleted"`
	ImageURL    string              `json:"imageURL,omitempty"`
	ImageWidth  int                 `json:"imageWidth,omitempty"`
	ImageHeight int                 `json:"imageHeight,omitempty"`
	Quote       *privatePanelQuote  `json:"quote,omitempty"`
}

type privatePanelQuote struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Preview string `json:"preview"`
}

func panelMessage(settings timeSettings, conversationID int64, item messages.Message) privatePanelMessage {
	result := privatePanelMessage{
		privatePanelTime: panelTime(settings, item.CreatedAt, false),
		ID:               panelID(item.ID), Body: item.Body, Mine: item.Mine, Hidden: item.Hidden, Deleted: item.Deleted,
		ImageWidth: item.ImageWidth, ImageHeight: item.ImageHeight,
	}
	if item.ImageWidth > 0 {
		result.ImageURL = item.ImagePath(conversationID)
	}
	if item.Quote.ID != 0 {
		result.Quote = &privatePanelQuote{panelID(item.Quote.ID), item.Quote.Name, item.Quote.Preview}
	}
	return result
}

func panelMember(links linkSettings, username, name, avatar string) privatePanelMember {
	return privatePanelMember{Username: username, Name: name, Avatar: avatarURL(username, avatar), ProfileURL: links.UserPath(username)}
}

func panelTime(settings timeSettings, t time.Time, preview bool) privatePanelTime {
	label := settings.local(t).Format("15:04")
	if preview {
		label = settings.Display(t)
	}
	return privatePanelTime{DateTime: dateTime(t), Time: label, Title: settings.Absolute(t)}
}

func panelID(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}

func writePrivatePanel(w http.ResponseWriter, value any) {
	writePrivatePanelJSON(w, http.StatusOK, value)
}

func writePrivatePanelJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func privatePanelError(w http.ResponseWriter, status int, text string) {
	writePrivatePanelJSON(w, status, map[string]string{"message": text})
}

func (app *web) privatePanelInbox(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	counts := privatePanelCounts{actor.UnreadConversations, actor.UnreadNotifications}
	query := r.URL.Query()
	if query.Get("summary") == "1" {
		writePrivatePanel(w, counts)
		return
	}
	older := parseAdminNodeID(query.Get("older"))
	if query.Has("older") && older == 0 {
		privatePanelError(w, http.StatusBadRequest, "会话位置无效。")
		return
	}
	items, err := messages.Inbox(r.Context(), app.store.pool, actor.ID, false, older, false)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	result := struct {
		privatePanelCounts
		Items []privatePanelItem `json:"items"`
		Older string             `json:"older"`
	}{privatePanelCounts: counts, Items: make([]privatePanelItem, 0, min(len(items), messages.PageSize))}
	if len(items) > messages.PageSize {
		items = items[:messages.PageSize]
		result.Older = panelID(items[len(items)-1].LastID)
	}
	site := currentSite(r)
	for _, item := range items {
		result.Items = append(result.Items, privatePanelItem{
			privatePanelMember: panelMember(site.Links, item.Username, item.Name, item.Avatar),
			privatePanelTime:   panelTime(site.Time, item.CreatedAt, true),
			ID:                 panelID(item.ID), LastMessage: panelID(item.LastID), Preview: item.Preview, Unread: item.Unread, Muted: item.Muted,
		})
	}
	writePrivatePanel(w, result)
}

func (app *web) privatePanelSearch(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	result := make([]privatePanelMember, 0)
	if term != "" && !actor.Silenced {
		if !utf8.ValidString(term) || utf8.RuneCountInString(term) > 64 || strings.ContainsRune(term, 0) {
			privatePanelError(w, http.StatusBadRequest, "请输入有效的用户名或昵称。")
			return
		}
		peers, err := messages.SearchPeers(r.Context(), app.store.pool, actor.ID, term, actor.IsAdmin || actor.Trust >= messages.StartTrust)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		for _, peer := range peers {
			result = append(result, panelMember(currentSite(r).Links, peer.Username, peer.Name, peer.Avatar))
		}
	}
	writePrivatePanel(w, result)
}

func (app *web) privatePanelConversation(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	query := r.URL.Query()
	id := parseAdminNodeID(r.PathValue("conversation"))
	username := strings.ToLower(strings.TrimSpace(query.Get("to")))
	if id == 0 && (r.PathValue("conversation") != "" || !usernamePattern.MatchString(username)) {
		privatePanelError(w, http.StatusNotFound, "找不到这位会员或会话。")
		return
	}
	var cursor, at int64
	var newer bool
	for _, key := range []string{"older", "newer", "at"} {
		if !query.Has(key) {
			continue
		}
		value := parseAdminNodeID(query.Get(key))
		if value == 0 || cursor != 0 || at != 0 || id == 0 {
			privatePanelError(w, http.StatusBadRequest, "消息位置无效。")
			return
		}
		if key == "at" {
			at = value
		} else {
			cursor, newer = value, key == "newer"
		}
	}
	var since, first, through int64
	checking := query.Has("since")
	if checking {
		var err error
		since, err = strconv.ParseInt(query.Get("since"), 10, 64)
		first, through = parseAdminNodeID(query.Get("first")), parseAdminNodeID(query.Get("through"))
		if id == 0 || err != nil || since < 0 || first == 0 || through < first || at != 0 || (cursor != 0 && !newer) {
			privatePanelError(w, http.StatusBadRequest, "消息位置无效。")
			return
		}
	}
	ctx := r.Context()
	peer, err := messages.FindPeer(ctx, app.store.pool, actor.ID, id, username)
	if errors.Is(err, pgx.ErrNoRows) {
		privatePanelError(w, http.StatusNotFound, "找不到这位会员或会话。")
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	result := struct {
		privatePanelMember
		ID          string                `json:"id"`
		Path        string                `json:"path"`
		SendURL     string                `json:"sendURL"`
		SendHint    string                `json:"sendHint"`
		ReadThrough string                `json:"readThrough"`
		Older       string                `json:"older"`
		Latest      bool                  `json:"latest"`
		Muted       bool                  `json:"muted"`
		Revision    string                `json:"revision"`
		Changes     []privatePanelMessage `json:"changes,omitempty"`
		Reload      bool                  `json:"reload,omitempty"`
		Messages    []privatePanelMessage `json:"messages"`
	}{
		privatePanelMember: panelMember(currentSite(r).Links, peer.Username, peer.Name, peer.Avatar),
		ID:                 panelID(peer.ConversationID), Path: peer.ComposePath(), SendURL: peer.ComposePath(),
		SendHint: privateSendHint(currentSite(r), actor, peer), ReadThrough: panelID(peer.ReadThrough),
		Latest: true, Muted: peer.Muted, Revision: strconv.FormatInt(peer.Revision, 10), Messages: make([]privatePanelMessage, 0),
	}
	if peer.ConversationID != 0 {
		result.Path, result.SendURL = peer.Path(), peer.Path()+"/send"
		settings := currentSite(r).Time
		if checking && since < peer.Revision {
			changed, err := messages.Changes(ctx, app.store.pool, actor.ID, peer.ConversationID, since, first, through)
			if err != nil {
				app.databaseError(w, r, err)
				return
			}
			if len(changed) > messages.PageSize*4 {
				result.Reload = true
			} else {
				for _, item := range changed {
					result.Changes = append(result.Changes, panelMessage(settings, peer.ConversationID, item))
				}
			}
		}
		if checking && !newer {
			writePrivatePanel(w, result)
			return
		}
		items, err := messages.Page(ctx, app.store.pool, actor.ID, peer.ConversationID, cursor, at, newer)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if at != 0 && (len(items) == 0 || items[0].ID != at || items[0].Hidden || items[0].Deleted) {
			privatePanelError(w, http.StatusNotFound, "这条消息已无法查看。")
			return
		}
		hasMore := len(items) > messages.PageSize
		if hasMore {
			items = items[:messages.PageSize]
		}
		if !newer {
			slices.Reverse(items)
			if hasMore {
				result.Older = panelID(items[0].ID)
			}
		}
		result.Latest = at == 0 && cursor == 0 || (at != 0 && at >= peer.LastID) || (newer && !hasMore)
		for _, item := range items {
			result.Messages = append(result.Messages, panelMessage(settings, peer.ConversationID, item))
		}
	}
	writePrivatePanel(w, result)
}

func (app *web) privatePanelRead(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		privatePanelError(w, http.StatusBadRequest, "消息位置无效。")
		return
	}
	conversation, through := parseAdminNodeID(r.PostForm.Get("conversation")), parseAdminNodeID(r.PostForm.Get("through"))
	if conversation == 0 || through == 0 {
		privatePanelError(w, http.StatusBadRequest, "消息位置无效。")
		return
	}
	ctx := r.Context()
	var permitted bool
	err := app.store.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM private_messages
		WHERE id = $3 AND conversation_id = $2 AND $1 IN (sender_id, recipient_id))`, actor.ID, conversation, through).Scan(&permitted)
	if err == nil && !permitted {
		privatePanelError(w, http.StatusNotFound, "找不到这条消息。")
		return
	}
	if err == nil {
		err = messages.MarkRead(ctx, app.store.pool, actor.ID, conversation, through)
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
