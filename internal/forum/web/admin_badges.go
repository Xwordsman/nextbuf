package web

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"nextbuf/internal/forum/badges"
	"nextbuf/internal/forum/pagination"
)

const adminBadgesPath = adminUsersPath + "/badges"

var errBadgeChanged = errors.New("badge already edited")
var errBadgeDuplicate = errors.New("member already has this badge")
var errBadgeHasHistory = errors.New("badge has award history")
var errBadgeRepeated = errors.New("badge has members with multiple awards")

type adminBadgeView struct {
	Items                           []badgeDefinition
	Badge                           badgeDefinition
	Query, Category, Status, Notice string
	Error, Username, Reason, Key    string
	ScanRunning                     bool
}

func (adminBadgeView) Categories() []string       { return badgeCategories }
func (adminBadgeView) Grades() []adminTopicOption { return badgeGrades }
func (adminBadgeView) Styles() []adminTopicOption { return badgeTitleStyles }
func (adminBadgeView) Icons() []adminTopicOption  { return badgeIcons }
func (adminBadgeView) Rules() []badgeRule         { return badgeRules }

func (app *web) registerAdminBadgeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+adminBadgesPath, app.adminOnly(app.adminBadges))
	mux.HandleFunc("POST "+adminBadgesPath+"/review", app.adminOnly(app.adminBadgeReview))
	mux.HandleFunc("GET "+adminBadgesPath+"/{id}/awards", app.adminOnly(app.adminBadgeAwards))
	mux.HandleFunc("POST "+adminBadgesPath+"/{id}/grant", app.adminOnly(app.adminBadgeGrant))
	mux.HandleFunc("POST "+adminBadgesPath+"/{id}/revoke", app.adminOnly(app.adminBadgeRevoke))
	mux.HandleFunc("POST "+adminBadgesPath+"/{id}/delete", app.adminOnly(app.adminBadgeDelete))
	for _, method := range []string{"GET ", "POST "} {
		mux.HandleFunc(method+adminBadgesPath+"/new", app.adminOnly(app.adminBadgeForm))
		mux.HandleFunc(method+adminBadgesPath+"/{id}/edit", app.adminOnly(app.adminBadgeForm))
	}
}

func (app *web) adminBadges(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	q := r.URL.Query()
	data := adminBadgeView{Query: strings.TrimSpace(q.Get("q")), Category: q.Get("category"), Status: q.Get("status"), Notice: q.Get("notice")}
	if !validPublishText(data.Query, 64, true) || (data.Category != "" && !slices.Contains(badgeCategories, data.Category)) ||
		!slices.Contains([]string{"", "enabled", "disabled", "unavailable"}, data.Status) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	items, err := app.store.badges(r.Context(), false, data.Query, data.Category, data.Status)
	if err == nil {
		err = app.store.pool.QueryRow(r.Context(), `SELECT through_user_id > 0 OR checked_at IS NULL FROM badge_review_scan`).Scan(&data.ScanRunning)
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data.Items = items
	app.render(w, r, http.StatusOK, view{Kind: "admin-badges", Title: "徽章管理", User: actor, AdminPage: true, AdminUserPath: adminBadgesPath, AdminBadge: data})
}

func (app *web) adminBadgeForm(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	title := "新建徽章"
	data := adminBadgeView{Badge: badgeDefinition{Category: "社区", Icon: "award", Grade: "bronze", Rule: "manual", Enabled: true}}
	if raw := r.PathValue("id"); raw != "" {
		id := parseAdminNodeID(raw)
		badge, err := app.store.badge(ctx, id, false)
		if err != nil {
			app.contentError(w, r, err)
			return
		}
		data.Badge, title = badge, "编辑徽章"
	}
	render := func(status int) {
		app.render(w, r, status, view{Kind: "admin-badge-form", Title: title, User: actor, AdminPage: true, AdminUserPath: adminBadgesPath, AdminBadge: data})
	}
	if r.Method != http.MethodPost {
		render(http.StatusOK)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if r.PostForm.Get("revision") != strconv.FormatInt(data.Badge.Revision, 10) {
		app.problem(w, r, http.StatusConflict)
		return
	}
	data.Error = data.Badge.readForm(r.PostForm)
	if data.Error != "" {
		render(http.StatusUnprocessableEntity)
		return
	}
	id, err := app.store.saveBadge(ctx, actor.ID, data.Badge)
	var constraint *pgconn.PgError
	switch {
	case err == nil:
		seeOther(w, r, (badgeDefinition{ID: id}).AdminURL()+"?notice=saved")
	case errors.Is(err, errBadgeChanged):
		app.problem(w, r, http.StatusConflict)
	case errors.Is(err, errBadgeRepeated):
		data.Error = "有成员已持有多份徽章。撤销多余记录后可改为只授予一次。"
		render(http.StatusUnprocessableEntity)
	case errors.As(err, &constraint) && constraint.ConstraintName == "badges_name_idx":
		data.Error = "该徽章名称已存在。"
		render(http.StatusUnprocessableEntity)
	default:
		app.contentError(w, r, err)
	}
}

func (b *badgeDefinition) readForm(form url.Values) string {
	previousRule := b.Rule
	b.Name, b.Description = strings.TrimSpace(form.Get("name")), normalizePostBody(form.Get("description"))
	b.Category, b.Icon, b.Grade = form.Get("category"), form.Get("icon"), form.Get("grade")
	b.Enabled, b.Repeatable = form.Get("enabled") == "1", form.Get("repeatable") == "1"
	b.TitleStyle, b.Rule = form.Get("title_style"), form.Get("rule")
	if b.Name == "" || !validPublishText(b.Name, 64, false) || b.Description == "" || !validPublishText(b.Description, 255, true) {
		return "请输入 1 至 64 字的名称和 1 至 255 字的说明。"
	}
	if !slices.Contains(badgeCategories, b.Category) || !hasBadgeOption(badgeIcons, b.Icon) ||
		!hasBadgeOption(badgeGrades, b.Grade) || !hasBadgeOption(badgeTitleStyles, b.TitleStyle) {
		return "请选择有效的分类、图标、级别和头衔样式。"
	}
	var err error
	b.SortOrder, err = strconv.Atoi(form.Get("sort_order"))
	if err != nil || b.SortOrder < 0 || b.SortOrder > 9999 {
		return "排序请输入 0 至 9999 之间的数字。"
	}
	if b.Rule == "unavailable" && previousRule == "unavailable" {
		if b.Enabled {
			return "请选择有效的授予规则后再启用这枚徽章。"
		}
		return ""
	}
	rule := findBadgeRule(b.Rule)
	if rule.Key == "" {
		return "请选择有效的授予规则。"
	}
	if b.Repeatable && !rule.CanRepeat {
		return "该规则每位会员只能获得一次。"
	}
	b.Threshold, b.SecondaryThreshold = 0, 0
	if rule.Threshold != "" {
		maxValue := rule.Maximum
		if maxValue == 0 {
			maxValue = 1000000
		}
		b.Threshold, err = strconv.Atoi(form.Get("threshold"))
		if err != nil || b.Threshold < 1 || b.Threshold > maxValue {
			return rule.Threshold + "请输入 1 至 " + strconv.Itoa(maxValue) + " 之间的数字。"
		}
	}
	if rule.Secondary != "" {
		b.SecondaryThreshold, err = strconv.Atoi(form.Get("secondary_threshold"))
		if err != nil || b.SecondaryThreshold < 1 || b.SecondaryThreshold > 1000000 {
			return rule.Secondary + "请输入 1 至 1000000 之间的数字。"
		}
	}
	return ""
}

func hasBadgeOption(options []adminTopicOption, value string) bool {
	return slices.ContainsFunc(options, func(option adminTopicOption) bool { return option.Value == value })
}

func withAdminBadgeWrite(ctx context.Context, pool *pgxpool.Pool, actorID int64, write func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := lockGroupAdministration(ctx, tx, actorID); err != nil {
			return err
		}
		if err := badges.LockWrites(ctx, tx); err != nil {
			return err
		}
		return write(tx)
	})
}

func (s store) saveBadge(ctx context.Context, actorID int64, b badgeDefinition) (int64, error) {
	err := withAdminBadgeWrite(ctx, s.pool, actorID, func(tx pgx.Tx) error {
		args := []any{b.Name, b.Description, b.Category, b.Icon, b.Grade, b.Enabled, b.TitleStyle, b.Repeatable, b.Rule, b.Threshold, b.SecondaryThreshold, b.SortOrder}
		if b.ID == 0 {
			if err := tx.QueryRow(ctx, `INSERT INTO badges (name, description, category, icon, grade, enabled,
				title_style, repeatable, rule, threshold, secondary_threshold, sort_order)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`, args...).Scan(&b.ID); err != nil {
				return err
			}
		} else {
			if !b.Repeatable {
				var repeated bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM badge_grants WHERE badge_id = $1 AND revoked_at IS NULL
					GROUP BY user_id HAVING count(*) > 1)`, b.ID).Scan(&repeated); err != nil {
					return err
				}
				if repeated {
					return errBadgeRepeated
				}
			}
			result, err := tx.Exec(ctx, `UPDATE badges SET name=$1, description=$2, category=$3, icon=$4, grade=$5, enabled=$6,
				title_style=$7, repeatable=$8, rule=$9, threshold=$10, secondary_threshold=$11, sort_order=$12, revision=revision+1
				WHERE id=$13 AND revision=$14`, append(args, b.ID, b.Revision)...)
			if err != nil {
				return err
			}
			if result.RowsAffected() == 0 {
				return errBadgeChanged
			}
		}
		if b.TitleStyle == "" {
			if _, err := tx.Exec(ctx, `DELETE FROM badge_titles WHERE badge_id=$1`, b.ID); err != nil {
				return err
			}
		}
		if b.Enabled && b.Rule != "manual" {
			return badges.ResetScan(ctx, tx)
		}
		return nil
	})
	return b.ID, err
}

func (app *web) adminBadgeAwards(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	app.renderBadgeAwards(w, r, actor, http.StatusOK, adminBadgeView{Key: rand.Text(), Notice: r.URL.Query().Get("notice")})
}

func (app *web) renderBadgeAwards(w http.ResponseWriter, r *http.Request, actor sessionUser, status int, data adminBadgeView) {
	id := parseAdminNodeID(r.PathValue("id"))
	badge, err := app.store.badge(r.Context(), id, false)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	request, cursor, err := badgeCursor(r)
	if err != nil {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	grants, err := app.store.badgeGrants(r.Context(), id, false, cursor, request.Before)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	grants, links := pagination.Slice(grants, badgePageSize, request, badge.AdminURL(), func(item badgeGrant) string { return strconv.FormatInt(item.ID, 10) })
	data.Badge = badge
	app.render(w, r, status, view{Kind: "admin-badge-awards", Title: badge.Name, User: actor, AdminPage: true, AdminUserPath: adminBadgesPath,
		AdminBadge: data, BadgeGrants: grants, Links: links})
}

func (app *web) adminBadgeGrant(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	id := parseAdminNodeID(r.PathValue("id"))
	data := adminBadgeView{Key: r.PostForm.Get("request_key"), Username: strings.ToLower(strings.TrimSpace(r.PostForm.Get("username"))), Reason: normalizePostBody(r.PostForm.Get("reason"))}
	if !validBadgeRequestKey(data.Key) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if data.Username == "" || !validPublishText(data.Username, 50, false) || !validPublishText(data.Reason, 250, true) {
		data.Error = "请输入准确的用户名，授予说明最多 250 字。"
	} else {
		err := app.store.grantBadge(r.Context(), actor.ID, id, data)
		switch {
		case err == nil:
			seeOther(w, r, (badgeDefinition{ID: id}).AdminURL()+"?notice=granted")
			return
		case errors.Is(err, errBadgeDuplicate):
			data.Error = "该会员已经获得这枚徽章。"
		case errors.Is(err, pgx.ErrNoRows):
			data.Error = "请确认徽章已启用，且该用户名属于有效会员。"
		default:
			app.contentError(w, r, err)
			return
		}
	}
	app.renderBadgeAwards(w, r, actor, http.StatusUnprocessableEntity, data)
}

func (s store) grantBadge(ctx context.Context, actorID, id int64, data adminBadgeView) error {
	return withAdminBadgeWrite(ctx, s.pool, actorID, func(tx pgx.Tx) error {
		var userID int64
		var repeatable, replay, awarded bool
		occurrence := "manual:" + data.Key
		err := tx.QueryRow(ctx, `SELECT u.id, b.repeatable,
			EXISTS (SELECT 1 FROM badge_grants WHERE badge_id=b.id AND user_id=u.id AND occurrence=$3),
			EXISTS (SELECT 1 FROM badge_grants WHERE badge_id=b.id AND user_id=u.id AND revoked_at IS NULL)
			FROM badges b CROSS JOIN users u WHERE b.id=$1 AND u.username=$2 AND b.enabled
			AND NOT u.is_bot AND (u.suspended_until > now()) IS NOT TRUE`, id, data.Username, occurrence).
			Scan(&userID, &repeatable, &replay, &awarded)
		if err != nil || replay {
			return err
		}
		if awarded && !repeatable {
			return errBadgeDuplicate
		}
		_, err = tx.Exec(ctx, `INSERT INTO badge_grants (badge_id, user_id, granted_by, occurrence, reason, automatic)
			VALUES ($1,$2,$3,$4,$5,false)`, id, userID, actorID, occurrence, data.Reason)
		return err
	})
}

func (app *web) adminBadgeRevoke(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	id, grant := parseAdminNodeID(r.PathValue("id")), parseAdminNodeID(r.PostForm.Get("grant_id"))
	reason := normalizePostBody(r.PostForm.Get("reason"))
	if grant == 0 || reason == "" || !validPublishText(reason, 250, true) {
		app.problem(w, r, http.StatusUnprocessableEntity)
		return
	}
	ctx := r.Context()
	err := withAdminBadgeWrite(ctx, app.store.pool, actor.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `WITH revoked AS (
			UPDATE badge_grants SET revoked_at=statement_timestamp(), revoked_by=$3, revoke_reason=$4
			WHERE id=$1 AND badge_id=$2 AND revoked_at IS NULL RETURNING user_id, badge_id
		)
		DELETE FROM badge_titles bt USING revoked r WHERE bt.user_id=r.user_id AND bt.badge_id=r.badge_id
		AND NOT EXISTS (SELECT 1 FROM badge_grants g WHERE g.id<>$1 AND g.badge_id=r.badge_id AND g.user_id=r.user_id AND g.revoked_at IS NULL)`, grant, id, actor.ID, reason)
		return err
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, (badgeDefinition{ID: id}).AdminURL()+"?notice=revoked")
}

func (app *web) adminBadgeDelete(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) || r.PostForm.Get("confirm") != "1" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	id := parseAdminNodeID(r.PathValue("id"))
	ctx := r.Context()
	err := withAdminBadgeWrite(ctx, app.store.pool, actor.ID, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `DELETE FROM badges b WHERE b.id=$1 AND NOT b.builtin
			AND NOT EXISTS (SELECT 1 FROM badge_grants WHERE badge_id=b.id)`, id)
		if err == nil && result.RowsAffected() == 0 {
			return errBadgeHasHistory
		}
		return err
	})
	if errors.Is(err, errBadgeHasHistory) {
		seeOther(w, r, (badgeDefinition{ID: id}).AdminURL()+"?notice=retained")
	} else if err != nil {
		app.contentError(w, r, err)
	} else {
		seeOther(w, r, adminBadgesPath+"?notice=deleted")
	}
}

func (app *web) adminBadgeReview(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	err := withAdminBadgeWrite(ctx, app.store.pool, actor.ID, func(tx pgx.Tx) error {
		return badges.ResetScan(ctx, tx)
	})
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	seeOther(w, r, adminBadgesPath+"?notice=review")
}
