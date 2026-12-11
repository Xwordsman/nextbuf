package web

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/trust"
)

const adminUsersPath = adminPath + "/users"
const adminUserPageSize = 25

var adminUserPages = [...]adminNavPage{
	{Path: adminUsersPath, Title: "用户管理"},
	{Path: adminGroupsPath, Title: "管理组"},
	{Path: adminBadgesPath, Title: "徽章管理"},
	{Path: adminPrivateMessagesPath, Title: "私信管理"},
}

func isAdminUserPath(path string) bool {
	target, err := url.ParseRequestURI(path)
	if err != nil || target.EscapedPath() != target.Path {
		return false
	}
	for _, page := range adminUserPages {
		if page.Path == target.Path {
			return true
		}
	}
	if target.Path == adminGroupsPath+"/new" || target.Path == adminBadgesPath+"/new" {
		return true
	}
	if id, ok := strings.CutPrefix(target.Path, adminPrivateReportsPath+"/"); ok {
		return parseAdminNodeID(id) > 0
	}
	if rest, ok := strings.CutPrefix(target.Path, adminBadgesPath+"/"); ok {
		id, action, _ := strings.Cut(rest, "/")
		return parseAdminNodeID(id) > 0 && (action == "awards" || action == "edit")
	}
	if rest, ok := strings.CutPrefix(target.Path, adminGroupsPath+"/"); ok {
		id, action, _ := strings.Cut(rest, "/")
		return action == "edit" && parseAdminNodeID(id) > 0
	}
	rest, ok := strings.CutPrefix(target.Path, adminUsersPath+"/")
	id, action, _ := strings.Cut(rest, "/")
	return ok && action == "edit" && parseAdminNodeID(id) > 0
}

func (app *web) registerAdminUserRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+adminUsersPath, app.adminOnly(app.adminUsers))
	mux.HandleFunc("GET "+adminUsersPath+"/{id}/edit", app.adminOnly(app.adminUserEdit))
	mux.HandleFunc("POST "+adminUsersPath+"/{id}/edit", app.adminOnly(app.adminUserEdit))
	app.registerAdminGroupRoutes(mux)
	app.registerAdminBadgeRoutes(mux)
	app.registerAdminPrivateMessageRoutes(mux)
}

type adminUser struct {
	ID                            int64
	Username, Name, Email, Avatar string
	Admin                         bool
	GroupID                       int64
	GroupName                     string
	Trust                         int
	TrustLocked                   bool
	Balance                       int64
	RegisteredAt, LastLoginAt     *time.Time
	RegistrationIP, LastLoginIP   string
	SilencedUntil, SuspendedUntil *time.Time
}

func (u adminUser) EditPath() string {
	return adminUsersPath + "/" + strconv.FormatInt(u.ID, 10) + "/edit"
}

const adminUserColumns = `u.id, u.username, u.display_name, COALESCE(u.email, ''), COALESCE(u.avatar_key, ''),
	u.is_admin, u.admin_group_id, g.name, u.trust_level, u.trust_locked, u.copper_balance, u.registered_at, u.last_login_at,
	COALESCE(host(u.registration_ip), ''), COALESCE(host(u.last_login_ip), ''),
	CASE WHEN u.silenced_until > now() THEN u.silenced_until END,
	CASE WHEN u.suspended_until > now() THEN u.suspended_until END`

var adminUserStates = []adminTopicOption{{"normal", "正常"}, {"silence", "禁言"}, {"suspend", "停权"}}
var adminUserIPFields = []adminTopicOption{{"registration", "注册 IP"}, {"login", "登录 IP"}}

type adminUsersView struct {
	Items                           []adminUser
	Query, Role, Trust, State       string
	IPField, IP, Back               string
	Roles, Levels, States, IPFields []adminTopicOption
	Total                           int64
}

func (s store) adminUserLevels(ctx context.Context) ([]adminTopicOption, error) {
	rules, err := trust.LoadRules(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	options := make([]adminTopicOption, len(rules))
	for level, rule := range rules {
		options[level] = adminTopicOption{strconv.Itoa(level), fmt.Sprintf("TL%d %s", level, rule.Name)}
	}
	return options, nil
}

func adminUserOption(options []adminTopicOption, value string) bool {
	for _, option := range options {
		if option.Value == value {
			return true
		}
	}
	return false
}

func adminUsersURL(query url.Values, page int64) string {
	filters := make(url.Values)
	for _, key := range []string{"q", "role", "trust", "state", "ip_field", "ip"} {
		if value := strings.TrimSpace(query.Get(key)); value != "" && validFeedFilter(value) {
			filters.Set(key, value)
		}
	}
	if filters.Get("ip") == "" || filters.Get("ip_field") == "registration" {
		filters.Del("ip_field")
	}
	if page > 1 {
		filters.Set("page", strconv.FormatInt(page, 10))
	}
	return (&url.URL{Path: adminUsersPath, RawQuery: filters.Encode()}).RequestURI()
}

const adminUserFilters = ` FROM users u JOIN admin_groups g ON g.id = u.admin_group_id WHERE NOT u.is_bot AND
	($1 = '' OR u.id = $2 OR strpos(lower(u.username), lower($1)) > 0 OR strpos(lower(u.display_name), lower($1)) > 0)
	AND ($3::bigint = 0 OR u.admin_group_id = $3)
	AND ($4::smallint = -1 OR u.trust_level = $4)
	AND CASE $5::text WHEN 'silence' THEN u.silenced_until > now() WHEN 'suspend' THEN u.suspended_until > now()
		WHEN 'normal' THEN (u.silenced_until > now()) IS NOT TRUE AND (u.suspended_until > now()) IS NOT TRUE ELSE true END
	AND (NULLIF($6, '') IS NULL OR CASE $7::text WHEN 'login' THEN u.last_login_ip ELSE u.registration_ip END = NULLIF($6, '')::inet)`

func (app *web) adminUsers(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx, query := r.Context(), r.URL.Query()
	levels, err := app.store.adminUserLevels(ctx)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	roles, err := app.store.adminGroupOptions(ctx)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data := adminUsersView{
		Query: strings.TrimSpace(query.Get("q")), Role: query.Get("role"), Trust: query.Get("trust"),
		State: query.Get("state"), IPField: query.Get("ip_field"), IP: strings.TrimSpace(query.Get("ip")),
		Roles: roles, Levels: levels, States: adminUserStates, IPFields: adminUserIPFields,
	}
	switch data.Role {
	case "member":
		data.Role = strconv.Itoa(memberGroupID)
	case "admin":
		data.Role = strconv.Itoa(superGroupID)
	}
	if data.IPField == "" {
		data.IPField = "registration"
	}
	if !validFeedFilter(data.Query) || data.Role != "" && !adminUserOption(data.Roles, data.Role) ||
		data.Trust != "" && !adminUserOption(data.Levels, data.Trust) ||
		data.State != "" && !adminUserOption(data.States, data.State) || !adminUserOption(data.IPFields, data.IPField) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	ipValue := ""
	if data.IP != "" {
		ip, err := netip.ParseAddr(data.IP)
		if err != nil || ip.Zone() != "" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		ipValue = ip.Unmap().String()
	}
	level := -1
	if data.Trust != "" {
		level, _ = strconv.Atoi(data.Trust)
	}
	term := strings.TrimPrefix(data.Query, "@")
	if term == "" {
		term = data.Query
	}
	args := []any{term, parseAdminNodeID(term), parseAdminNodeID(data.Role), level, data.State, ipValue, data.IPField}
	if err := app.store.pool.QueryRow(ctx, `SELECT count(*)`+adminUserFilters, args...).Scan(&data.Total); err != nil {
		app.databaseError(w, r, err)
		return
	}
	page := max(1, parseAdminNodeID(query.Get("page")))
	last := max(1, (data.Total+adminUserPageSize-1)/adminUserPageSize)
	if page > last {
		seeOther(w, r, adminUsersURL(query, last))
		return
	}
	rows, err := app.store.pool.Query(ctx, `SELECT `+adminUserColumns+adminUserFilters+` ORDER BY u.id DESC LIMIT $8 OFFSET $9`,
		append(args, adminUserPageSize, (page-1)*adminUserPageSize)...)
	if err == nil {
		data.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminUser])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Back = strings.TrimPrefix(adminUsersURL(query, page), adminUsersPath)
	app.render(w, r, http.StatusOK, view{
		Kind: "admin-users", Title: "用户管理", User: actor, AdminPage: true, AdminUserPath: adminUsersPath, AdminUsers: data,
		FeedPages: pagination.Numbered(page, last, func(number int64) string { return adminUsersURL(query, number) }),
	})
}
