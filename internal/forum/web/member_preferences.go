package web

import (
	"context"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"
)

const memberPreferencesPath = memberSettingsPath + "/general"

var memberPreferencesTab = memberSettingsTab{Path: memberPreferencesPath, Label: "偏好"}

type memberPreferences struct {
	Theme                      string                                    `json:"theme"`
	Home                       string                                    `json:"home"`
	Layout                     string                                    `json:"layout"`
	FeedMode                   string                                    `json:"feed_mode"`
	ReplyLayout                string                                    `json:"reply_layout"`
	Sidebar                    string                                    `json:"sidebar"`
	NewTab                     bool                                      `json:"new_tab"`
	ManualMedia                bool                                      `json:"manual_media"`
	HideSignatures             bool                                      `json:"hide_signatures"`
	NotificationSite           *bool                                     `json:"notification_site"`
	NotificationEmail          *bool                                     `json:"notification_email"`
	NotificationChannels       map[string]notificationChannelPreferences `json:"notification_channels"`
	NotificationQuietHours     *bool                                     `json:"notification_quiet_hours"`
	NotificationQuietStart     string                                    `json:"notification_quiet_start"`
	NotificationQuietEnd       string                                    `json:"notification_quiet_end"`
	NotificationBrowseSuppress *bool                                     `json:"notification_browse_suppress"`
	NotificationEmailFrequency string                                    `json:"notification_email_frequency"`
	NotificationEmailDigest    string                                    `json:"notification_email_digest"`
}

type preferenceChoice struct {
	Key, Label, Current, Value string
	Options                    []profileTitleChoice
}

var displayPreferences = []preferenceChoice{
	{Key: "theme", Label: "主题", Options: []profileTitleChoice{{"system", "跟随系统"}, {"light", "浅色模式"}, {"dark", "深色模式"}}},
	{Key: "home", Label: "默认首页", Options: []profileTitleChoice{{"site", "跟随站点"}, {"latest", "最新回复"}, {"newest", "最新帖子"}, {"hot", "热门"}, {"featured", "精华"}}},
	{Key: "layout", Label: "默认列表视图", Options: []profileTitleChoice{{"list", "列表"}, {"cards", "卡片"}}},
	{Key: "feed_mode", Label: "主题列表与回复加载方式", Options: []profileTitleChoice{{"scroll", "下拉加载"}, {"pages", "分页"}}},
	{Key: "sidebar", Label: "左菜单栏状态", Options: []profileTitleChoice{{"expanded", "展开"}, {"collapsed", "收起"}}},
}

var replyLayoutPreference = preferenceChoice{Key: "reply_layout", Label: "评论默认阅读方式", Options: []profileTitleChoice{{"flat", "平铺"}, {"nested", "嵌套"}}}

func (choice preferenceChoice) selected(value string) preferenceChoice {
	for _, option := range choice.Options {
		if option.Value == value {
			choice.Value, choice.Current = option.Value, option.Label
			return choice
		}
	}
	choice.Value, choice.Current = choice.Options[0].Value, choice.Options[0].Label
	return choice
}

type memberPreferencesView struct {
	Display     []preferenceChoice
	ReplyLayout preferenceChoice
	Reading     []profileSwitch
	Saved       bool
}

func (app *web) memberPreferences(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	prefs, site := actor.Preferences, currentSite(r)
	values := []string{actor.themeMode(r, site), prefs.Home, actor.feedLayout(r), actor.feedMode(site), prefs.Sidebar}
	form := memberPreferencesView{Saved: r.URL.Query().Get("saved") == "1", ReplyLayout: replyLayoutPreference.selected(actor.replyLayout(r))}
	for index, choice := range displayPreferences {
		form.Display = append(form.Display, choice.selected(values[index]))
	}
	form.Reading = []profileSwitch{
		{"new_tab", "新标签页打开帖子", "从主题列表、收藏或热门内容打开帖子时生效。", prefs.NewTab},
		{"manual_media", "自动播放视频与动图", "关闭后，正文内嵌视频和可识别的动图由你手动播放。", !prefs.ManualMedia},
		{"hide_signatures", "显示别人的签名", "控制主题正文底部和用户卡片里的签名。", !prefs.HideSignatures},
	}
	data := view{Kind: "member-settings", Title: "偏好 · 我的设置", User: actor}
	data.MemberSettings.Preferences = form
	app.renderMemberSettings(w, r, http.StatusOK, data, memberPreferencesTab)
}

func (app *web) updateMemberPreferences(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	field, value := r.PostForm.Get("field"), r.PostForm.Get("value")
	var input any = value
	switch field {
	case "new_tab", "manual_media", "hide_signatures":
		if value != "true" && value != "false" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		enabled := value == "true"
		if field != "new_tab" {
			enabled = !enabled
		}
		input = enabled
	case "reply_layout":
		if !validReplyLayout(value) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
	default:
		index := slices.IndexFunc(displayPreferences, func(choice preferenceChoice) bool { return choice.Key == field })
		if index < 0 || !slices.ContainsFunc(displayPreferences[index].Options, func(option profileTitleChoice) bool { return option.Value == value }) {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
	}
	if err := app.store.saveMemberPreference(r.Context(), actor.ID, field, input); err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, memberPreferencesPath+"?saved=1")
}

func (s store) saveMemberPreference(ctx context.Context, actorID int64, field string, value any) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE users SET member_preferences = member_preferences || $2::jsonb
			WHERE id = $1 AND account_closed_at IS NULL AND (suspended_until > now()) IS NOT TRUE`, actorID, map[string]any{field: value})
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return errTrustPermission
		}
		return recordForumEvent(ctx, tx, "member_preferences_updated", 0, 0, 0, actorID)
	})
}

func (actor sessionUser) themeMode(r *http.Request, site siteSettings) string {
	if actor.Preferences.Theme != "" {
		return actor.Preferences.Theme
	}
	if theme := preference(r, themeCookie); theme == "light" || theme == "dark" {
		return theme
	}
	return site.DefaultTheme
}

func (actor sessionUser) feedLayout(r *http.Request) string {
	if actor.Preferences.Layout != "" {
		return actor.Preferences.Layout
	}
	layout := preference(r, layoutCookie)
	if layout == "" {
		layout = preference(r, legacyLayoutCookie)
	}
	if layout == "cards" {
		return layout
	}
	return "list"
}

func (actor sessionUser) feedMode(site siteSettings) string {
	if actor.Preferences.FeedMode != "" {
		return actor.Preferences.FeedMode
	}
	if site.FeedMode == "scroll" {
		return "scroll"
	}
	return "pages"
}
