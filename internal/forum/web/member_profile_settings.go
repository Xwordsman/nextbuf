package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/badges"
)

const memberProfileSettingsPath = memberSettingsPath + "/profile"

type profileFieldSpec struct {
	Key, Label, Column, Hint string
	Limit                    int
	Multiline                bool
}

var memberProfileFields = [...]profileFieldSpec{
	{Key: "name", Label: "显示名称", Column: "display_name", Limit: 60},
	{Key: "website", Label: "个人网站", Column: "profile_website", Hint: "填写以 https:// 或 http:// 开头的网址。", Limit: 500},
	{Key: "company", Label: "所在公司", Column: "profile_company", Limit: 80},
	{Key: "position", Label: "工作职位", Column: "profile_position", Limit: 80},
	{Key: "location", Label: "所在地", Column: "profile_location", Limit: 80},
	{Key: "bio", Label: "个人简介", Column: "profile_bio", Limit: 500, Multiline: true},
	{Key: "signature", Label: "我的签名", Column: "profile_signature", Hint: "签名显示在你发布的主题正文底部和用户卡片中，清空后隐藏。", Limit: 300, Multiline: true},
}

type profileFieldView struct {
	profileFieldSpec
	Value, Input, Error string
}

type profileSwitch struct {
	Key, Label, Hint string
	Enabled          bool
}

type profileTitleChoice struct {
	Value, Label string
}

type memberProfileSettingsView struct {
	Fields                []profileFieldView
	Signature             profileFieldView
	Switches              []profileSwitch
	Titles                []profileTitleChoice
	Title, TitleChoice    string
	Dialog, Error, Notice string
	CoverURL, CoverError  string
}

func (s store) memberProfileSettings(ctx context.Context, id int64) (memberProfileSettingsView, error) {
	var form memberProfileSettingsView
	var name, website, company, position, location, bio, signature, title string
	var showTitle, showOnline, showLevel, hasCover bool
	err := s.pool.QueryRow(ctx, `SELECT display_name, profile_website, profile_company, profile_position, profile_location,
		profile_bio, profile_signature, profile_title, show_profile_title, show_online_status, show_profile_level,
		profile_cover IS NOT NULL
		FROM users WHERE id = $1`, id).Scan(&name, &website, &company, &position, &location, &bio, &signature, &title,
		&showTitle, &showOnline, &showLevel, &hasCover)
	if err != nil {
		return form, err
	}
	if hasCover {
		form.CoverURL = memberProfileCoverURL(id)
	}
	values := [...]string{name, website, company, position, location, bio, signature}
	for i, spec := range memberProfileFields {
		field := profileFieldView{profileFieldSpec: spec, Value: values[i], Input: values[i]}
		if spec.Key == "signature" {
			form.Signature = field
		} else {
			form.Fields = append(form.Fields, field)
		}
	}
	form.Switches = []profileSwitch{
		{"online", "显示在线状态", "在线时在社区统计的在线用户名单和头像上展示状态，并在用户卡片显示最后活跃日期。", showOnline},
		{"level", "显示等级与声望", "在主题列表、帖子和个人主页显示信任等级。", showLevel},
	}
	form.Titles = []profileTitleChoice{{"hide", "不显示头衔"}}
	form.TitleChoice = "hide"
	if title != "" {
		form.Titles = append(form.Titles, profileTitleChoice{"default", title})
		if showTitle {
			form.Title, form.TitleChoice = title, "default"
		}
	}
	grants, err := s.profileBadges(ctx, id, nil)
	if err != nil {
		return form, err
	}
	for _, badge := range grants {
		if badge.TitleStyle == "" {
			continue
		}
		value := strconv.FormatInt(badge.ID, 10)
		form.Titles = append(form.Titles, profileTitleChoice{value, badge.Name})
		if showTitle && badge.Selected {
			form.Title, form.TitleChoice = badge.Name, value
		}
	}
	return form, nil
}

func (app *web) memberProfilePreferences(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	form, err := app.store.memberProfileSettings(r.Context(), actor.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if !parseForm(w, r) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		field, value := r.PostForm.Get("field"), r.PostForm.Get("value")
		err = app.updateProfilePreference(r, actor, &form, field, value)
		switch {
		case err == nil:
			seeOther(w, r, memberProfileSettingsPath+"?saved=1")
			return
		case errors.Is(err, errTrustPermission):
			app.problem(w, r, http.StatusForbidden)
			return
		case form.Error != "":
			status, form.Dialog = http.StatusUnprocessableEntity, field
		default:
			app.databaseError(w, r, err)
			return
		}
	} else if r.URL.Query().Get("saved") == "1" {
		form.Notice = "个人资料设置已保存。"
	}
	data := view{Kind: "member-settings", Title: "个人资料 · 我的设置", User: actor}
	data.MemberSettings.Profile = form
	app.renderMemberSettings(w, r, status, data, memberProfileSettingsTab)
}

func (app *web) updateProfilePreference(r *http.Request, actor sessionUser, form *memberProfileSettingsView, field, input string) error {
	ctx := r.Context()
	switch field {
	case "nodes", "online", "level":
		enabled, err := strconv.ParseBool(input)
		if err != nil {
			return errTrustPermission
		}
		return app.store.saveProfilePreference(ctx, actor.ID, false, false, func(tx pgx.Tx) error {
			column := map[string]string{"nodes": "show_joined_nodes", "online": "show_online_status", "level": "show_profile_level"}[field]
			if _, err := tx.Exec(ctx, `UPDATE users SET `+column+` = $2 WHERE id = $1`, actor.ID, enabled); err != nil {
				return err
			}
			if field == "online" && !enabled {
				_, err := tx.Exec(ctx, `DELETE FROM online_members WHERE user_id = $1`, actor.ID)
				return err
			}
			return nil
		})
	case "title":
		var badgeID int64
		if input != "hide" && input != "default" {
			badgeID = parseAdminNodeID(input)
			if badgeID == 0 {
				form.Error = "请选择可用的头衔。"
				return errors.New(form.Error)
			}
		}
		err := app.store.saveProfilePreference(ctx, actor.ID, true, true, func(tx pgx.Tx) error {
			if err := setMemberBadgeTitle(ctx, tx, actor.ID, badgeID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE users SET show_profile_title = $2 WHERE id = $1`, actor.ID, input != "hide")
			return err
		})
		if errors.Is(err, errProfileBadgeTitle) {
			form.Error = "该徽章头衔已不可用，请重新选择。"
		}
		return err
	}
	for _, spec := range memberProfileFields {
		if field != spec.Key {
			continue
		}
		value, err := profileFieldValue(spec, input, currentSite(r).Security)
		if err != nil {
			form.Error = err.Error()
			for i := range form.Fields {
				if form.Fields[i].Key == field {
					form.Fields[i].Input = input
					form.Fields[i].Error = form.Error
				}
			}
			if field == "signature" {
				form.Signature.Input = input
				form.Signature.Error = form.Error
			}
			return err
		}
		return app.store.saveProfilePreference(ctx, actor.ID, true, false, func(tx pgx.Tx) error {
			query := `UPDATE users SET ` + spec.Column + ` = $2`
			if field == "name" {
				query += `, admin_edit_revision = admin_edit_revision + 1`
			}
			_, err := tx.Exec(ctx, query+` WHERE id = $1`, actor.ID, value)
			return err
		})
	}
	return errTrustPermission
}

func profileFieldValue(spec profileFieldSpec, value string, security securitySettings) (string, error) {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\r\n", "\n"))
	if value == "" {
		if spec.Key == "name" {
			return "", errors.New("请填写显示名称。")
		}
		return "", nil
	}
	if !validPublishText(value, spec.Limit, spec.Multiline) {
		return "", fmt.Errorf("请输入不超过 %d 个字符的有效内容。", spec.Limit)
	}
	if spec.Key == "website" {
		u, err := url.Parse(value)
		if err != nil || u.Hostname() == "" || u.User != nil || strings.Contains(value, `\`) ||
			(u.Scheme != "http" && u.Scheme != "https") {
			return "", errors.New("请填写有效的 HTTP 或 HTTPS 网址。")
		}
		return value, nil
	}
	queued, err := security.filterContent(nil, &value, 0, 0, false)
	if err != nil {
		return "", err
	}
	if queued {
		return "", errSensitiveContent
	}
	if !validPublishText(value, spec.Limit, spec.Multiline) {
		return "", errInvalidFilteredContent
	}
	return value, nil
}

func (s store) saveProfilePreference(ctx context.Context, id int64, publicEdit, badgeWrite bool, update func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if badgeWrite {
			if err := badges.LockWrites(ctx, tx); err != nil {
				return err
			}
		}
		var canPublish bool
		err := tx.QueryRow(ctx, `SELECT (silenced_until > now()) IS NOT TRUE FROM users
			WHERE id = $1 AND account_closed_at IS NULL AND (suspended_until > now()) IS NOT TRUE FOR UPDATE`, id).Scan(&canPublish)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && publicEdit && !canPublish {
			return errTrustPermission
		}
		if err != nil {
			return err
		}
		if err := update(tx); err != nil {
			return err
		}
		return recordForumEvent(ctx, tx, "member_profile_updated", 0, 0, 0, id)
	})
}
