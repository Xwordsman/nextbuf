package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/forum/trust"
	"nextbuf/internal/plugins/blackhouse"
)

const reportReasonLimit = 500

type reportCategory struct{ Value, Label string }

var reportCategories = [...]reportCategory{
	{"spam", "垃圾内容"},
	{"inappropriate", "不当内容"},
	{"off_topic", "偏离主题"},
	{"other", "其他"},
}

var errReportInTrash = errors.New("reported content is in trash")

func reportCategoryLabel(value string) string {
	for _, category := range reportCategories {
		if category.Value == value {
			return category.Label
		}
	}
	return ""
}

func validReportResolution(value string) bool {
	return value == "confirmed" || value == "dismissed" || value == "hidden"
}

type reportForm struct {
	Node      bool
	Position  int
	Title     string
	Preview   string
	Submitted bool
	Reason    string
	Category  string
	Error     string
	Back      string
	Review    bool
	Pending   []pendingReport
}

func (f reportForm) Categories() []reportCategory {
	if f.Node {
		return []reportCategory{reportCategories[0], reportCategories[1], reportCategories[3]}
	}
	return reportCategories[:]
}

func (f *reportForm) readSubmission(r *http.Request) (string, bool) {
	f.Reason = normalizePostBody(r.PostForm.Get("reason"))
	f.Category = r.PostForm.Get("category")
	if f.Category == "" && r.Header.Get("Accept") != "application/json" {
		f.Category = "other"
	}
	for _, category := range f.Categories() {
		if category.Value != f.Category {
			continue
		}
		if !validPublishText(f.Reason, reportReasonLimit, true) || f.Reason == "" && f.Category == "other" {
			f.Error = "请输入 1 至 500 个字符的举报说明。"
			return "", false
		}
		if f.Reason == "" {
			return category.Label, true
		}
		return f.Reason, true
	}
	f.Error = "请选择举报类型。"
	return "", false
}

func writeReportSuccess(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, r.URL.EscapedPath())
}

func writeReportJSONError(w http.ResponseWriter, r *http.Request, status int, message string) bool {
	if r.Header.Get("Accept") != "application/json" {
		return false
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
	return true
}

type pendingReport struct {
	ID                         int64
	Reporter, Category, Reason string
}

func (app *web) reportPost(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	review := r.URL.Query().Get("review") == "1"
	if !review && !actor.CanReport {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	position, err := strconv.ParseInt(r.PathValue("position"), 10, 32)
	if err != nil || position < 1 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	topicID, ok := app.routeTopic(w, r, actor)
	if !ok {
		return
	}
	form := reportForm{Position: int(position), Back: currentSite(r).Links.ReplyLocation(topicID, int(position)), Review: review}
	if review {
		app.reviewPostReports(w, r, actor, topicID, form)
		return
	}
	form.Category = "other"
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if reason, valid := form.readSubmission(r); valid {
			err := app.store.createReport(r.Context(), topicID, form.Position, actor.ID, form.Category, reason)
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
	err = app.store.pool.QueryRow(r.Context(), `
		SELECT t.title, CASE WHEN NOT `+blackhouse.RestrictedContent+` THEN left(`+topics.PublicPostBody+`, 241) ELSE '' END,
		       EXISTS (SELECT 1 FROM post_reports r WHERE r.post_id = p.id AND r.reporter_id = $3)
		FROM topics t JOIN nodes n ON n.id = t.node_id JOIN posts p ON p.topic_id = t.id JOIN users u ON u.id = p.author_id
		WHERE `+topics.PublicFilter+` AND NOT p.is_hidden AND t.id = $1 AND p.position = $2 AND p.author_id <> $3
	`, topicID, form.Position, actor.ID).Scan(&form.Title, &form.Preview, &form.Submitted)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	app.render(w, r, status, view{Kind: "report-post", Title: "举报内容", User: actor, Report: form})
}

func (app *web) reviewPostReports(w http.ResponseWriter, r *http.Request, actor sessionUser, topicID int64, form reportForm) {
	ctx := r.Context()
	var allowed bool
	err := app.store.pool.QueryRow(ctx, `SELECT `+topics.PatrolFilter+` FROM topics t JOIN nodes n ON n.id = t.node_id
		WHERE t.id = $1 AND n.is_public AND t.deleted_at IS NULL`, topicID, actor.patrolAll(), actor.scopedPatrol()).Scan(&allowed)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	if !allowed {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		id, err := strconv.ParseInt(r.PostForm.Get("report_id"), 10, 64)
		resolution := r.PostForm.Get("resolution")
		if err != nil || id < 1 || !validReportResolution(resolution) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if _, err := app.store.resolveReport(ctx, topicID, form.Position, id, actor.ID, resolution, false); errors.Is(err, errReportInTrash) {
			app.problem(w, r, http.StatusConflict)
			return
		} else if err != nil {
			app.contentError(w, r, err)
			return
		}
		seeOther(w, r, r.URL.EscapedPath()+"?review=1")
		return
	}
	if err := app.store.pool.QueryRow(ctx, `SELECT t.title, left(p.body, 241)
		FROM posts p JOIN topics t ON t.id = p.topic_id JOIN nodes n ON n.id = t.node_id
		WHERE t.id = $1 AND p.position = $4 AND n.is_public AND t.deleted_at IS NULL AND `+topics.PatrolFilter+`
		AND p.destroyed_at IS NULL AND p.deleted_at IS NULL`, topicID, actor.patrolAll(), actor.scopedPatrol(), form.Position).Scan(&form.Title, &form.Preview); err != nil {
		app.contentError(w, r, err)
		return
	}
	rows, err := app.store.pool.Query(ctx, `SELECT pr.id, u.username, pr.kind, pr.reason FROM post_reports pr
		JOIN posts p ON p.id = pr.post_id JOIN users u ON u.id = pr.reporter_id
		WHERE p.topic_id = $1 AND p.position = $2 AND pr.resolved_at IS NULL ORDER BY pr.id`, topicID, form.Position)
	if err == nil {
		form.Pending, err = pgx.CollectRows(rows, pgx.RowToStructByPos[pendingReport])
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	for i := range form.Pending {
		form.Pending[i].Category = reportCategoryLabel(form.Pending[i].Category)
	}
	app.render(w, r, http.StatusOK, view{Kind: "report-post", Title: "审核举报", User: actor, Report: form})
}

func (s store) createReport(ctx context.Context, topicID int64, position int, reporterID int64, category, reason string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		topic, err := lockTopic(ctx, tx, topicID)
		if err != nil {
			return err
		}
		if topic.hidden {
			return pgx.ErrNoRows
		}
		policy, err := lockTrustPolicy(ctx, tx, reporterID)
		if err != nil {
			return err
		}
		rules := trust.ForLevel(policy.level, policy.override)
		if policy.suspended || policy.silenced || !policy.isAdmin && !rules.Report {
			return errTrustPermission
		}
		var postID int64
		if err := tx.QueryRow(ctx, `
			SELECT id FROM posts WHERE topic_id = $1 AND position = $2 AND NOT is_hidden AND author_id <> $3
		`, topic.id, position, reporterID).Scan(&postID); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `
			INSERT INTO post_reports (post_id, reporter_id, kind, reason) VALUES ($1, $2, $3, $4)
			ON CONFLICT (post_id, reporter_id) DO NOTHING
		`, postID, reporterID, category, reason)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		if !policy.isAdmin {
			if err := checkActionLimit(ctx, tx, reporterID, rules.DailyReports, "report"); err != nil {
				return err
			}
		}
		return recordForumEvent(ctx, tx, "post_reported", topic.nodeID, topic.id, postID, reporterID)
	})
}

func (s store) resolveReport(ctx context.Context, topicID int64, position int, id, actorID int64, resolution string, adminQueue bool) (bool, error) {
	var applied bool
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		topic, err := lockTopicForWrite(ctx, tx, topicID, adminQueue)
		if err != nil {
			return err
		}
		if resolution == "hidden" {
			if err := points.LockReversalUsers(ctx, tx, topic.id, position, actorID); err != nil {
				return err
			}
		}
		policy, err := lockTrustPolicy(ctx, tx, actorID)
		if err != nil {
			return err
		}
		allowed := policy.canManageForum()
		if !adminQueue {
			allowed, err = policy.canPatrol(ctx, tx, topic.nodeID)
			if err != nil {
				return err
			}
		}
		if !allowed {
			return errTrustPermission
		}
		var post moderationPost
		var inTrash, resolved bool
		if err := tx.QueryRow(ctx, `
			SELECT p.id, p.position, p.is_hidden, p.deleted_at IS NOT NULL, r.resolved_at IS NOT NULL
			FROM post_reports r JOIN posts p ON p.id = r.post_id
			WHERE r.id = $1 AND p.topic_id = $2 AND p.position = $3
		`, id, topic.id, position).Scan(&post.id, &post.position, &post.hidden, &inTrash, &resolved); err != nil {
			return err
		}
		if resolved {
			return nil
		}
		if !adminQueue && inTrash {
			return pgx.ErrNoRows
		}
		if resolution == "hidden" && (inTrash || topic.deleted) {
			return errReportInTrash
		}
		result, err := tx.Exec(ctx, `
			UPDATE post_reports SET resolved_at = now(), resolved_by = $2, resolution = $3
			WHERE id = $1 AND resolved_at IS NULL
		`, id, actorID, resolution)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		event := "report_dismissed"
		if resolution == "confirmed" || resolution == "hidden" {
			event = "report_resolved"
		}
		if resolution == "hidden" {
			if err := applyModeration(ctx, tx, topic, post, actorID, "hide"); err != nil {
				return err
			}
		}
		applied = true
		return recordForumEvent(ctx, tx, event, topic.nodeID, topic.id, post.id, actorID)
	})
	return applied && err == nil, err
}
