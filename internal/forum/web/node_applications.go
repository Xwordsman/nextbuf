package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nextbuf/internal/forum/topics"
)

const (
	nodeApplyPath       = nodeDirectoryPath + "/applications/new"
	nodeMinePath        = nodeDirectoryPath + "/mine/overview"
	adminNodeReviewPath = adminNodesPath + "/applications"
)

var (
	errNodeApplicationsClosed  = errors.New("这个分类暂未开放申请，请重新选择。")
	errNodeApplicationHandled  = errors.New("这条申请已处理，请刷新查看最新状态。")
	errNodeApplicationPending  = errors.New("这个地址已有待审核的申请。")
	errNodeApplicantRestricted = errors.New("申请人当前无法成为节点负责人，可以填写意见并驳回申请。")
)

type nodeApplication struct {
	ID, ApplicantID, CategoryID, NodeID                 int64
	Username, Category, Slug, Name, Description, Reason string
	Status, ReviewNote, NodeSlug                        string
	CreatedAt                                           time.Time
	ResolvedAt                                          *time.Time
}

func (a nodeApplication) StatusLabel() string {
	switch a.Status {
	case "pending":
		return "待审核"
	case "approved":
		return "已通过"
	case "rejected":
		return "已驳回"
	default:
		return "已撤回"
	}
}

type nodeApplicationView struct {
	Form               nodeApplication
	Items              []nodeApplication
	Categories         []topics.NodeCategory
	Tab, Query, Notice string
	Single             bool
	Errors             map[string]string
}

const nodeApplicationSelect = `SELECT a.id, a.applicant_id, COALESCE(a.category_id, 0), COALESCE(a.node_id, 0), u.username,
	COALESCE(c.name, a.category_name), a.slug, a.name, a.description, a.reason, a.status, a.review_note,
	COALESCE(n.slug, ''), a.created_at, a.resolved_at
	FROM node_applications a JOIN users u ON u.id = a.applicant_id
	LEFT JOIN node_categories c ON c.id = a.category_id
	LEFT JOIN nodes n ON n.id = a.node_id AND n.is_public`

func (app *web) nodeApply(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if actor.Silenced {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	ctx := r.Context()
	page := view{Kind: "node-apply", Title: "申请创建节点", User: actor}
	data := &page.NodeApplications
	categories, err := topics.NodeCategories(ctx, app.store.pool)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	for _, category := range categories {
		if category.AllowsApplications {
			data.Categories = append(data.Categories, category)
			if category.Slug == r.URL.Query().Get("category") {
				data.Form.CategoryID = category.ID
			}
		}
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		data.Errors = make(map[string]string)
		form := &data.Form
		form.Name, form.Description = readNodeProfile(r, data.Errors)
		form.Slug = strings.TrimSpace(r.PostForm.Get("slug"))
		validateNodeSlug(form.Slug, data.Errors)
		form.CategoryID = parseAdminNodeID(r.PostForm.Get("category_id"))
		if form.CategoryID == 0 {
			data.Errors["category"] = "请选择节点分类。"
		}
		form.Reason = normalizePostBody(r.PostForm.Get("reason"))
		if form.Reason == "" || !validPublishText(form.Reason, 1000, true) {
			data.Errors["reason"] = "请输入 1 至 1000 个字符的申请理由。"
		}
		status = http.StatusUnprocessableEntity
		if len(data.Errors) == 0 {
			err := app.store.submitNodeApplication(ctx, actor.ID, *form)
			switch {
			case err == nil:
				seeOther(w, r, nodeMinePath+"?tab=applications&result=submitted")
				return
			case errors.Is(err, errNodeApplicationsClosed):
				data.Errors["category"] = err.Error()
			case errors.Is(err, errNodeSlugTaken), errors.Is(err, errNodeApplicationPending):
				data.Errors["slug"] = err.Error()
			default:
				app.contentError(w, r, err)
				return
			}
		}
	}
	app.renderNodeMemberPage(w, r, status, page)
}

func (s store) submitNodeApplication(ctx context.Context, actorID int64, a nodeApplication) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockNodeUser(ctx, tx, actorID, false); err != nil {
			return err
		}
		var category string
		err := tx.QueryRow(ctx, `SELECT name FROM node_categories WHERE id = $1 AND allows_applications FOR SHARE`, a.CategoryID).Scan(&category)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNodeApplicationsClosed
		}
		if err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_slugs WHERE slug = $1)`, a.Slug).Scan(&used); err != nil {
			return err
		}
		if used {
			return errNodeSlugTaken
		}
		var id int64
		err = tx.QueryRow(ctx, `INSERT INTO node_applications (applicant_id, category_id, category_name, slug, name, description, reason)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`, actorID, a.CategoryID, category, a.Slug, a.Name, a.Description, a.Reason).Scan(&id)
		if err != nil {
			return err
		}
		if err := recordNodeApplicationEvent(ctx, tx, "node_application_submitted", id, 0, actorID); err != nil {
			return err
		}
		return recordNodeApplicationNotice(ctx, tx, "node_moderation", id)
	})
	var dbErr *pgconn.PgError
	if errors.As(err, &dbErr) && dbErr.Code == "23505" && dbErr.ConstraintName == "node_applications_pending_slug_idx" {
		return errNodeApplicationPending
	}
	return err
}

func (app *web) withdrawNodeApplication(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	err := pgx.BeginFunc(r.Context(), app.store.pool, func(tx pgx.Tx) error {
		if err := lockNodeUser(r.Context(), tx, actor.ID, true); err != nil {
			return err
		}
		result, err := tx.Exec(r.Context(), `UPDATE node_applications SET status = 'withdrawn', resolved_at = now()
			WHERE id = $1 AND applicant_id = $2 AND status = 'pending'`, id, actor.ID)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return recordNodeApplicationEvent(r.Context(), tx, "node_application_withdrawn", id, 0, actor.ID)
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, nodeMinePath+"?tab=applications&result=withdrawn")
}

func (s store) reviewNodeApplication(ctx context.Context, id, actorID int64, decision, note string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var a nodeApplication
		err := tx.QueryRow(ctx, `SELECT applicant_id, COALESCE(category_id, 0), status, slug, name, description
			FROM node_applications WHERE id = $1`, id).Scan(&a.ApplicantID, &a.CategoryID, &a.Status, &a.Slug, &a.Name, &a.Description)
		if err != nil {
			return err
		}
		if a.Status != "pending" {
			return errNodeApplicationHandled
		}
		var nodeID int64
		if decision == "approved" {
			if err := lockNodeUser(ctx, tx, a.ApplicantID, false); err != nil {
				if errors.Is(err, errTrustPermission) {
					return errNodeApplicantRestricted
				}
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT id FROM node_categories WHERE id = $1 FOR KEY SHARE`, a.CategoryID).Scan(&a.CategoryID); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return errNodeCategoryMissing
				}
				return err
			}
		}
		if err := tx.QueryRow(ctx, `SELECT status FROM node_applications WHERE id = $1 FOR UPDATE`, id).Scan(&a.Status); err != nil {
			return err
		}
		if a.Status != "pending" {
			return errNodeApplicationHandled
		}
		if decision == "approved" {
			nodeID, err = insertNode(ctx, tx, adminNode{Slug: a.Slug, Name: a.Name, Description: a.Description, SortOrder: 10,
				ShowOnHome: true, CategoryID: a.CategoryID}, actorID, nil)
			if err != nil {
				return err
			}
			if err := assignNodeOwner(ctx, tx, nodeID, a.ApplicantID, actorID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE node_applications SET status = $2, resolved_at = now(), reviewer_id = $3,
			review_note = $4, node_id = NULLIF($5, 0) WHERE id = $1`, id, decision, actorID, note, nodeID)
		if err != nil {
			return err
		}
		if err := recordNodeApplicationEvent(ctx, tx, "node_application_"+decision, id, nodeID, actorID); err != nil {
			return err
		}
		return recordNodeApplicationNotice(ctx, tx, "node_application", id)
	})
	return nodeWriteError(err)
}

func recordNodeApplicationEvent(ctx context.Context, tx pgx.Tx, kind string, applicationID, nodeID, actorID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, node_application_id)
		VALUES ($1, $2, 0, 0, $3, $4)`, kind, nodeID, actorID, applicationID)
	return err
}

func recordNodeApplicationNotice(ctx context.Context, tx pgx.Tx, kind string, applicationID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO node_notices (kind, application_id) VALUES ($1, $2)`, kind, applicationID)
	return err
}

func (app *web) adminNodeApplication(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	id := parseAdminNodeID(r.PathValue("id"))
	rows, err := app.store.pool.Query(ctx, nodeApplicationSelect+` WHERE a.id = $1`, id)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	application, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[nodeApplication])
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	data := nodeApplicationView{Form: application, Errors: make(map[string]string)}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		decision := r.PostForm.Get("decision")
		if decision != "approved" && decision != "rejected" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if application.Status != "pending" {
			app.problem(w, r, http.StatusConflict)
			return
		}
		data.Form.ReviewNote = normalizePostBody(r.PostForm.Get("note"))
		if !validPublishText(data.Form.ReviewNote, 1000, true) || decision == "rejected" && data.Form.ReviewNote == "" {
			status = http.StatusUnprocessableEntity
			data.Errors["note"] = "审核意见最多 1000 字，驳回时必填。"
		} else {
			err := app.store.reviewNodeApplication(ctx, id, actor.ID, decision, data.Form.ReviewNote)
			switch {
			case err == nil:
				seeOther(w, r, adminNodeReviewPath+"/"+strconv.FormatInt(id, 10)+"/review")
				return
			case errors.Is(err, errNodeApplicationHandled):
				app.problem(w, r, http.StatusConflict)
				return
			case errors.Is(err, errNodeSlugTaken), errors.Is(err, errNodeCategoryMissing), errors.Is(err, errNodeApplicantRestricted):
				status = http.StatusConflict
				data.Errors["form"] = err.Error()
			default:
				app.contentError(w, r, err)
				return
			}
		}
	}
	app.render(w, r, status, view{Kind: "admin-node-application", Title: "审核节点申请", User: actor,
		AdminPage: true, AdminForumPath: adminNodesPath, NodeApplications: data})
}
