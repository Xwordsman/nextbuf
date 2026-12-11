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

	"nextbuf/internal/forum/messages"
	"nextbuf/internal/forum/pagination"
)

const adminPrivateMessagesPath = adminUsersPath + "/messages"
const adminPrivateReportsPath = adminPrivateMessagesPath + "/reports"

var adminPrivateMessageResolutions = []adminTopicOption{
	{"pending", "待处理"}, {"all", "全部状态"}, {"dismissed", "已驳回"},
	{"confirmed", "已确认并保留"}, {"hidden", "已确认并隐藏"},
}

var errPrivateReportChanged = errors.New("私信举报状态已更新，请查看当前处理结果。")

type adminPrivateReport struct {
	ID, ConversationID, MessageID int64
	Sender, Recipient, Resolution string
	ReportedAt                    time.Time
	Hidden                        bool
}

func (report adminPrivateReport) Status() string {
	if report.Resolution == "hidden" && !report.Hidden {
		return "已确认，消息已恢复"
	}
	for _, option := range adminPrivateMessageResolutions {
		if option.Value == report.Resolution {
			return option.Label
		}
	}
	return "待处理"
}

func (report adminPrivateReport) Path() string {
	return adminPrivateReportsPath + "/" + strconv.FormatInt(report.ID, 10)
}

type adminPrivateAudit struct {
	Actor, Action, Reason string
	ContextIDs            []int64
	CreatedAt             time.Time
}

func (entry adminPrivateAudit) Label() string {
	switch entry.Action {
	case "opened":
		return "查看被举报消息"
	case "context":
		return "查看会话上下文"
	case "restored":
		return "恢复消息"
	default:
		return (adminPrivateReport{Resolution: entry.Action, Hidden: true}).Status()
	}
}

type adminPrivateMessagesView struct {
	Items                                            []adminPrivateReport
	States                                           []adminTopicOption
	State, Sender, Recipient, Conversation, From, To string
	Pending, Matches                                 int64
	Report                                           adminPrivateReport
	Body, Reason, DecisionReason, Issue, Notice      string
	SentAt                                           time.Time
	Context                                          []messages.Message
	ContextOpen                                      bool
	HasImage, Deleted                                bool
	Audit                                            []adminPrivateAudit
	Back, ContextPath, ActionPath                    string
}

func (app *web) registerAdminPrivateMessageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+adminPrivateMessagesPath, app.adminOnly(privateRoute(app.adminPrivateMessageList)))
	mux.HandleFunc("GET "+adminPrivateReportsPath+"/{id}", app.adminOnly(privateRoute(app.adminPrivateMessageDetail)))
	mux.HandleFunc("POST "+adminPrivateReportsPath+"/{id}", app.adminOnly(privateRoute(app.adminPrivateMessageDetail)))
	mux.HandleFunc("GET "+adminPrivateReportsPath+"/{id}/image", app.adminOnly(privateRoute(app.adminPrivateMessageImage)))
}

func adminPrivateMessageFilters(query url.Values, zone *time.Location) (adminPrivateMessagesView, int64, *time.Time, *time.Time, bool) {
	data := adminPrivateMessagesView{
		States: adminPrivateMessageResolutions, State: query.Get("state"),
		Sender: strings.TrimSpace(query.Get("sender")), Recipient: strings.TrimSpace(query.Get("recipient")),
		Conversation: strings.TrimSpace(query.Get("conversation")), From: query.Get("from"), To: query.Get("to"),
	}
	if data.State == "" {
		data.State = "pending"
	}
	conversationID := parseAdminNodeID(data.Conversation)
	if !adminUserOption(data.States, data.State) || !validFeedFilter(data.Sender) || !validFeedFilter(data.Recipient) || data.Conversation != "" && conversationID == 0 {
		return data, 0, nil, nil, false
	}
	var from, until *time.Time
	if data.From != "" {
		date, err := time.ParseInLocation(time.DateOnly, data.From, zone)
		if err != nil {
			return data, 0, nil, nil, false
		}
		from = &date
	}
	if data.To != "" {
		date, err := time.ParseInLocation(time.DateOnly, data.To, zone)
		if err != nil || from != nil && date.Before(*from) {
			return data, 0, nil, nil, false
		}
		end := date.AddDate(0, 0, 1)
		until = &end
	}
	return data, conversationID, from, until, true
}

func (data adminPrivateMessagesView) FilterParams(page int64) url.Values {
	query := make(url.Values)
	if data.State != "" && data.State != "pending" {
		query.Set("state", data.State)
	}
	for key, value := range map[string]string{"sender": data.Sender, "recipient": data.Recipient,
		"conversation": data.Conversation, "from": data.From, "to": data.To} {
		if value != "" {
			query.Set(key, value)
		}
	}
	if page > 1 {
		query.Set("page", strconv.FormatInt(page, 10))
	}
	return query
}

const privateAdminReportSource = ` FROM private_message_reports r JOIN private_messages m ON m.id = r.message_id
	JOIN users sender ON sender.id = m.sender_id JOIN users recipient ON recipient.id = m.recipient_id`

const privateAdminReportColumns = `r.id, m.conversation_id, m.id, sender.username, recipient.username, COALESCE(r.resolution, ''), r.created_at, m.hidden_at IS NOT NULL`

func (app *web) adminPrivateMessageList(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx, query := r.Context(), r.URL.Query()
	data, conversationID, from, until, ok := adminPrivateMessageFilters(query, currentSite(r).Time.local(time.Now()).Location())
	if !ok {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	filters := ` WHERE ($1 = 'all' OR COALESCE(r.resolution, 'pending') = $1)
		AND ($2 = '' OR strpos(sender.username, lower($2)) > 0 OR strpos(lower(sender.display_name), lower($2)) > 0)
		AND ($3 = '' OR strpos(recipient.username, lower($3)) > 0 OR strpos(lower(recipient.display_name), lower($3)) > 0)
		AND ($4::bigint = 0 OR m.conversation_id = $4) AND ($5::timestamptz IS NULL OR r.created_at >= $5)
		AND ($6::timestamptz IS NULL OR r.created_at < $6)`
	args := []any{data.State, data.Sender, data.Recipient, conversationID, from, until}
	if err := app.store.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM private_message_reports WHERE resolution IS NULL),
		(SELECT count(*)`+privateAdminReportSource+filters+`)`, args...).Scan(&data.Pending, &data.Matches); err != nil {
		app.databaseError(w, r, err)
		return
	}
	page := max(1, parseAdminNodeID(query.Get("page")))
	last := max(1, (data.Matches+messages.PageSize-1)/messages.PageSize)
	listURL := func(page int64) string {
		return (&url.URL{Path: adminPrivateMessagesPath, RawQuery: data.FilterParams(page).Encode()}).RequestURI()
	}
	if page > last {
		seeOther(w, r, listURL(last))
		return
	}
	rows, err := app.store.pool.Query(ctx, `SELECT `+privateAdminReportColumns+privateAdminReportSource+filters+
		` ORDER BY r.id DESC LIMIT $7 OFFSET $8`, append(args, messages.PageSize, (page-1)*messages.PageSize)...)
	if err == nil {
		data.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminPrivateReport])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if search := data.FilterParams(page).Encode(); search != "" {
		data.Back = "?" + search
	}
	app.render(w, r, http.StatusOK, view{Kind: "admin-private-messages", Title: "私信管理", User: actor,
		AdminPage: true, AdminUserPath: adminPrivateMessagesPath, AdminMessages: data, FeedPages: pagination.Numbered(page, last, listURL)})
}

func (app *web) adminPrivateMessageDetail(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	query := r.URL.Query()
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	filters, _, _, _, ok := adminPrivateMessageFilters(query, currentSite(r).Time.local(time.Now()).Location())
	if !ok {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	path := (adminPrivateReport{ID: id}).Path()
	params := filters.FilterParams(parseAdminNodeID(query.Get("page")))
	urlFor := func(path string) string { return (&url.URL{Path: path, RawQuery: params.Encode()}).RequestURI() }
	back, actionPath := urlFor(adminPrivateMessagesPath), urlFor(path)
	status, issue, decisionReason := http.StatusOK, "", ""
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		action := r.PostForm.Get("action")
		if !validReportResolution(action) && action != "restored" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		decisionReason = normalizePostBody(r.PostForm.Get("reason"))
		if decisionReason == "" || !validPublishText(decisionReason, messages.ReportLimit, true) {
			status, issue = http.StatusUnprocessableEntity, "请填写 1 至 500 个字符的处理原因。"
		} else {
			err := app.store.resolvePrivateReport(r.Context(), id, actor.ID, action, decisionReason)
			switch {
			case err == nil:
				params.Set("result", "saved")
			case errors.Is(err, errPrivateReportChanged):
				params.Set("result", "changed")
			default:
				app.contentError(w, r, err)
				return
			}
			seeOther(w, r, urlFor(path))
			return
		}
	}
	showContext := query.Get("context") == "1"
	data, err := app.store.readPrivateReport(r.Context(), id, actor.ID, showContext, r.Method != http.MethodHead)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	data.Back, data.ActionPath = back, actionPath
	data.Issue, data.DecisionReason = issue, decisionReason
	params.Set("context", "1")
	data.ContextPath = urlFor(path) + "#private-review-context"
	switch query.Get("result") {
	case "saved":
		data.Notice = "已保存处理结果。"
	case "changed":
		data.Notice = errPrivateReportChanged.Error()
	}
	app.render(w, r, status, view{Kind: "admin-private-message-detail", Title: "私信举报 #" + strconv.FormatInt(id, 10), User: actor,
		AdminPage: true, AdminUserPath: adminPrivateMessagesPath, AdminMessages: data})
}

func (app *web) adminPrivateMessageImage(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	id := parseAdminNodeID(r.PathValue("id"))
	var image messages.Image
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if err := requirePrivateModerator(ctx, tx, actor.ID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT m.image_type, m.image_data`+privateAdminReportSource+`
			WHERE r.id = $1 AND m.image_type IS NOT NULL`, id).Scan(&image.Type, &image.Data); err != nil {
			return err
		}
		return recordPrivateAudit(ctx, tx, id, actor.ID, "opened", "", []int64{})
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	servePrivateMessageImage(w, r, image)
}

func (s store) readPrivateReport(ctx context.Context, id, actorID int64, showContext, recordView bool) (adminPrivateMessagesView, error) {
	data := adminPrivateMessagesView{ContextOpen: showContext}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := requirePrivateModerator(ctx, tx, actorID); err != nil {
			return err
		}
		report := &data.Report
		if err := tx.QueryRow(ctx, `SELECT `+privateAdminReportColumns+`, m.body, m.created_at, r.reason, m.image_type IS NOT NULL, m.deleted_at IS NOT NULL`+privateAdminReportSource+` WHERE r.id = $1`, id).
			Scan(&report.ID, &report.ConversationID, &report.MessageID, &report.Sender, &report.Recipient, &report.Resolution, &report.ReportedAt,
				&report.Hidden, &data.Body, &data.SentAt, &data.Reason, &data.HasImage, &data.Deleted); err != nil {
			return err
		}
		if showContext {
			rows, err := tx.Query(ctx, `SELECT m.id, u.username, u.display_name, COALESCE(u.avatar_key, ''),
				CASE WHEN m.hidden_at IS NULL THEN m.body ELSE '' END, m.created_at, m.hidden_at IS NOT NULL,
				m.deleted_at IS NOT NULL, COALESCE(m.image_width, 0)
				FROM ((SELECT * FROM private_messages WHERE conversation_id = $1 AND id < $2 ORDER BY id DESC LIMIT 2)
				UNION ALL (SELECT * FROM private_messages WHERE conversation_id = $1 AND id > $2 ORDER BY id LIMIT 2)) m
				JOIN users u ON u.id = m.sender_id ORDER BY m.id`, report.ConversationID, report.MessageID)
			if err != nil {
				return err
			}
			data.Context, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (messages.Message, error) {
				var item messages.Message
				err := row.Scan(&item.ID, &item.Username, &item.Name, &item.Avatar, &item.Body, &item.CreatedAt, &item.Hidden, &item.Deleted, &item.ImageWidth)
				return item, err
			})
			if err != nil {
				return err
			}
		}
		if recordView {
			action, contextIDs := "opened", []int64{}
			if showContext {
				action = "context"
				for _, item := range data.Context {
					contextIDs = append(contextIDs, item.ID)
				}
			}
			if err := recordPrivateAudit(ctx, tx, id, actorID, action, "", contextIDs); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT u.username, a.action, a.reason, a.context_message_ids, a.created_at
			FROM private_message_report_audit a JOIN users u ON u.id = a.actor_id WHERE a.report_id = $1 ORDER BY a.id DESC LIMIT 25`, id)
		if err != nil {
			return err
		}
		data.Audit, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminPrivateAudit])
		return err
	})
	return data, err
}

func requirePrivateModerator(ctx context.Context, tx pgx.Tx, actorID int64) error {
	policy, err := lockTrustPolicy(ctx, tx, actorID)
	if err == nil && (!policy.isAdmin || policy.suspended) {
		return errTrustPermission
	}
	return err
}

func recordPrivateAudit(ctx context.Context, tx pgx.Tx, reportID, actorID int64, action, reason string, contextIDs []int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO private_message_report_audit (report_id, actor_id, action, reason, context_message_ids)
		VALUES ($1, $2, $3, $4, $5)`, reportID, actorID, action, reason, contextIDs)
	return err
}

func (s store) resolvePrivateReport(ctx context.Context, id, actorID int64, action, reason string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := requirePrivateModerator(ctx, tx, actorID); err != nil {
			return err
		}
		var messageID, conversationID int64
		var resolution string
		var hidden bool
		if err := tx.QueryRow(ctx, `SELECT m.id, m.conversation_id, COALESCE(r.resolution, ''), m.hidden_at IS NOT NULL
			FROM private_message_reports r JOIN private_messages m ON m.id = r.message_id WHERE r.id = $1 FOR NO KEY UPDATE OF r, m`, id).
			Scan(&messageID, &conversationID, &resolution, &hidden); err != nil {
			return err
		}
		if action == "restored" {
			if resolution != "hidden" || !hidden {
				return errPrivateReportChanged
			}
		} else {
			if resolution != "" {
				return errPrivateReportChanged
			}
			if _, err := tx.Exec(ctx, `UPDATE private_message_reports SET resolution = $2 WHERE id = $1`, id, action); err != nil {
				return err
			}
		}
		if action == "hidden" || action == "restored" {
			if err := messages.SetHidden(ctx, tx, conversationID, messageID, action == "hidden"); err != nil {
				return err
			}
		}
		return recordPrivateAudit(ctx, tx, id, actorID, action, reason, []int64{})
	})
}
