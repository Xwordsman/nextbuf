package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	adminGroupsPath = adminUsersPath + "/groups"
	memberGroupID   = 1
	superGroupID    = 99
)

type adminGroup struct {
	ID, Revision, Members     int64
	Name, Patrol, Description string
	Backend                   bool
	NodeIDs                   []int64
}

func (g adminGroup) Locked() bool { return g.ID == memberGroupID || g.ID == superGroupID }

func (g adminGroup) EditPath() string {
	return adminGroupsPath + "/" + strconv.FormatInt(g.ID, 10) + "/edit"
}

func (g adminGroup) MembersPath() string {
	return adminUsersURL(url.Values{"role": {strconv.FormatInt(g.ID, 10)}}, 1)
}

type adminGroupNode struct {
	ID         int64
	Name, Slug string
	Public     bool
	Selected   bool
}

type adminGroupForm struct {
	Group  adminGroup
	Nodes  []adminGroupNode
	Action string
	Errors map[string]string
}

var (
	errAdminGroupChanged = errors.New("group has already been edited")
	errAdminGroupName    = errors.New("group name already exists")
	errAdminGroupNode    = errors.New("selected group node is unavailable")
)

func (app *web) registerAdminGroupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+adminGroupsPath, app.adminOnly(app.adminGroups))
	for _, method := range []string{"GET ", "POST "} {
		mux.HandleFunc(method+adminGroupsPath+"/new", app.adminOnly(app.adminGroupForm))
		mux.HandleFunc(method+adminGroupsPath+"/{id}/edit", app.adminOnly(app.adminGroupForm))
	}
}

func (s store) adminGroupOptions(ctx context.Context) ([]adminTopicOption, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, name FROM admin_groups ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[adminTopicOption])
}

func (app *web) adminGroups(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	rows, err := app.store.pool.Query(r.Context(), `SELECT g.id, g.revision,
		(SELECT count(*) FROM users u WHERE u.admin_group_id = g.id AND NOT u.is_bot),
		g.name, g.patrol, g.description, g.backend,
		ARRAY(SELECT node_id FROM admin_group_nodes WHERE group_id = g.id ORDER BY node_id)
		FROM admin_groups g ORDER BY g.id`)
	var groups []adminGroup
	if err == nil {
		groups, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminGroup])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, view{Kind: "admin-groups", Title: "管理组", User: actor,
		AdminPage: true, AdminUserPath: adminGroupsPath, AdminGroups: groups, AdminGroupSaved: r.URL.Query().Get("saved") == "1"})
}

func (app *web) adminGroupForm(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	form := adminGroupForm{Group: adminGroup{Patrol: "none"}, Action: adminGroupsPath + "/new", Errors: make(map[string]string)}
	title := "添加管理组"
	if rawID := r.PathValue("id"); rawID != "" {
		form.Group.ID = parseAdminNodeID(rawID)
		if form.Group.ID == 0 {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		g := &form.Group
		err := app.store.pool.QueryRow(ctx, `SELECT name, backend, patrol, description, revision,
			ARRAY(SELECT node_id FROM admin_group_nodes WHERE group_id = g.id ORDER BY node_id)
			FROM admin_groups g WHERE id = $1`, g.ID).Scan(&g.Name, &g.Backend, &g.Patrol, &g.Description, &g.Revision, &g.NodeIDs)
		if err != nil {
			app.contentError(w, r, err)
			return
		}
		title, form.Action = "编辑管理组", g.EditPath()
	}
	if !form.Group.Locked() {
		rows, err := app.store.pool.Query(ctx, `SELECT id, name, slug, is_public, false FROM nodes ORDER BY sort_order, id`)
		if err == nil {
			form.Nodes, err = pgx.CollectRows(rows, pgx.RowToStructByPos[adminGroupNode])
		}
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
	}
	render := func(status int) {
		for i := range form.Nodes {
			form.Nodes[i].Selected = slices.Contains(form.Group.NodeIDs, form.Nodes[i].ID)
		}
		app.render(w, r, status, view{Kind: "admin-group-form", Title: title, User: actor,
			AdminPage: true, AdminUserPath: adminGroupsPath, AdminGroupForm: form})
	}
	if r.Method != http.MethodPost {
		render(http.StatusOK)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision < 0 {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if revision != form.Group.Revision {
		form.Errors["form"] = "管理组已更新，请核对当前设置后再编辑。"
		render(http.StatusConflict)
		return
	}
	form.read(r.PostForm)
	if len(form.Errors) != 0 {
		render(http.StatusUnprocessableEntity)
		return
	}
	err = app.store.saveAdminGroup(ctx, actor.ID, form.Group)
	switch {
	case errors.Is(err, errAdminGroupChanged):
		app.problem(w, r, http.StatusConflict)
	case errors.Is(err, errAdminGroupName):
		form.Errors["name"] = "该管理组名称已存在。"
		render(http.StatusUnprocessableEntity)
	case errors.Is(err, errAdminGroupNode):
		form.Errors["nodes"] = "所选节点已变更，请重新选择。"
		render(http.StatusUnprocessableEntity)
	case err != nil:
		app.contentError(w, r, err)
	default:
		seeOther(w, r, adminGroupsPath+"?saved=1")
	}
}

func (f *adminGroupForm) read(input url.Values) {
	g := &f.Group
	g.Name = strings.TrimSpace(input.Get("name"))
	g.Description = normalizePostBody(input.Get("description"))
	if g.Name == "" || !validAdminProfileText(g.Name, 40) {
		f.Errors["name"] = "请输入 1 至 40 个字符的管理组名称。"
	}
	if !validPublishText(g.Description, 500, true) {
		f.Errors["description"] = "请输入不超过 500 个字符的职责说明。"
	}
	if g.Locked() {
		return
	}
	g.Backend = input.Get("backend") == "yes"
	if !g.Backend && input.Get("backend") != "no" {
		f.Errors["backend"] = "请选择后台访问权限。"
	}
	g.Patrol, g.NodeIDs = input.Get("patrol"), []int64{}
	switch g.Patrol {
	case "none", "all":
	case "nodes":
		for _, value := range input["node_id"] {
			id := parseAdminNodeID(value)
			if !slices.ContainsFunc(f.Nodes, func(node adminGroupNode) bool { return node.ID == id }) {
				f.Errors["nodes"] = "请选择有效的节点。"
				continue
			}
			g.NodeIDs = append(g.NodeIDs, id)
		}
		slices.Sort(g.NodeIDs)
		g.NodeIDs = slices.Compact(g.NodeIDs)
	default:
		f.Errors["patrol"] = "请选择前台巡查范围。"
	}
}

// Serialize changes to management groups and memberships before checking the operator.
func lockGroupAdministration(ctx context.Context, tx pgx.Tx, actorID int64) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(74261093)`); err != nil {
		return err
	}
	var allowed bool
	err := tx.QueryRow(ctx, `SELECT is_admin AND (suspended_until > now()) IS NOT TRUE
		FROM users WHERE id = $1`, actorID).Scan(&allowed)
	if err == nil && !allowed {
		return errTrustPermission
	}
	return err
}

func (s store) saveAdminGroup(ctx context.Context, actorID int64, g adminGroup) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockGroupAdministration(ctx, tx, actorID); err != nil {
			return err
		}
		if g.ID == 0 {
			if err := tx.QueryRow(ctx, `INSERT INTO admin_groups (name, backend, patrol, description)
				VALUES ($1, $2, $3, $4) RETURNING id`, g.Name, g.Backend, g.Patrol, g.Description).Scan(&g.ID); err != nil {
				return err
			}
		} else {
			var before adminGroup
			if err := tx.QueryRow(ctx, `SELECT name, backend, patrol, description, revision,
				ARRAY(SELECT node_id FROM admin_group_nodes WHERE group_id = g.id ORDER BY node_id)
				FROM admin_groups g WHERE id = $1 FOR NO KEY UPDATE`, g.ID).
				Scan(&before.Name, &before.Backend, &before.Patrol, &before.Description, &before.Revision, &before.NodeIDs); err != nil {
				return err
			}
			if before.Revision != g.Revision {
				return errAdminGroupChanged
			}
			if g.Locked() && (before.Backend != g.Backend || before.Patrol != g.Patrol || len(g.NodeIDs) != 0) {
				return errTrustPermission
			}
			if before.Name == g.Name && before.Backend == g.Backend && before.Patrol == g.Patrol &&
				before.Description == g.Description && slices.Equal(before.NodeIDs, g.NodeIDs) {
				return nil
			}
			g.Revision++
			if _, err := tx.Exec(ctx, `UPDATE admin_groups SET name = $2, backend = $3, patrol = $4, description = $5,
				revision = $6 WHERE id = $1`, g.ID, g.Name, g.Backend, g.Patrol, g.Description, g.Revision); err != nil {
				return err
			}
			if before.Backend != g.Backend {
				if _, err := tx.Exec(ctx, `DELETE FROM auth_sessions s USING users u
					WHERE s.user_id = u.id AND u.admin_group_id = $1`, g.ID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `DELETE FROM admin_group_nodes WHERE group_id = $1 AND NOT (node_id = ANY($2))`, g.ID, g.NodeIDs); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO admin_group_nodes (group_id, node_id)
			SELECT $1, unnest($2::bigint[]) ON CONFLICT DO NOTHING`, g.ID, g.NodeIDs); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO admin_group_edits (group_id, revision, actor_id, name, backend, patrol, node_ids, description)
			VALUES ($1, $2, $3, $4, $5, $6, COALESCE($7, ARRAY[]::bigint[]), $8)`,
			g.ID, g.Revision, actorID, g.Name, g.Backend, g.Patrol, g.NodeIDs, g.Description)
		return err
	})
	var databaseErr *pgconn.PgError
	if errors.As(err, &databaseErr) {
		switch databaseErr.ConstraintName {
		case "admin_groups_name_idx":
			return errAdminGroupName
		case "admin_group_nodes_node_id_fkey":
			return errAdminGroupNode
		}
	}
	return err
}
