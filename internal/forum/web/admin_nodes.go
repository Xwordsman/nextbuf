package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nextbuf/internal/forum/topics"
)

const adminNodesPath = adminPath + "/forum/nodes"

var (
	errNodeSlugTaken       = errors.New("这个地址已被其他节点使用，包括旧地址。")
	errNodeHasTopics       = errors.New("该节点仍有主题或待审内容。请先处理这些内容，再删除节点。")
	errNodeCategoryMissing = errors.New("所选分类已不存在，请重新选择。")
)

type adminNode struct {
	ID, TopicCount, CategoryID        int64
	Slug, Name, Description, Category string
	SortOrder                         int32
	ShowOnHome, Public, Official      bool
	HasLogo                           bool
}

type adminNodeForm struct {
	Node       adminNode
	Action     string
	SortOrder  string
	Errors     map[string]string
	Categories []topics.NodeCategory
	Logo       nodeLogoForm
}

const adminNodeSelect = `SELECT n.id, (SELECT count(*) FROM topics WHERE node_id = n.id), n.category_id,
	n.slug, n.name, n.description, c.name, n.sort_order, n.show_on_home, n.is_public, n.is_official, n.logo_png IS NOT NULL
	FROM nodes n JOIN node_categories c ON c.id = n.category_id`

func parseAdminNodeID(value string) int64 {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != value {
		return 0
	}
	return id
}

func (app *web) adminNodes(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	app.renderAdminNodes(w, r, actor, http.StatusOK, "")
}

func (app *web) renderAdminNodes(w http.ResponseWriter, r *http.Request, actor sessionUser, status int, issue string) {
	rows, err := app.store.pool.Query(r.Context(), adminNodeSelect+` ORDER BY n.sort_order, n.id`)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	nodes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[adminNode])
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	categories, err := topics.NodeCategories(r.Context(), app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, status, view{
		Kind: "admin-nodes", Title: "节点管理", User: actor, AdminPage: true, AdminForumPath: adminNodesPath,
		AdminNodes: nodes, AdminNodeCategories: categories, AdminNodeNotice: r.URL.Query().Get("result"), AdminNodeIssue: issue,
	})
}

func (app *web) loadAdminNode(w http.ResponseWriter, r *http.Request) (adminNode, bool) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return adminNode{}, false
	}
	rows, err := app.store.pool.Query(r.Context(), adminNodeSelect+` WHERE n.id = $1`, id)
	if err == nil {
		var node adminNode
		node, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[adminNode])
		if err == nil {
			return node, true
		}
	}
	if errors.Is(err, pgx.ErrNoRows) {
		app.problem(w, r, http.StatusNotFound)
	} else {
		app.databaseError(w, r, err)
	}
	return adminNode{}, false
}

func (app *web) adminNodeForm(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	node := adminNode{SortOrder: 10, ShowOnHome: true, Public: true, CategoryID: topics.DefaultNodeCategoryID}
	title, result := "添加新节点", "created"
	if r.PathValue("id") != "" {
		var ok bool
		node, ok = app.loadAdminNode(w, r)
		if !ok {
			return
		}
		title, result = "编辑节点", "updated"
	}
	categories, err := topics.NodeCategories(r.Context(), app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	form := adminNodeForm{Node: node, Action: r.URL.Path, SortOrder: strconv.Itoa(int(node.SortOrder)), Errors: make(map[string]string), Categories: categories}
	if node.HasLogo {
		form.Logo = nodeLogoForm{HasLogo: true, Preview: nodeLogoPreview(node.ID, node.Public, true)}
	}
	data := view{Kind: "admin-node-form", Title: title, User: actor, AdminPage: true, AdminForumPath: adminNodesPath, AdminNodeForm: form}
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseSettingsImageForm(w, r, 8<<10, 1) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	form.read(r)
	logo := form.Logo.read(r)
	if len(form.Errors) == 0 && form.Logo.Error == "" {
		err := app.store.saveAdminNode(r.Context(), form.Node, actor.ID, logo, form.Logo.Remove)
		switch {
		case err == nil:
			seeOther(w, r, adminNodesPath+"?result="+result)
			return
		case errors.Is(err, errNodeSlugTaken):
			form.Errors["slug"] = err.Error()
		case errors.Is(err, errNodeCategoryMissing):
			form.Errors["category"] = err.Error()
		case errors.Is(err, pgx.ErrNoRows):
			app.problem(w, r, http.StatusNotFound)
			return
		default:
			app.databaseError(w, r, err)
			return
		}
	}
	data.AdminNodeForm = form
	app.render(w, r, http.StatusUnprocessableEntity, data)
}

func (form *adminNodeForm) read(r *http.Request) {
	node := &form.Node
	node.Slug = strings.TrimSpace(r.PostForm.Get("slug"))
	form.SortOrder = strings.TrimSpace(r.PostForm.Get("sort_order"))
	order, err := strconv.ParseInt(form.SortOrder, 10, 32)
	if err != nil || order < 0 {
		form.Errors["sort_order"] = "请输入 0 至 2147483647 的整数。"
	}
	node.SortOrder = int32(order)
	node.ShowOnHome = r.PostForm.Get("show_on_home") == "on"
	node.Official = r.PostForm.Get("is_official") == "on"
	node.CategoryID = parseAdminNodeID(r.PostForm.Get("category_id"))
	if node.CategoryID == 0 {
		form.Errors["category"] = "请选择节点分类。"
	}
	if node.ID != 0 {
		switch r.PostForm.Get("state") {
		case "open":
			node.Public = true
		case "closed":
			node.Public = false
		default:
			form.Errors["state"] = "请选择开放或关闭。"
		}
	}
	node.Name, node.Description = readNodeProfile(r, form.Errors)
	validateNodeSlug(node.Slug, form.Errors)
}

func readNodeProfile(r *http.Request, issues map[string]string) (name, description string) {
	name = strings.TrimSpace(r.PostForm.Get("name"))
	description = normalizePostBody(r.PostForm.Get("description"))
	if name == "" || !validPublishText(name, 80, false) {
		issues["name"] = "请输入 1 至 80 个字符的节点名称。"
	}
	if !validPublishText(description, 1000, true) {
		issues["description"] = "简介最多 1000 个字符，且不能包含无效字符。"
	}
	return name, description
}

func validateNodeSlug(slug string, issues map[string]string) {
	if len(slug) > 80 || !slugPattern.MatchString(slug) {
		issues["slug"] = "请输入 1 至 80 位小写字母、数字或短横线。短横线须位于字母或数字之间。"
	}
}

func insertNode(ctx context.Context, tx pgx.Tx, node adminNode, actorID int64, logo []byte) (int64, error) {
	err := tx.QueryRow(ctx, `INSERT INTO nodes (slug, name, description, sort_order, show_on_home, category_id, is_official, logo_png)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`, node.Slug, node.Name, node.Description,
		node.SortOrder, node.ShowOnHome, node.CategoryID, node.Official, logo).Scan(&node.ID)
	if err != nil {
		return 0, err
	}
	return node.ID, recordForumEvent(ctx, tx, "node_created", node.ID, 0, 0, actorID)
}

func (s store) saveAdminNode(ctx context.Context, node adminNode, actorID int64, logo []byte, removeLogo bool) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if node.ID == 0 {
			_, err := insertNode(ctx, tx, node, actorID, logo)
			return err
		}
		err := tx.QueryRow(ctx, `UPDATE nodes SET slug = $1, name = $2, description = $3, sort_order = $4,
			show_on_home = $5, is_public = $6, category_id = $7, is_official = $8,
			logo_png = CASE WHEN $10 THEN NULL ELSE COALESCE($11, logo_png) END WHERE id = $9 RETURNING id`,
			node.Slug, node.Name, node.Description, node.SortOrder, node.ShowOnHome, node.Public, node.CategoryID, node.Official, node.ID,
			removeLogo, logo).Scan(&node.ID)
		if err != nil {
			return err
		}
		return recordForumEvent(ctx, tx, "node_updated", node.ID, 0, 0, actorID)
	})
	return nodeWriteError(err)
}

func nodeWriteError(err error) error {
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && dbErr.Code == "23505" && (dbErr.ConstraintName == "nodes_slug_key" || dbErr.ConstraintName == "node_slugs_pkey") {
		return errNodeSlugTaken
	}
	if errors.As(err, &dbErr) && dbErr.Code == "23503" && dbErr.ConstraintName == "nodes_category_id_fkey" {
		return errNodeCategoryMissing
	}
	return err
}

func (app *web) adminNodeDelete(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	node, ok := app.loadAdminNode(w, r)
	if !ok {
		return
	}
	data := view{Kind: "admin-node-delete", Title: "删除节点", User: actor, AdminPage: true, AdminForumPath: adminNodesPath,
		AdminNodeForm: adminNodeForm{Node: node, Action: r.URL.Path}}
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, data)
		return
	}
	switch err := app.store.deleteAdminNode(r.Context(), node.ID, actor.ID); {
	case err == nil:
		seeOther(w, r, adminNodesPath+"?result=deleted")
	case errors.Is(err, errNodeHasTopics):
		data.AdminNodeForm.Errors = map[string]string{"form": err.Error()}
		app.render(w, r, http.StatusConflict, data)
	case errors.Is(err, pgx.ErrNoRows):
		app.problem(w, r, http.StatusNotFound)
	default:
		app.databaseError(w, r, err)
	}
}

func (s store) deleteAdminNode(ctx context.Context, id, actorID int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM nodes WHERE id = $1 FOR UPDATE`, id).Scan(&id); err != nil {
			return err
		}
		var inUse bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM topics WHERE node_id = $1)
			OR EXISTS (SELECT 1 FROM content_reviews c JOIN node_slugs a ON a.slug = c.payload->>'Node'
			           WHERE a.node_id = $1 AND c.resolved_at IS NULL AND (c.kind = 'topic' OR c.kind = 'edit'))`, id).Scan(&inUse)
		if err != nil {
			return err
		}
		if inUse {
			return errNodeHasTopics
		}
		if _, err := tx.Exec(ctx, `DELETE FROM nodes WHERE id = $1`, id); err != nil {
			return err
		}
		return recordForumEvent(ctx, tx, "node_deleted", id, 0, 0, actorID)
	})
}
