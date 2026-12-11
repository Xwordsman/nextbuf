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

const adminNodeCategoriesPath = adminNodesPath + "/categories"

var errNodeCategoryPending = errors.New("这个分类仍有待审核的节点申请。请先处理这些申请。")

type adminNodeCategoryForm struct {
	Category          topics.NodeCategory
	Action, SortOrder string
	Errors            map[string]string
}

func (app *web) adminNodeCategories(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	categories, err := topics.NodeCategories(r.Context(), app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	app.render(w, r, http.StatusOK, view{Kind: "admin-node-categories", Title: "节点分类", User: actor, AdminPage: true,
		AdminForumPath: adminNodesPath, AdminNodeCategories: categories, AdminNodeNotice: r.URL.Query().Get("result")})
}

func (app *web) adminNodeCategory(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	category := topics.NodeCategory{SortOrder: 10}
	page := view{Kind: "admin-node-category-form", Title: "添加分类", User: actor, AdminPage: true, AdminForumPath: adminNodesPath}
	if value := r.PathValue("id"); value != "" {
		id := parseAdminNodeID(value)
		err := app.store.pool.QueryRow(ctx, `SELECT id, slug, name, description, sort_order, allows_applications
			FROM node_categories WHERE id = $1`, id).Scan(&category.ID, &category.Slug, &category.Name, &category.Description, &category.SortOrder, &category.AllowsApplications)
		if errors.Is(err, pgx.ErrNoRows) {
			app.problem(w, r, http.StatusNotFound)
			return
		}
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		page.Title = "编辑分类"
	}
	deleting := strings.HasSuffix(r.URL.Path, "/delete")
	if deleting {
		if category.ID == topics.DefaultNodeCategoryID {
			app.problem(w, r, http.StatusForbidden)
			return
		}
		page.Kind, page.Title = "admin-node-category-delete", "删除分类"
	}
	form := adminNodeCategoryForm{Category: category, Action: r.URL.Path, SortOrder: strconv.Itoa(int(category.SortOrder)), Errors: make(map[string]string)}
	page.AdminNodeCategoryForm = form
	if r.Method != http.MethodPost {
		app.render(w, r, http.StatusOK, page)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if !deleting {
		form.read(r)
	}
	status := http.StatusUnprocessableEntity
	if len(form.Errors) == 0 {
		result, err := app.store.saveNodeCategory(ctx, form.Category, actor.ID, deleting)
		var dbErr *pgconn.PgError
		switch {
		case err == nil:
			seeOther(w, r, adminNodeCategoriesPath+"?result="+result)
			return
		case errors.Is(err, pgx.ErrNoRows):
			app.problem(w, r, http.StatusNotFound)
			return
		case errors.As(err, &dbErr) && dbErr.Code == "23505" && dbErr.ConstraintName == "node_categories_slug_key":
			form.Errors["slug"] = "这个地址已由其他分类使用。"
		case deleting && errors.As(err, &dbErr) && dbErr.Code == "23503" && dbErr.ConstraintName == "nodes_category_id_fkey":
			status = http.StatusConflict
			form.Errors["form"] = "这个分类下还有节点。请先在节点管理中将它们移到其他分类。"
		case errors.Is(err, errNodeCategoryPending):
			status = http.StatusConflict
			form.Errors["form"] = err.Error()
		default:
			app.databaseError(w, r, err)
			return
		}
	}
	page.AdminNodeCategoryForm = form
	app.render(w, r, status, page)
}

func (form *adminNodeCategoryForm) read(r *http.Request) {
	category := &form.Category
	category.Name = strings.TrimSpace(r.PostForm.Get("name"))
	category.Description = normalizePostBody(r.PostForm.Get("description"))
	category.AllowsApplications = r.PostForm.Get("allows_applications") == "on"
	form.SortOrder = strings.TrimSpace(r.PostForm.Get("sort_order"))
	order, err := strconv.ParseInt(form.SortOrder, 10, 32)
	if err != nil || order < 0 {
		form.Errors["sort_order"] = "请输入 0 至 2147483647 的整数。"
	}
	category.SortOrder = int32(order)
	if category.Name == "" || !validPublishText(category.Name, 80, false) {
		form.Errors["name"] = "请输入 1 至 80 个字符的分类名称。"
	}
	if !validPublishText(category.Description, 1000, true) {
		form.Errors["description"] = "简介最多 1000 个字符，且不能包含无效字符。"
	}
	if category.ID == 0 {
		category.Slug = strings.TrimSpace(r.PostForm.Get("slug"))
		if len(category.Slug) > 80 || !slugPattern.MatchString(category.Slug) {
			form.Errors["slug"] = "请输入 1 至 80 位小写字母、数字或短横线。短横线须位于字母或数字之间。"
		}
	}
}

func (s store) saveNodeCategory(ctx context.Context, category topics.NodeCategory, actorID int64, deleting bool) (string, error) {
	result := "updated"
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		switch {
		case deleting:
			result = "deleted"
			if err := tx.QueryRow(ctx, `SELECT id FROM node_categories WHERE id = $1 AND id <> $2 FOR UPDATE`, category.ID, topics.DefaultNodeCategoryID).Scan(&category.ID); err != nil {
				return err
			}
			var pending bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_applications WHERE category_id = $1 AND status = 'pending')`, category.ID).Scan(&pending); err != nil {
				return err
			}
			if pending {
				return errNodeCategoryPending
			}
			_, err = tx.Exec(ctx, `DELETE FROM node_categories WHERE id = $1`, category.ID)
		case category.ID == 0:
			result = "created"
			err = tx.QueryRow(ctx, `INSERT INTO node_categories (slug, name, description, sort_order, allows_applications)
				VALUES ($1, $2, $3, $4, $5) RETURNING id`, category.Slug, category.Name, category.Description,
				category.SortOrder, category.AllowsApplications).Scan(&category.ID)
		default:
			err = tx.QueryRow(ctx, `UPDATE node_categories SET name = $1, description = $2, sort_order = $3,
				allows_applications = $4 WHERE id = $5 RETURNING id`, category.Name, category.Description,
				category.SortOrder, category.AllowsApplications, category.ID).Scan(&category.ID)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, node_category_id)
			VALUES ($1, 0, 0, 0, $2, $3)`, "node_category_"+result, actorID, category.ID)
		return err
	})
	return result, err
}

func (app *web) adminNodeReclassify(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	values := r.PostForm["node_id"]
	categoryID := parseAdminNodeID(r.PostForm.Get("category_id"))
	if len(values) == 0 || categoryID == 0 {
		app.renderAdminNodes(w, r, actor, http.StatusUnprocessableEntity, "请选中要移动的节点，并选择目标分类。")
		return
	}
	ids := make([]int64, 0, len(values))
	seen := make(map[int64]bool, len(values))
	for _, value := range values {
		id := parseAdminNodeID(value)
		if id == 0 || seen[id] {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM node_categories WHERE id = $1 FOR KEY SHARE`, categoryID).Scan(&categoryID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errNodeCategoryMissing
			}
			return err
		}
		var count int
		err := tx.QueryRow(ctx, `WITH selected AS MATERIALIZED (
			SELECT id FROM nodes WHERE id = ANY($1) ORDER BY id FOR UPDATE
		), moved AS (
			UPDATE nodes SET category_id = $2 FROM selected WHERE nodes.id = selected.id AND nodes.category_id <> $2
			RETURNING nodes.id
		), logged AS (
			INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, node_category_id)
			SELECT 'node_updated', id, 0, 0, $3, $2 FROM moved
		)
		SELECT count(*) FROM selected`, ids, categoryID, actor.ID).Scan(&count)
		if err == nil && count != len(ids) {
			return pgx.ErrNoRows
		}
		return err
	})
	switch {
	case err == nil:
		seeOther(w, r, adminNodesPath+"?result=reclassified")
	case errors.Is(err, errNodeCategoryMissing):
		app.renderAdminNodes(w, r, actor, http.StatusConflict, err.Error())
	case errors.Is(err, pgx.ErrNoRows):
		app.renderAdminNodes(w, r, actor, http.StatusConflict, "选中的节点已变更，请重新选择。")
	default:
		app.databaseError(w, r, err)
	}
}
