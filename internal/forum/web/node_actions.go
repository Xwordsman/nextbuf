package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/trust"
)

func (app *web) changeTopicNodePin(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action := r.PostForm.Get("action")
	if action != "pin" && action != "unpin" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	id, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	ctx := r.Context()
	pinned := action == "pin"
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		topic, err := lockTopic(ctx, tx, id)
		if err != nil {
			return err
		}
		if topic.hidden {
			return pgx.ErrNoRows
		}
		policy, err := lockTrustPolicy(ctx, tx, actor.ID)
		if err != nil {
			return err
		}
		var owner bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM node_memberships WHERE node_id = $1 AND user_id = $2 AND is_owner)`, topic.nodeID, actor.ID).Scan(&owner); err != nil {
			return err
		}
		if policy.suspended || policy.silenced || !(owner || policy.isAdmin) {
			return errTrustPermission
		}
		result, err := tx.Exec(ctx, `UPDATE topics SET is_node_pinned = $2 WHERE id = $1 AND is_node_pinned <> $2`, id, pinned)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return recordForumEvent(ctx, tx, visibilityEvent(pinned, "topic_node_pinned", "topic_node_unpinned"), topic.nodeID, id, 0, actor.ID)
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	redirectAfterThreadManagement(w, r, currentSite(r).Links.TopicPath(id), actor.ID, "node-"+action)
}

func (app *web) changeNodeBookmark(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	action := r.PostForm.Get("action")
	if action != "save" && action != "remove" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	id := parseAdminNodeID(r.PathValue("id"))
	ctx := r.Context()
	var slug string
	err := pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if err := lockNodeUser(ctx, tx, actor.ID, true); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT slug FROM nodes WHERE id = $1 AND is_public FOR SHARE`, id).Scan(&slug); err != nil {
			return err
		}
		query, event := `INSERT INTO node_bookmarks (user_id, node_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, "node_bookmarked"
		if action == "remove" {
			query, event = `DELETE FROM node_bookmarks WHERE user_id = $1 AND node_id = $2`, "node_unbookmarked"
		}
		result, err := tx.Exec(ctx, query, actor.ID, id)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		return recordForumEvent(ctx, tx, event, id, 0, 0, actor.ID)
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, currentSite(r).Links.NodePath(slug))
}

type nodeBookmark struct {
	ID          int64
	Slug, Name  string
	Description string
}

func (s store) nodeBookmarks(ctx context.Context, actorID, cursor int64, before bool) ([]nodeBookmark, error) {
	query := `SELECT n.id, n.slug, n.name, n.description FROM node_bookmarks b
		JOIN nodes n ON n.id = b.node_id WHERE b.user_id = $1 AND n.is_public`
	if before {
		query += ` AND b.node_id > $2 ORDER BY b.node_id ASC LIMIT $3`
	} else {
		query += ` AND ($2 = 0 OR b.node_id < $2) ORDER BY b.node_id DESC LIMIT $3`
	}
	rows, err := s.pool.Query(ctx, query, actorID, cursor, bookmarkPageSize+1)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[nodeBookmark])
}

func (app *web) reportNode(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !actor.CanReport {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	id := parseAdminNodeID(r.PathValue("id"))
	form := reportForm{Node: true, Category: "other"}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if reason, valid := form.readSubmission(r); valid {
			err := app.store.createNodeReport(r.Context(), id, actor.ID, form.Category, reason)
			var rate *trustRateError
			switch {
			case errors.As(err, &rate):
				form.Error = rate.Error()
				status = http.StatusTooManyRequests
			case err != nil:
				app.contentError(w, r, err)
				return
			default:
				writeReportSuccess(w, r)
				return
			}
		} else {
			status = http.StatusUnprocessableEntity
		}
		if writeReportJSONError(w, r, status, form.Error) {
			return
		}
	}
	var slug string
	err := app.store.pool.QueryRow(r.Context(), `SELECT slug, name,
		EXISTS (SELECT 1 FROM node_reports WHERE node_id = n.id AND reporter_id = $2)
		FROM nodes n WHERE n.id = $1 AND n.is_public`, id, actor.ID).Scan(&slug, &form.Title, &form.Submitted)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	form.Back = currentSite(r).Links.NodePath(slug)
	app.render(w, r, status, view{Kind: "report-post", Title: "举报节点", User: actor, Report: form})
}

func (s store) createNodeReport(ctx context.Context, id, actorID int64, category, reason string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id FROM nodes WHERE id = $1 AND is_public FOR SHARE`, id).Scan(&id); err != nil {
			return err
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		rules := trust.ForLevel(policy.level, policy.override)
		if policy.suspended || policy.silenced || !policy.isAdmin && !rules.Report {
			return errTrustPermission
		}
		result, err := tx.Exec(ctx, `INSERT INTO node_reports (node_id, reporter_id, kind, reason) VALUES ($1, $2, $3, $4)
			ON CONFLICT (node_id, reporter_id) DO NOTHING`, id, actorID, category, reason)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		if !policy.isAdmin {
			if err := checkActionLimit(ctx, tx, actorID, rules.DailyReports, "report"); err != nil {
				return err
			}
		}
		return recordForumEvent(ctx, tx, "node_reported", id, 0, 0, actorID)
	})
}
