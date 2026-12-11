package web

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/chat"
	"nextbuf/internal/forum/messages"
)

const communityChatPath = "/chat/community"

func (app *web) registerCommunityChatRoutes(mux *http.ServeMux) {
	for pattern, handler := range map[string]func(http.ResponseWriter, *http.Request, sessionUser){
		"GET " + communityChatPath:                        app.communityChatHistory,
		"POST " + communityChatPath + "/send":             app.sendCommunityChat,
		"POST " + communityChatPath + "/read":             app.readCommunityChat,
		"POST " + communityChatPath + "/preferences":      app.communityChatPreferences,
		"POST " + communityChatPath + "/delete/{message}": app.deleteCommunityChat,
		"GET " + communityChatPath + "/image/{message}":   app.communityChatImage,
	} {
		mux.HandleFunc(pattern, app.memberRoute(privateRoute(handler), false))
	}
}

type chatPanelSummary struct {
	ReadThrough string `json:"readThrough"`
	FirstUnread string `json:"firstUnread"`
	Unread      int    `json:"unread"`
	Muted       bool   `json:"muted"`
	Preview     string `json:"preview"`
	*privatePanelTime
}

func chatSummary(settings timeSettings, summary chat.Summary) chatPanelSummary {
	result := chatPanelSummary{ReadThrough: panelID(summary.ReadThrough), FirstUnread: panelID(summary.FirstUnread),
		Unread: summary.Unread, Muted: summary.Muted, Preview: summary.Preview}
	if summary.LastAt != nil {
		label := panelTime(settings, *summary.LastAt, true)
		result.privatePanelTime = &label
		if summary.LastName != "" {
			result.Preview = summary.LastName + "：" + result.Preview
		}
	}
	return result
}

func chatPanelMessages(site siteSettings, items []chat.Message) []privatePanelMessage {
	result := make([]privatePanelMessage, 0, len(items))
	for _, item := range items {
		author := panelMember(site.Links, item.Username, item.Name, item.AvatarKey)
		if item.Username == "" {
			author.ProfileURL = ""
		}
		message := privatePanelMessage{
			privatePanelTime: panelTime(site.Time, item.CreatedAt, false), Author: &author,
			ID: panelID(item.ID), Body: item.Body, Mine: item.Mine, Deleted: item.Deleted,
			ImageWidth: item.ImageWidth, ImageHeight: item.ImageHeight,
		}
		if item.ImageWidth > 0 {
			message.ImageURL = communityChatPath + "/image/" + message.ID
		}
		if item.Quote.ID != 0 {
			message.Quote = &privatePanelQuote{panelID(item.Quote.ID), item.Quote.Name, item.Quote.Preview}
		}
		result = append(result, message)
	}
	return result
}

func (app *web) communityChatHistory(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	query := r.URL.Query()
	site := currentSite(r)
	if query.Get("summary") == "1" {
		result, err := chat.Status(r.Context(), app.store.pool, actor.ID)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		writePrivatePanel(w, chatSummary(site.Time, result))
		return
	}
	var page chat.HistoryRequest
	cursors := 0
	for key, cursor := range map[string]*int64{"older": &page.Older, "newer": &page.Newer, "at": &page.At} {
		if !query.Has(key) {
			continue
		}
		*cursor = parseAdminNodeID(query.Get(key))
		cursors++
		if *cursor == 0 || cursors > 1 {
			privatePanelError(w, http.StatusBadRequest, "消息位置无效。")
			return
		}
	}
	if query.Has("since") {
		var err error
		page.Checking = true
		page.Since, err = strconv.ParseInt(query.Get("since"), 10, 64)
		page.First, page.Through = parseAdminNodeID(query.Get("first")), parseAdminNodeID(query.Get("through"))
		if err != nil || page.Since < 0 || page.First == 0 || page.Through < page.First || page.Older != 0 || page.At != 0 {
			privatePanelError(w, http.StatusBadRequest, "消息位置无效。")
			return
		}
	}
	result, err := chat.ReadHistory(r.Context(), app.store.pool, actor.ID, page)
	if errors.Is(err, pgx.ErrNoRows) {
		privatePanelError(w, http.StatusNotFound, "这条消息已无法查看。")
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	hint := ""
	if actor.Silenced {
		hint = chat.ErrSilenced.Error()
	}
	writePrivatePanel(w, struct {
		chatPanelSummary
		SendHint string                `json:"sendHint"`
		Moderate bool                  `json:"moderate"`
		Older    string                `json:"older"`
		Revision string                `json:"revision"`
		Latest   bool                  `json:"latest"`
		Reload   bool                  `json:"reload,omitempty"`
		Messages []privatePanelMessage `json:"messages"`
		Changes  []privatePanelMessage `json:"changes,omitempty"`
	}{
		chatPanelSummary: chatSummary(site.Time, result.Summary), SendHint: hint, Moderate: actor.IsAdmin,
		Older: panelID(result.Older), Revision: strconv.FormatInt(result.Revision, 10), Latest: result.Latest, Reload: result.Reload,
		Messages: chatPanelMessages(site, result.Messages), Changes: chatPanelMessages(site, result.Changes),
	})
}

func (app *web) sendCommunityChat(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if actor.Silenced {
		privatePanelError(w, http.StatusForbidden, chat.ErrSilenced.Error())
		return
	}
	if !parsePrivateMessageForm(w, r) {
		privatePanelError(w, http.StatusBadRequest, "无法读取消息，请重新提交。")
		return
	}
	input := messages.Draft{Body: normalizePostBody(r.PostForm.Get("body")), Submission: r.PostForm.Get("submission")}
	if !replySubmissionPattern.MatchString(input.Submission) {
		privatePanelError(w, http.StatusUnprocessableEntity, "表单标识无效，请重新提交。")
		return
	}
	if value := r.PostForm.Get("quote"); value != "" {
		input.QuoteID = parseAdminNodeID(value)
		if input.QuoteID == 0 {
			privatePanelError(w, http.StatusUnprocessableEntity, messages.ErrQuote.Error())
			return
		}
	}
	var err error
	input.Image, err = readPrivateImage(r)
	if err != nil {
		privatePanelError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if input.Body == "" && len(input.Image.Data) == 0 || !validPublishText(input.Body, messages.BodyLimit, true) {
		privatePanelError(w, http.StatusUnprocessableEntity, "请输入消息或选择图片。正文最多 4,000 个字符。")
		return
	}
	id, err := chat.Send(r.Context(), app.store.pool, actor.ID, input)
	switch {
	case err == nil:
		writePrivatePanel(w, map[string]string{"message": panelID(id)})
	case errors.Is(err, chat.ErrRateLimit):
		privatePanelError(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, chat.ErrSilenced):
		privatePanelError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, messages.ErrSubmission):
		privatePanelError(w, http.StatusConflict, err.Error())
	case errors.Is(err, messages.ErrQuote):
		privatePanelError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		app.contentError(w, r, err)
	}
}

func (app *web) readCommunityChat(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		privatePanelError(w, http.StatusBadRequest, "消息位置无效。")
		return
	}
	through := parseAdminNodeID(r.PostForm.Get("through"))
	if through == 0 {
		privatePanelError(w, http.StatusBadRequest, "消息位置无效。")
		return
	}
	if err := chat.MarkRead(r.Context(), app.store.pool, actor.ID, through); err != nil {
		app.databaseError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *web) communityChatPreferences(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		privatePanelError(w, http.StatusBadRequest, "无效的频道设置。")
		return
	}
	value := r.PostForm.Get("enabled")
	if r.PostForm.Get("kind") != "mute" || (value != "true" && value != "false") {
		privatePanelError(w, http.StatusBadRequest, "无效的频道设置。")
		return
	}
	if err := chat.SetMuted(r.Context(), app.store.pool, actor.ID, value == "true"); err != nil {
		app.databaseError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *web) deleteCommunityChat(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("message"))
	if err := chat.Delete(r.Context(), app.store.pool, actor.ID, id, actor.IsAdmin); err != nil {
		app.contentError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (app *web) communityChatImage(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	image, err := chat.GetImage(r.Context(), app.store.pool, parseAdminNodeID(r.PathValue("message")))
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	servePrivateMessageImage(w, r, image)
}
