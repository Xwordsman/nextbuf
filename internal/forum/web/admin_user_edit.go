package web

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"nextbuf/internal/forum/trust"
)

type adminUserDetails struct {
	adminUser
	ProfileTitle                                  string
	Revision                                      int64
	VisitDays, TopicsRead, PostsRead, ReadingSecs int64
	LastVisit                                     string
}

type adminUserEditForm struct {
	Member                          adminUserDetails
	Name, ProfileTitle, PointDelta  string
	Trust, TrustMode, Penalty, Days string
	PenaltyPublicNote               string
	Action, Back                    string
	Levels                          []adminTopicOption
	Groups                          []adminTopicOption
	Group                           string
	Errors                          map[string]string
	CanReset, CanChangeGroup, Saved bool
}

var (
	errAdminUserChanged = errors.New("member has already been edited")
	errAdminUserBalance = errors.New("point adjustment exceeds balance limits")
	errAdminUserGroup   = errors.New("account cannot join this management group")
)

func (s store) adminUserDetails(ctx context.Context, id int64) (adminUserDetails, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+adminUserColumns+`, u.profile_title, u.admin_edit_revision,
		days.visits, (SELECT count(*) FROM trust_topic_visits WHERE user_id = u.id), days.posts, days.seconds, days.last_visit
		FROM users u JOIN admin_groups g ON g.id = u.admin_group_id CROSS JOIN LATERAL (
			SELECT count(*) AS visits, COALESCE(sum(posts_read), 0) AS posts, COALESCE(sum(reading_seconds), 0) AS seconds,
			       COALESCE(to_char(max(day), 'YYYY-MM-DD'), '') AS last_visit
			FROM trust_visit_days WHERE user_id = u.id
		) days WHERE u.id = $1 AND NOT u.is_bot`, id)
	if err != nil {
		return adminUserDetails{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[adminUserDetails])
}

func (app *web) adminUserEdit(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	id := parseAdminNodeID(r.PathValue("id"))
	if id == 0 {
		app.problem(w, r, http.StatusNotFound)
		return
	}
	ctx, query := r.Context(), r.URL.Query()
	member, err := app.store.adminUserDetails(ctx, id)
	if err != nil {
		app.contentError(w, r, err)
		return
	}
	levels, err := app.store.adminUserLevels(ctx)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	back := adminUsersURL(query, parseAdminNodeID(query.Get("page")))
	groups, err := app.store.adminGroupOptions(ctx)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	form := adminUserEditForm{
		Member: member, Name: member.Name, ProfileTitle: member.ProfileTitle, Trust: strconv.Itoa(member.Trust),
		TrustMode: "automatic", Penalty: "keep", PointDelta: "0", Levels: levels, Back: back,
		Action: member.EditPath() + strings.TrimPrefix(back, adminUsersPath),
		Group:  strconv.FormatInt(member.GroupID, 10), Groups: groups, CanChangeGroup: id != actor.ID,
		CanReset: !member.Admin || id == actor.ID, Saved: query.Get("saved") == "1",
		Errors: make(map[string]string),
	}
	if member.TrustLocked {
		form.TrustMode = "locked"
	}
	render := func(status int) {
		app.render(w, r, status, view{Kind: "admin-user-edit", Title: "编辑会员", User: actor,
			AdminPage: true, AdminUserPath: adminUsersPath, AdminUserEdit: form})
	}
	if r.Method != http.MethodPost {
		render(http.StatusOK)
		return
	}
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	form.Saved = false
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision < 0 {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if revision != member.Revision {
		form.Errors["form"] = "会员资料已更新。请核对当前资料后再编辑。"
		render(http.StatusConflict)
		return
	}
	form.Name = strings.TrimSpace(r.PostForm.Get("name"))
	form.ProfileTitle = strings.TrimSpace(r.PostForm.Get("profile_title"))
	form.Trust, form.TrustMode = r.PostForm.Get("trust"), r.PostForm.Get("trust_mode")
	form.PointDelta = strings.TrimSpace(r.PostForm.Get("point_delta"))
	form.Penalty, form.Days = r.PostForm.Get("penalty"), strings.TrimSpace(r.PostForm.Get("days"))
	form.PenaltyPublicNote = strings.TrimSpace(r.PostForm.Get("penalty_public_note"))
	if value := r.PostForm.Get("group_id"); value != "" && value != form.Group {
		if !form.CanChangeGroup {
			app.problem(w, r, http.StatusForbidden)
			return
		}
		form.Group = value
		if !adminUserOption(form.Groups, value) {
			form.Errors["group_id"] = "请选择有效的管理组。"
		}
	}
	level, days, delta := form.validate()
	newSecret, confirm := r.PostForm.Get("password"), r.PostForm.Get("confirm_password")
	if newSecret != "" || confirm != "" {
		if !form.CanReset {
			app.problem(w, r, http.StatusForbidden)
			return
		}
		validatePassword(form.Errors, newSecret, confirm)
	}
	if member.Admin && form.Penalty != "keep" {
		app.problem(w, r, http.StatusForbidden)
		return
	}
	if len(form.Errors) != 0 {
		render(http.StatusUnprocessableEntity)
		return
	}
	var hash string
	if newSecret != "" {
		encoded, err := bcrypt.GenerateFromPassword([]byte(newSecret), bcrypt.DefaultCost)
		if err != nil {
			app.problem(w, r, http.StatusInternalServerError)
			return
		}
		hash = string(encoded)
	}
	if form.Name == "" {
		form.Name = member.Username
	}
	err = app.store.updateAdminUser(ctx, actor.ID, form, level, days, delta, hash)
	switch {
	case errors.Is(err, errAdminUserChanged):
		form.Errors["form"] = "保存期间会员资料发生了变化。请重新打开编辑页，核对后再修改。"
		render(http.StatusConflict)
	case errors.Is(err, errAdminUserBalance):
		form.Errors["point_delta"] = "调整后的余额必须在系统允许的范围内，且不能低于 0。"
		render(http.StatusUnprocessableEntity)
	case errors.Is(err, errAdminUserGroup):
		form.Errors["group_id"] = "开通后台权限前，账号需已设置密码且处于正常状态。"
		render(http.StatusUnprocessableEntity)
	case err != nil:
		app.contentError(w, r, err)
	default:
		saved, _ := r.URL.Parse(form.Action)
		params := saved.Query()
		params.Set("saved", "1")
		saved.RawQuery = params.Encode()
		seeOther(w, r, saved.RequestURI())
	}
}

func (f adminUserEditForm) validate() (level, days int, delta int64) {
	if !validAdminProfileText(f.Name, 60) {
		f.Errors["name"] = "请输入不超过 60 个字符的昵称。"
	}
	if !validAdminProfileText(f.ProfileTitle, 40) {
		f.Errors["profile_title"] = "请输入不超过 40 个字符的头衔。"
	}
	level, _ = strconv.Atoi(f.Trust)
	if !adminUserOption(f.Levels, f.Trust) {
		f.Errors["trust"] = "请选择有效的信任等级。"
	}
	if f.TrustMode != "automatic" && f.TrustMode != "locked" {
		f.Errors["trust_mode"] = "请选择信任等级的更新方式。"
	}
	if f.PointDelta != "" {
		var err error
		delta, err = strconv.ParseInt(f.PointDelta, 10, 64)
		if err != nil {
			f.Errors["point_delta"] = "请输入有效的整数。"
		}
	}
	switch f.Penalty {
	case "silence", "suspend":
		days, _ = strconv.Atoi(f.Days)
		if days < 1 || days > 3650 {
			f.Errors["days"] = "请输入 1 至 3650 天。"
		}
		if !validPublishText(f.PenaltyPublicNote, maxPenaltyPublicNote, false) {
			f.Errors["penalty_public_note"] = "公示说明限 200 个字符，请填写单行文本。"
		}
	case "keep", "normal":
	default:
		f.Errors["penalty"] = "请选择有效的账号状态操作。"
	}
	return level, days, delta
}

func validAdminProfileText(value string, limit int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit && !strings.ContainsFunc(value, unicode.IsControl)
}

func (s store) updateAdminUser(ctx context.Context, actorID int64, form adminUserEditForm, level, days int, delta int64, hash string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockGroupAdministration(ctx, tx, actorID); err != nil {
			return err
		}
		id := form.Member.ID
		var revision, balance, groupID int64
		var name, title string
		var admin, locked, hasPassword bool
		var previous int
		var silenced, suspended *time.Time
		if err := tx.QueryRow(ctx, `SELECT admin_edit_revision, copper_balance, display_name, profile_title, is_admin,
			admin_group_id, password_hash IS NOT NULL,
			trust_level, trust_locked, CASE WHEN silenced_until > now() THEN silenced_until END,
			CASE WHEN suspended_until > now() THEN suspended_until END
			FROM users WHERE id = $1 AND NOT is_bot FOR NO KEY UPDATE`, id).Scan(&revision, &balance, &name, &title,
			&admin, &groupID, &hasPassword, &previous, &locked, &silenced, &suspended); err != nil {
			return err
		}
		if revision != form.Member.Revision || locked != form.Member.TrustLocked || locked && previous != form.Member.Trust {
			return errAdminUserChanged
		}
		if admin && (form.Penalty != "keep" || id != actorID && hash != "") {
			return errTrustPermission
		}
		if delta < -balance || delta > math.MaxInt64-balance {
			return errAdminUserBalance
		}
		var changed []string
		newGroupID := groupID
		if form.Group != "" {
			newGroupID = parseAdminNodeID(form.Group)
		}
		groupChanged := newGroupID != groupID
		if groupChanged {
			if id == actorID {
				return errTrustPermission
			}
			var backend bool
			if err := tx.QueryRow(ctx, `SELECT backend FROM admin_groups WHERE id = $1`, newGroupID).Scan(&backend); err != nil {
				return err
			}
			if backend && ((!hasPassword && hash == "") || silenced != nil || suspended != nil ||
				form.Penalty == "silence" || form.Penalty == "suspend") {
				return errAdminUserGroup
			}
			changed = append(changed, "admin_group_id")
		}
		if name != form.Name {
			changed = append(changed, "display_name")
		}
		if title != form.ProfileTitle {
			changed = append(changed, "profile_title")
		}
		if delta != 0 {
			changed = append(changed, "point_balance")
		}
		if hash != "" {
			changed = append(changed, "password")
		}
		if form.TrustMode == "locked" && (!locked || previous != level) {
			if err := trust.WriteLevel(ctx, tx, id, actorID, previous, level, true); err != nil {
				return err
			}
			changed = append(changed, "trust_level")
		} else if form.TrustMode == "automatic" && locked {
			if err := trust.RestoreAutomatic(ctx, tx, id, actorID, previous); err != nil {
				return err
			}
			changed = append(changed, "trust_level")
		}
		kind, revoke := form.Penalty, form.Penalty == "normal"
		if revoke {
			kind = ""
		}
		revokeActive := revoke && (silenced != nil || suspended != nil)
		applySilence := kind == "silence" && silenced == nil
		applySuspension := kind == "suspend" && suspended == nil
		if revokeActive || applySilence || applySuspension {
			if err := writeMemberPenalty(ctx, tx, id, actorID, kind, days, revoke, form.PenaltyPublicNote); err != nil {
				return err
			}
			changed = append(changed, "account_status")
		}
		if len(changed) == 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET display_name = $2, profile_title = $3, copper_balance = $4,
			password_hash = COALESCE(NULLIF($5, ''), password_hash), admin_edit_revision = $6,
			admin_group_id = $7::bigint, is_admin = ($7::bigint = 99) WHERE id = $1`,
			id, form.Name, form.ProfileTitle, balance+delta, hash, revision+1, newGroupID); err != nil {
			return err
		}
		if (hash != "" || groupChanged) && !applySuspension {
			if _, err := tx.Exec(ctx, `DELETE FROM auth_sessions WHERE user_id = $1`, id); err != nil {
				return err
			}
		}
		if delta != 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO point_entries (user_id, kind, amount, created_at)
				VALUES ($1, 'admin_adjustment', $2, statement_timestamp())`, id, delta); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO admin_user_edits (user_id, revision, actor_id, changed_fields, point_delta, previous_group_id, new_group_id)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6::bigint, $7::bigint), NULLIF($7::bigint, $6::bigint))`,
			id, revision+1, actorID, changed, delta, groupID, newGroupID)
		return err
	})
}
