package web

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
)

const nodeListPageSize = 24

func (app *web) registerNodeMemberRoutes(mux *http.ServeMux) {
	for pattern, handler := range map[string]func(http.ResponseWriter, *http.Request, sessionUser){
		"GET " + nodeMinePath:                    app.myNodes,
		"GET " + nodeApplyPath:                   app.nodeApply,
		"POST " + nodeApplyPath:                  app.nodeApply,
		"POST /nodes/applications/{id}/withdraw": app.withdrawNodeApplication,
		"POST /nodes/membership/{id}":            app.changeNodeMembership,
		"POST /nodes/notifications/{id}":         app.changeNodeNotification,
		"POST /nodes/bookmarks/{id}":             app.changeNodeBookmark,
		"GET /nodes/report/{id}":                 app.reportNode,
		"POST /nodes/report/{id}":                app.reportNode,
		"GET /nodes/manage/{id}":                 app.nodeManage,
		"POST /nodes/manage/{id}":                app.nodeManage,
	} {
		mux.HandleFunc(pattern, app.memberOnly(privateRoute(handler)))
	}
}

func nodeLoginDestination(path string, links linkSettings) bool {
	target, err := url.ParseRequestURI(path)
	if err != nil || target.IsAbs() || target.Host != "" || target.EscapedPath() != target.Path {
		return false
	}
	switch target.Path {
	case nodeMinePath, nodeApplyPath:
		return true
	}
	if id, ok := strings.CutPrefix(target.Path, "/nodes/manage/"); ok {
		return parseAdminNodeID(id) > 0
	}
	kind, slug, tail := links.match(target.Path)
	return kind == "node" && tail == "" && slugPattern.MatchString(slug) && links.NodePath(slug) == path
}

func (app *web) nodeListPage(w http.ResponseWriter, r *http.Request) (int64, bool) {
	page := int64(1)
	if value := r.URL.Query().Get("page"); value != "" {
		page = parseAdminNodeID(value)
	}
	if page == 0 || page > math.MaxInt64/nodeListPageSize {
		app.problem(w, r, http.StatusNotFound)
		return 0, false
	}
	return page, true
}

func (app *web) setNodePagination(w http.ResponseWriter, r *http.Request, data *view, page, count int64, path string, params url.Values) bool {
	last := (count-1)/nodeListPageSize + 1
	if page > last {
		app.problem(w, r, http.StatusNotFound)
		return false
	}
	if last <= 1 {
		return true
	}
	data.FeedPages = pagination.Numbered(page, last, func(p int64) string {
		if params == nil {
			params = make(url.Values)
		}
		if p > 1 {
			params.Set("page", strconv.FormatInt(p, 10))
		} else {
			params.Del("page")
		}
		return (&url.URL{Path: path, RawQuery: params.Encode()}).RequestURI()
	})
	return true
}

func (app *web) renderNodeMemberPage(w http.ResponseWriter, r *http.Request, status int, data view) {
	if !data.AdminPage {
		if err := app.loadPublicSidebars(r.Context(), &data); err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	app.render(w, r, status, data)
}

func (app *web) myNodes(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	page, ok := app.nodeListPage(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	tab := query.Get("tab")
	data := view{Kind: "my-nodes", Title: "我的节点", User: actor,
		NodeMemberships: nodeMembershipView{Tab: tab, Notice: query.Get("result")}}
	params := url.Values{}
	if tab != "" {
		params.Set("tab", tab)
	}
	ctx := r.Context()
	var count int64
	var err error
	switch tab {
	case "applications":
		if rawID := query.Get("application"); rawID != "" {
			id := parseAdminNodeID(rawID)
			rows, err := app.store.pool.Query(ctx, nodeApplicationSelect+` WHERE a.applicant_id = $1 AND a.id = $2`, actor.ID, id)
			if err != nil {
				app.databaseError(w, r, err)
				return
			}
			item, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[nodeApplication])
			if err != nil {
				app.contentError(w, r, err)
				return
			}
			data.NodeApplications.Items = []nodeApplication{item}
			data.NodeApplications.Single, count = true, 1
		} else {
			data.NodeApplications.Items, count, err = app.store.listNodeApplications(ctx, actor.ID, "all", "", page)
		}
	case "", "joined", "managed":
		data.NodeMemberships.Nodes, count, err = app.store.memberNodes(ctx, actor.ID, tab == "managed", page)
	default:
		app.problem(w, r, http.StatusNotFound)
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if app.setNodePagination(w, r, &data, page, count, nodeMinePath, params) {
		app.renderNodeMemberPage(w, r, http.StatusOK, data)
	}
}

func (s store) memberNodes(ctx context.Context, actorID int64, managed bool, page int64) ([]joinedNode, int64, error) {
	const filter = ` FROM node_memberships m JOIN nodes n ON n.id = m.node_id JOIN node_categories c ON c.id = n.category_id
		WHERE m.user_id = $1 AND (NOT $2 OR m.is_owner)`
	var count int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+filter, actorID, managed).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+joinedNodeColumns+filter+` ORDER BY m.joined_at DESC, m.node_id DESC LIMIT $3 OFFSET $4`,
		actorID, managed, nodeListPageSize, (page-1)*nodeListPageSize)
	if err != nil {
		return nil, 0, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[joinedNode])
	return items, count, err
}

func (s store) listNodeApplications(ctx context.Context, actorID int64, status, search string, page int64) ([]nodeApplication, int64, error) {
	const filter = ` WHERE ($1::bigint = 0 OR a.applicant_id = $1) AND ($2 = 'all' OR a.status = $2)
		AND ($3 = '' OR strpos(lower(a.name), lower($3)) > 0 OR strpos(a.slug, lower($3)) > 0 OR strpos(u.username, lower($3)) > 0)`
	var count int64
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM node_applications a JOIN users u ON u.id = a.applicant_id`+filter,
		actorID, status, search).Scan(&count)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, nodeApplicationSelect+filter+` ORDER BY a.id DESC LIMIT $4 OFFSET $5`,
		actorID, status, search, nodeListPageSize, (page-1)*nodeListPageSize)
	if err != nil {
		return nil, 0, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[nodeApplication])
	return items, count, err
}

func (app *web) adminNodeApplications(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	page, ok := app.nodeListPage(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	data := nodeApplicationView{Tab: query.Get("status"), Query: strings.TrimSpace(query.Get("q"))}
	switch data.Tab {
	case "":
		data.Tab = "pending"
	case "pending", "approved", "rejected", "withdrawn", "all":
	default:
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if !validFeedFilter(data.Query) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	items, count, err := app.store.listNodeApplications(r.Context(), 0, data.Tab, data.Query, page)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Items = items
	result := view{Kind: "admin-node-applications", Title: "节点申请", User: actor, AdminPage: true, AdminForumPath: adminNodesPath, NodeApplications: data}
	params := url.Values{"status": {data.Tab}}
	if data.Query != "" {
		params.Set("q", data.Query)
	}
	if app.setNodePagination(w, r, &result, page, count, adminNodeReviewPath, params) {
		app.render(w, r, http.StatusOK, result)
	}
}
