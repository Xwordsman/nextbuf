package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/trust"
)

const adminReportsPath = adminPath + "/forum/reports"
const adminReportPageSize = 25

type adminReport struct {
	ID, TopicID                         int64
	Position                            int
	Title                               string
	Kind, Reason, Resolution            string
	Reporter, ReporterUsername          string
	ReporterLevel                       int
	Author, AuthorUsername, Resolver    string
	CreatedAt                           time.Time
	ResolvedAt                          *time.Time
	NodeOpen, TopicHidden, TopicDeleted bool
	PostHidden, PostDeleted             bool
	NodeID                              int64
	NodeSlug                            string
}

func (report adminReport) Path() string {
	if report.NodeID != 0 {
		return adminReportsPath + "/node/" + strconv.FormatInt(report.ID, 10)
	}
	return adminReportsPath + "/" + strconv.FormatInt(report.ID, 10)
}

func (report adminReport) Location(back string, links linkSettings, admin bool) string {
	if report.NodeID != 0 {
		if admin {
			return adminNodeEditPath(report.NodeID)
		}
		return links.NodePath(report.NodeSlug)
	}
	query := url.Values{"reports": {strings.TrimPrefix(back, "?")}}
	setReplyPageCursor(query, report.Position)
	location := url.URL{Path: adminTopicsPath + "/" + strconv.FormatInt(report.TopicID, 10),
		RawQuery: query.Encode(), Fragment: "post-" + strconv.Itoa(report.Position)}
	return location.String()
}

func (report adminReport) Category() string { return reportCategoryLabel(report.Kind) }

func (report adminReport) Status() string {
	switch report.Resolution {
	case "confirmed":
		if report.NodeID != 0 {
			return "已确认"
		}
		return "已确认并保留"
	case "hidden":
		return "已确认并隐藏"
	case "dismissed":
		return "已驳回"
	default:
		return "待处理"
	}
}

type adminReportsView struct {
	Items                       []adminReport
	Levels                      [5]trust.Rules
	State, Target, Back, Notice string
	Total, Pending, Matches     int64
}

var adminReportNotices = map[string]string{
	"resolved": "已处理举报。",
	"already":  "这条举报已处理，原裁决已保留。",
	"trash":    "被举报内容已在回收站。请选择确认并保留或驳回。",
}

func validAdminReportState(state string) bool {
	return state == "" || state == "pending" || state == "all" || validReportResolution(state)
}

func validAdminReportTarget(target string) bool {
	return target == "" || target == "topic" || target == "reply" || target == "node"
}

func adminReportsURL(query url.Values, page int64, result string) string {
	filters := make(url.Values)
	if state := query.Get("state"); validAdminReportState(state) && state != "" && state != "pending" {
		filters.Set("state", state)
	}
	if target := query.Get("target"); validAdminReportTarget(target) && target != "" {
		filters.Set("target", target)
	}
	if page > 1 {
		filters.Set("page", strconv.FormatInt(page, 10))
	}
	if adminReportNotices[result] != "" {
		filters.Set("result", result)
	}
	return (&url.URL{Path: adminReportsPath, RawQuery: filters.Encode()}).RequestURI()
}

const adminReportSource = ` FROM post_reports r JOIN posts p ON p.id = r.post_id`

const adminReportQueue = `WITH queue AS (
	SELECT r.id, p.topic_id, p.position, 0::bigint AS node_id, r.reporter_id, r.kind, r.reason, r.created_at, r.resolved_at, r.resolved_by, r.resolution` + adminReportSource + `
	UNION ALL
	SELECT r.id, NULL, 0, r.node_id, r.reporter_id, r.kind, r.reason, r.created_at, r.resolved_at, r.resolved_by, r.resolution FROM node_reports r
) `

const adminReportFilter = `($1 = 'all' OR COALESCE(r.resolution, 'pending') = $1)
	AND CASE $2::text WHEN 'topic' THEN r.position = 1 WHEN 'reply' THEN r.position > 1 WHEN 'node' THEN r.node_id <> 0 ELSE true END`

func (app *web) adminReports(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx, query := r.Context(), r.URL.Query()
	data := adminReportsView{State: query.Get("state"), Target: query.Get("target"), Notice: adminReportNotices[query.Get("result")]}
	if !validAdminReportState(data.State) || !validAdminReportTarget(data.Target) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if data.State == "" {
		data.State = "pending"
	}
	if err := app.store.pool.QueryRow(ctx, adminReportQueue+`SELECT count(*), count(*) FILTER (WHERE r.resolved_at IS NULL),
		count(*) FILTER (WHERE `+adminReportFilter+`) FROM queue r`, data.State, data.Target).
		Scan(&data.Total, &data.Pending, &data.Matches); err != nil {
		app.databaseError(w, r, err)
		return
	}
	page := max(1, parseAdminNodeID(query.Get("page")))
	last := max(1, (data.Matches+adminReportPageSize-1)/adminReportPageSize)
	if page > last {
		seeOther(w, r, adminReportsURL(query, last, query.Get("result")))
		return
	}
	rows, err := app.store.pool.Query(ctx, adminReportQueue+`SELECT r.id, COALESCE(t.id, 0), r.position, COALESCE(t.title, n.name), r.kind, r.reason,
		COALESCE(r.resolution, ''), reporter.display_name, reporter.username, reporter.trust_level,
		COALESCE(author.display_name, ''), COALESCE(author.username, ''), COALESCE(resolver.display_name, ''), r.created_at, r.resolved_at,
		n.is_public, COALESCE(t.is_hidden, false), t.deleted_at IS NOT NULL, COALESCE(p.is_hidden, false), p.deleted_at IS NOT NULL, r.node_id, n.slug
		FROM (SELECT * FROM queue r WHERE `+adminReportFilter+` ORDER BY r.created_at DESC, r.node_id DESC, r.id DESC LIMIT $3 OFFSET $4) r
		LEFT JOIN topics t ON t.id = r.topic_id JOIN nodes n ON n.id = COALESCE(t.node_id, r.node_id)
		LEFT JOIN posts p ON p.topic_id = r.topic_id AND p.position = r.position
		JOIN users reporter ON reporter.id = r.reporter_id LEFT JOIN users author ON author.id = p.author_id
		LEFT JOIN users resolver ON resolver.id = r.resolved_by
		ORDER BY r.created_at DESC, r.node_id DESC, r.id DESC`,
		data.State, data.Target, adminReportPageSize, (page-1)*adminReportPageSize)
	if err == nil {
		data.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminReport])
	}
	if err == nil && len(data.Items) > 0 {
		data.Levels, err = trust.LoadRules(ctx, app.store.pool)
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Back = strings.TrimPrefix(adminReportsURL(query, page, ""), adminReportsPath)
	app.render(w, r, http.StatusOK, view{Kind: "admin-reports", Title: "举报管理", User: actor,
		AdminPage: true, AdminForumPath: adminReportsPath, AdminReports: data,
		FeedPages: pagination.Numbered(page, last, func(number int64) string { return adminReportsURL(query, number, "") })})
}

func (app *web) adminResolveNodeReport(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	resolution := r.PostForm.Get("resolution")
	if resolution != "confirmed" && resolution != "dismissed" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	result := "resolved"
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		if !policy.canManageForum() {
			return errTrustPermission
		}
		var nodeID int64
		var resolved bool
		if err := tx.QueryRow(ctx, `SELECT node_id, resolved_at IS NOT NULL FROM node_reports WHERE id = $1 FOR UPDATE`, id).Scan(&nodeID, &resolved); err != nil {
			return err
		}
		if resolved {
			result = "already"
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE node_reports SET resolved_at = now(), resolved_by = $2, resolution = $3 WHERE id = $1`, id, actor.ID, resolution); err != nil {
			return err
		}
		event := visibilityEvent(resolution == "confirmed", "node_report_confirmed", "node_report_dismissed")
		return recordForumEvent(ctx, tx, event, nodeID, 0, 0, actor.ID)
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	query := r.URL.Query()
	seeOther(w, r, adminReportsURL(query, parseAdminNodeID(query.Get("page")), result))
}

func (app *web) adminResolveReport(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	resolution := r.PostForm.Get("resolution")
	if !validReportResolution(resolution) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	var topicID int64
	var position int
	if err := app.store.pool.QueryRow(ctx, `SELECT p.topic_id, p.position`+adminReportSource+` WHERE r.id = $1`, id).
		Scan(&topicID, &position); err != nil {
		app.contentError(w, r, err)
		return
	}
	applied, err := app.store.resolveReport(ctx, topicID, position, id, actor.ID, resolution, true)
	result := "resolved"
	switch {
	case errors.Is(err, errReportInTrash):
		result = "trash"
	case err != nil:
		app.contentError(w, r, err)
		return
	case !applied:
		result = "already"
	}
	query := r.URL.Query()
	seeOther(w, r, adminReportsURL(query, parseAdminNodeID(query.Get("page")), result))
}
