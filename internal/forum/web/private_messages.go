package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/messages"
	"nextbuf/internal/forum/pagination"
)

type privateMessagesView struct {
	Peer                                      messages.Peer
	Items                                     []messages.Conversation
	Messages                                  []messages.Message
	Report                                    messages.Message
	Quote                                     messages.Quote
	Body, Submission, Reason, Error, SendHint string
	Archived, CanSend                         bool
}

func privateRoute(handler func(http.ResponseWriter, *http.Request, sessionUser)) func(http.ResponseWriter, *http.Request, sessionUser) {
	return func(w http.ResponseWriter, r *http.Request, actor sessionUser) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		handler(w, r, actor)
	}
}

func (app *web) registerPrivateMessageRoutes(mux *http.ServeMux) {
	for pattern, handler := range map[string]func(http.ResponseWriter, *http.Request, sessionUser){
		"GET " + messages.Path:                                       app.privateInbox,
		"POST " + messages.Path + "/read-all":                        app.readAllPrivateMessages,
		"POST " + messages.Path + "/preferences":                     app.privatePreferences,
		"GET " + messages.Path + "/new":                              app.composePrivateMessage,
		"POST " + messages.Path + "/new":                             app.composePrivateMessage,
		"GET " + privatePanelPath:                                    app.privatePanelInbox,
		"GET " + privatePanelPath + "/search":                        app.privatePanelSearch,
		"GET " + privatePanelPath + "/peer":                          app.privatePanelConversation,
		"GET " + privatePanelPath + "/{conversation}":                app.privatePanelConversation,
		"POST " + privatePanelPath + "/read":                         app.privatePanelRead,
		"GET " + messages.Path + "/{conversation}":                   app.privateConversation,
		"POST " + messages.Path + "/{conversation}/send":             app.privateConversation,
		"POST " + messages.Path + "/{conversation}/preferences":      app.privateConversationPreferences,
		"GET " + messages.Path + "/{conversation}/image/{message}":   app.privateMessageImage,
		"POST " + messages.Path + "/{conversation}/delete/{message}": app.deletePrivateMessage,
		"GET " + messages.Path + "/{conversation}/report/{message}":  app.reportPrivateMessage,
		"POST " + messages.Path + "/{conversation}/report/{message}": app.reportPrivateMessage,
	} {
		mux.HandleFunc(pattern, app.memberOnly(privateRoute(handler)))
	}
}

func isPrivateMessageDestination(path string) bool {
	target, err := url.ParseRequestURI(path)
	if err != nil || target.EscapedPath() != target.Path {
		return false
	}
	if target.Path == messages.Path || target.Path == messages.Path+"/new" {
		return true
	}
	rest, ok := strings.CutPrefix(target.Path, messages.Path+"/")
	conversation, report, _ := strings.Cut(rest, "/report/")
	return ok && parseAdminNodeID(conversation) > 0 && (conversation == rest || parseAdminNodeID(report) > 0)
}

func privatePageRequest(query url.Values) (pagination.Request, int64, error) {
	request, err := pagination.ReadRequest(query)
	if err != nil || request.Cursor == "" {
		return request, 0, err
	}
	cursor := parseAdminNodeID(request.Cursor)
	if cursor == 0 {
		return request, 0, pagination.ErrCursor
	}
	return request, cursor, nil
}

func (app *web) privateInbox(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	query := r.URL.Query()
	request, cursor, err := privatePageRequest(query)
	box := query.Get("box")
	if err != nil || box != "" && box != "archived" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	archived := box == "archived"
	items, err := messages.Inbox(ctx, app.store.pool, actor.ID, archived, cursor, request.Before)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	path := messages.Path
	if archived {
		path += "?box=archived"
	}
	items, links := pagination.Slice(items, messages.PageSize, request, path, func(item messages.Conversation) string { return strconv.FormatInt(item.LastID, 10) })
	app.render(w, r, http.StatusOK, view{Kind: "private-inbox", Title: "私信", User: actor, Links: links,
		Messages: privateMessagesView{Items: items, Archived: archived}})
}

func (app *web) privatePreferences(w http.ResponseWriter, r *http.Request, _ sessionUser) {
	seeOther(w, r, memberPrivacyPath)
}

func privateTrustHint(site siteSettings) string {
	return "达到信任等级 " + site.TrustLabel(messages.StartTrust) + " 后可以发起新会话。"
}

func privateSendHint(site siteSettings, actor sessionUser, peer messages.Peer) string {
	switch {
	case actor.Silenced:
		return messages.ErrSilenced.Error()
	case peer.Blocked:
		return "已屏蔽这位会员。解除屏蔽后可继续发送。"
	case !peer.CanSend:
		return messages.ErrUnavailable.Error()
	case peer.ConversationID == 0 && !actor.IsAdmin && actor.Trust < messages.StartTrust:
		return privateTrustHint(site)
	default:
		return ""
	}
}

func (app *web) composePrivateMessage(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	username := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("to")))
	if !usernamePattern.MatchString(username) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	peer, err := messages.FindPeer(r.Context(), app.store.pool, actor.ID, 0, username)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Method != http.MethodPost && peer.ConversationID != 0 {
		seeOther(w, r, peer.Path())
		return
	}
	data := privateMessagesView{Peer: peer, Submission: newReplySubmission(), SendHint: privateSendHint(currentSite(r), actor, peer)}
	data.CanSend = data.SendHint == ""
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = app.submitPrivateMessage(w, r, actor, &data)
		if status == 0 {
			return
		}
	}
	app.render(w, r, status, view{Kind: "private-compose", Title: "新私信", User: actor, Messages: data})
}

func (app *web) privateConversation(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("conversation"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	query := r.URL.Query()
	request, cursor, err := privatePageRequest(query)
	var at int64
	if query.Has("at") {
		at = parseAdminNodeID(query.Get("at"))
		if at == 0 || cursor != 0 || r.Method == http.MethodPost {
			err = pagination.ErrCursor
		}
	}
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	peer, err := messages.FindPeer(ctx, app.store.pool, actor.ID, id, "")
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	data := privateMessagesView{Peer: peer, Submission: newReplySubmission(), SendHint: privateSendHint(currentSite(r), actor, peer)}
	data.CanSend = data.SendHint == ""
	status := http.StatusOK
	if r.Method == http.MethodGet && query.Has("quote") {
		messageID := parseAdminNodeID(query.Get("quote"))
		data.Quote, err = messages.FindQuote(ctx, app.store.pool, actor.ID, id, messageID)
		if err != nil {
			app.contentError(w, r, err)
			return
		}
	}
	if r.Method == http.MethodPost {
		status = app.submitPrivateMessage(w, r, actor, &data)
		if status == 0 {
			return
		}
	}
	items, err := messages.Page(ctx, app.store.pool, actor.ID, id, cursor, at, request.Before)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if at != 0 && (len(items) == 0 || items[0].ID != at) {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if r.Method == http.MethodGet && cursor == 0 && at == 0 && len(items) > 0 && items[0].ID > peer.ReadThrough {
		if err := messages.MarkRead(ctx, app.store.pool, actor.ID, id, items[0].ID); err != nil {
			app.databaseError(w, r, err)
			return
		}
		actor, err = app.store.session(ctx, r)
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if actor.ID == 0 {
			app.problem(w, r, http.StatusForbidden)
			return
		}
	}
	if at != 0 {
		request.Cursor = strconv.FormatInt(at, 10)
	}
	items, links := pagination.Slice(items, messages.PageSize, request, peer.Path(), func(item messages.Message) string { return strconv.FormatInt(item.ID, 10) })
	links.Previous, links.Next = links.Next, links.Previous
	if at != 0 {
		links.Next = peer.Path()
	}
	slices.Reverse(items)
	data.Messages = items
	app.render(w, r, status, view{Kind: "private-conversation", Title: "与 " + peer.Name + " 的私信", User: actor, Messages: data, Links: links})
}

func (app *web) submitPrivateMessage(w http.ResponseWriter, r *http.Request, actor sessionUser, data *privateMessagesView) int {
	status := app.sendPrivateMessage(w, r, actor, data)
	if status != 0 && r.Header.Get("Accept") == "application/json" {
		privatePanelError(w, status, data.Error)
		return 0
	}
	if status != 0 {
		if quoteID := parseAdminNodeID(r.PostForm.Get("quote")); quoteID != 0 {
			data.Quote, _ = messages.FindQuote(r.Context(), app.store.pool, actor.ID, data.Peer.ConversationID, quoteID)
		}
	}
	return status
}

func (app *web) sendPrivateMessage(w http.ResponseWriter, r *http.Request, actor sessionUser, data *privateMessagesView) int {
	if !parsePrivateMessageForm(w, r) {
		data.Error = "无法读取私信，请重新提交。"
		return http.StatusBadRequest
	}
	data.Body = normalizePostBody(r.PostForm.Get("body"))
	data.Submission = r.PostForm.Get("submission")
	if !replySubmissionPattern.MatchString(data.Submission) {
		data.Submission = newReplySubmission()
		data.Error = "表单标识无效，请重新提交。"
		return http.StatusUnprocessableEntity
	}
	input := messages.Draft{Body: data.Body, Submission: data.Submission}
	if value := r.PostForm.Get("quote"); value != "" {
		input.QuoteID = parseAdminNodeID(value)
		if input.QuoteID == 0 {
			data.Error = messages.ErrQuote.Error()
			return http.StatusUnprocessableEntity
		}
	}
	var err error
	input.Image, err = readPrivateImage(r)
	if err != nil {
		data.Error = err.Error()
		return http.StatusUnprocessableEntity
	}
	if data.Body == "" && len(input.Image.Data) == 0 || !validPublishText(data.Body, messages.BodyLimit, true) {
		data.Error = "请输入消息或选择图片。正文最多 4,000 个字符。"
		return http.StatusUnprocessableEntity
	}
	conversationID, messageID, err := messages.Send(r.Context(), app.store.pool, actor.ID, data.Peer.ID, data.Peer.ConversationID, input)
	switch {
	case err == nil:
		if r.Header.Get("Accept") == "application/json" {
			writePrivatePanel(w, map[string]string{"conversation": strconv.FormatInt(conversationID, 10), "message": strconv.FormatInt(messageID, 10)})
		} else {
			seeOther(w, r, messages.ConversationPath(conversationID)+"#message-"+strconv.FormatInt(messageID, 10))
		}
	case errors.Is(err, messages.ErrRateLimit):
		data.Error = err.Error()
		return http.StatusTooManyRequests
	case errors.Is(err, messages.ErrTrust):
		data.Error = privateTrustHint(currentSite(r))
		data.CanSend = false
		return http.StatusForbidden
	case errors.Is(err, messages.ErrUnavailable), errors.Is(err, messages.ErrSilenced):
		data.Error = err.Error()
		data.CanSend = false
		return http.StatusForbidden
	case errors.Is(err, messages.ErrSubmission):
		data.Submission = newReplySubmission()
		data.Error = err.Error()
		return http.StatusConflict
	case errors.Is(err, messages.ErrQuote):
		data.Error = err.Error()
		return http.StatusUnprocessableEntity
	default:
		app.contentError(w, r, err)
	}
	return 0
}

func (app *web) privateConversationPreferences(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("conversation"))
	if id == 0 || !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	peer, err := messages.FindPeer(ctx, app.store.pool, actor.ID, id, "")
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	destination := peer.Path()
	kind, value := r.PostForm.Get("kind"), r.PostForm.Get("enabled")
	if value != "true" && value != "false" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	enabled := value == "true"
	switch kind {
	case "archive":
		_, err = app.store.pool.Exec(ctx, `UPDATE private_conversation_members SET archived = $3 WHERE user_id = $1 AND conversation_id = $2`, actor.ID, id, enabled)
		if enabled {
			destination = messages.Path
		}
	case "block":
		err = pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
			return setMemberBlock(ctx, tx, actor.ID, peer.ID, enabled)
		})
	case "mute":
		err = messages.SetMuted(ctx, app.store.pool, actor.ID, id, enabled)
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, destination)
}

func (app *web) reportPrivateMessage(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	conversationID, messageID := parseAdminNodeID(r.PathValue("conversation")), parseAdminNodeID(r.PathValue("message"))
	if conversationID == 0 || messageID == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	ctx := r.Context()
	peer, err := messages.FindPeer(ctx, app.store.pool, actor.ID, conversationID, "")
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	data := privateMessagesView{Peer: peer}
	err = app.store.pool.QueryRow(ctx, `SELECT m.id, u.display_name, m.body, COALESCE(m.image_width, 0), COALESCE(m.image_height, 0),
		EXISTS (SELECT 1 FROM private_message_reports WHERE message_id = m.id)
		FROM private_messages m JOIN users u ON u.id = m.sender_id
		WHERE m.conversation_id = $1 AND m.id = $2 AND m.recipient_id = $3 AND m.hidden_at IS NULL AND m.deleted_at IS NULL`, conversationID, messageID, actor.ID).
		Scan(&data.Report.ID, &data.Report.Name, &data.Report.Body, &data.Report.ImageWidth, &data.Report.ImageHeight, &data.Report.Reported)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		data.Reason = normalizePostBody(r.PostForm.Get("reason"))
		if data.Reason == "" || !validPublishText(data.Reason, messages.ReportLimit, true) {
			status = http.StatusUnprocessableEntity
			data.Error = "请填写 1 至 500 个字符的举报理由。"
		} else {
			_, err := app.store.pool.Exec(ctx, `INSERT INTO private_message_reports (message_id, reporter_id, reason)
				SELECT m.id, m.recipient_id, $4 FROM private_messages m WHERE m.conversation_id = $1
				AND m.id = $2 AND m.recipient_id = $3 AND m.hidden_at IS NULL AND m.deleted_at IS NULL ON CONFLICT (message_id) DO NOTHING`,
				conversationID, messageID, actor.ID, data.Reason)
			if err != nil {
				app.contentError(w, r, err)
				return
			}
			seeOther(w, r, messages.MessageLocation(conversationID, messageID))
			return
		}
	}
	app.render(w, r, status, view{Kind: "private-report", Title: "举报私信", User: actor, Messages: data})
}
