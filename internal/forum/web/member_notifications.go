package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/mail"
)

const memberNotificationsPath = memberSettingsPath + "/notifications"

type notificationChannelPreferences struct {
	Site  *bool `json:"site"`
	Email *bool `json:"email"`
}

type notificationPreferenceRow struct {
	Key, Label, Hint        string
	Site, Email             bool
	SiteLocked, EmailLocked bool
	Unavailable             bool
}

type notificationPreferenceGroup struct {
	Label string
	Rows  []notificationPreferenceRow
}

type notificationOption struct {
	Value, Label string
}

type notificationSegment struct {
	Key, Label, Current string
	Options             []notificationOption
}

type memberNotificationsView struct {
	SiteEnabled, EmailEnabled   bool
	Email, Notice               string
	EmailVerified, MailReady    bool
	SiteCount, EmailCount       int
	Groups                      []notificationPreferenceGroup
	QuietHours, BrowseSuppress  bool
	QuietStart, QuietEnd, Zone  string
	EmailFrequency, EmailDigest notificationSegment
	Saved                       bool
}

var notificationPreferenceGroups = []struct {
	Label string
	Rows  []notificationPreferenceRow
}{
	{Label: "互动", Rows: []notificationPreferenceRow{
		{Key: "reply_topic", Label: "有人回复我的帖子"},
		{Key: "reply_post", Label: "有人回复我的评论"},
		{Key: "mention", Label: "有人 @ 我"},
		{Key: "reaction", Label: "我的内容被点赞或打赏"},
		{Key: "repost", Label: "我的帖子被转发"},
	}},
	{Label: "关注与私信", Rows: []notificationPreferenceRow{
		{Key: "follower", Label: "新的关注者"},
		{Key: "message", Label: "新的私信"},
		{Key: "followed_topic", Label: "我关注的主题有新回复"},
		{Key: "followed_user", Label: "我关注的人发了新主题"},
		{Key: "bookmark", Label: "收藏的提醒到了", Hint: "在「我的收藏」里为主题设置提醒后生效"},
	}},
	{Label: "节点", Rows: []notificationPreferenceRow{
		{Key: "node_new_topic", Label: "已加入节点的新帖"},
		{Key: "node_hot_topic", Label: "已加入节点的热门帖", Hint: "主题在发布回复时首次达到 10 条公开回复"},
		{Key: "node_application", Label: "我的节点申请审核结果"},
		{Key: "node_moderation", Label: "待审核的节点创建申请", Hint: "仅超级管理员接收"},
	}},
	{Label: "交易与资产", Rows: []notificationPreferenceRow{
		{Key: "transaction", Label: "交易状态变化", Hint: "下单、付款、发货和纠纷"},
		{Key: "point_arrival", Label: "红包到账与抽奖中奖"},
	}},
	{Label: "等级与成就", Rows: []notificationPreferenceRow{
		{Key: "level_up", Label: "信任等级变化与获得徽章"},
	}},
	{Label: "账号安全", Rows: []notificationPreferenceRow{
		{Key: "security", Label: "安全提醒", Hint: "密码、两步验证和邮箱的变更", SiteLocked: true, EmailLocked: true},
	}},
}

func notificationKeyAvailable(key string) bool {
	return slices.Contains([]string{"reply_topic", "reply_post", "mention", "reaction", "follower", "message", "followed_topic", "point_arrival", "level_up", "security",
		"node_new_topic", "node_hot_topic", "node_application", "node_moderation"}, key)
}

func (app *web) memberNotifications(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	var email string
	var verified bool
	if err := app.store.pool.QueryRow(ctx, `SELECT COALESCE(email, ''), email_verified_at IS NOT NULL FROM users WHERE id = $1`, actor.ID).Scan(&email, &verified); err != nil {
		app.databaseError(w, r, err)
		return
	}
	mailer, err := app.activeMailer(ctx)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	site := currentSite(r)
	form := buildMemberNotificationsView(actor.Preferences, email, verified, mailer != nil && site.Origin != "", actor.IsAdmin)
	form.Zone = site.Time.Zone
	form.Saved = r.URL.Query().Get("saved") == "1"
	switch r.URL.Query().Get("test") {
	case "sent":
		form.Notice = "测试邮件已发送。"
	case "failed":
		form.Notice = "测试邮件发送失败，请稍后重试。"
	case "limited":
		form.Notice = "请间隔一分钟再发送测试邮件。"
	}
	data := view{Kind: "member-settings", Title: "通知 · 我的设置", User: actor}
	data.MemberSettings.Notifications = form
	app.renderMemberSettings(w, r, http.StatusOK, data, memberSettingsTab{Path: memberNotificationsPath, Label: "通知"})
}

func buildMemberNotificationsView(prefs memberPreferences, email string, verified, mailReady, admin bool) memberNotificationsView {
	form := memberNotificationsView{
		SiteEnabled:  boolPreference(prefs.NotificationSite, true),
		EmailEnabled: boolPreference(prefs.NotificationEmail, false),
		Email:        email, EmailVerified: verified, MailReady: mailReady && verified && email != "",
		QuietHours:     boolPreference(prefs.NotificationQuietHours, false),
		BrowseSuppress: boolPreference(prefs.NotificationBrowseSuppress, true),
		QuietStart:     notificationQuietTime(prefs.NotificationQuietStart, "22:00"),
		QuietEnd:       notificationQuietTime(prefs.NotificationQuietEnd, "08:00"),
		EmailFrequency: notificationSegment{Key: "email_frequency", Label: "邮件发送频率", Current: prefs.NotificationEmailFrequency,
			Options: []notificationOption{{"realtime", "实时"}, {"hourly", "每小时汇总"}, {"daily", "每天汇总"}}},
		EmailDigest: notificationSegment{Key: "email_digest", Label: "邮件精选摘要", Current: prefs.NotificationEmailDigest,
			Options: []notificationOption{{"weekly", "每周"}, {"daily", "每天"}, {"never", "不发送"}}},
	}
	if form.EmailFrequency.Current == "" || !containsNotificationOption(form.EmailFrequency.Options, form.EmailFrequency.Current) {
		form.EmailFrequency.Current = "realtime"
	}
	if form.EmailDigest.Current == "" || !containsNotificationOption(form.EmailDigest.Options, form.EmailDigest.Current) {
		form.EmailDigest.Current = "never"
	}
	for _, group := range notificationPreferenceGroups {
		copyGroup := notificationPreferenceGroup{Label: group.Label}
		for _, row := range group.Rows {
			if row.Key == "node_moderation" && !admin {
				continue
			}
			row.Site = notificationChannelValue(prefs, row.Key, "site", row.Key != "node_new_topic" && row.Key != "node_hot_topic")
			row.Email = notificationChannelValue(prefs, row.Key, "email", false)
			row.Unavailable = !notificationKeyAvailable(row.Key)
			row.Site = !row.Unavailable && (row.SiteLocked || row.Site)
			row.Email = !row.Unavailable && (row.EmailLocked || row.Email)
			copyGroup.Rows = append(copyGroup.Rows, row)
			if row.Site && (form.SiteEnabled || row.SiteLocked) {
				form.SiteCount++
			}
			if row.Email && form.MailReady && (form.EmailEnabled || row.EmailLocked) {
				form.EmailCount++
			}
		}
		form.Groups = append(form.Groups, copyGroup)
	}
	return form
}

func notificationQuietTime(value, fallback string) string {
	if _, err := time.Parse("15:04", value); err != nil || len(value) != 5 {
		return fallback
	}
	return value
}

func boolPreference(value *bool, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return *value
}

func notificationChannelValue(prefs memberPreferences, key, channel string, fallback bool) bool {
	entry := prefs.NotificationChannels[key]
	var value *bool
	switch channel {
	case "site":
		value = entry.Site
	case "email":
		value = entry.Email
	}
	return boolPreference(value, fallback)
}

func containsNotificationOption(options []notificationOption, value string) bool {
	return slices.ContainsFunc(options, func(option notificationOption) bool { return option.Value == value })
}

func (app *web) updateMemberNotifications(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	field, value := strings.TrimSpace(r.PostForm.Get("field")), strings.TrimSpace(r.PostForm.Get("value"))
	if field == "test_email" {
		app.testMemberNotificationMail(w, r, actor)
		return
	}
	if field == "quiet_schedule" {
		start := notificationQuietTime(r.PostForm.Get("start"), "")
		end := notificationQuietTime(r.PostForm.Get("end"), "")
		if start == "" || end == "" || start == end {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if err := app.store.saveMemberNotificationPreference(r.Context(), actor.ID, nil, map[string]string{
			"notification_quiet_start": start, "notification_quiet_end": end,
		}); err != nil {
			app.contentError(w, r, err)
			return
		}
		seeOther(w, r, memberNotificationsPath+"?saved=1")
		return
	}
	if field == "reset" {
		if value != "" && value != "true" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
		if err := app.store.resetMemberNotificationPreferences(r.Context(), actor.ID); err != nil {
			app.contentError(w, r, err)
			return
		}
		seeOther(w, r, memberNotificationsPath+"?saved=1")
		return
	}
	path, input, ok := notificationPreferenceInput(field, value)
	if !ok || len(path) == 3 && path[1] == "node_moderation" && !actor.IsAdmin {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if notificationFieldIsBoolean(field) && value != "true" && value != "false" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	if field == "email_enabled" && value == "true" {
		var email string
		var verified bool
		if err := app.store.pool.QueryRow(r.Context(), `SELECT COALESCE(email, ''), email_verified_at IS NOT NULL FROM users WHERE id = $1`, actor.ID).Scan(&email, &verified); err != nil {
			app.databaseError(w, r, err)
			return
		}
		mailer, err := app.activeMailer(r.Context())
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if !mail.ValidMailbox(email) || !verified || mailer == nil || currentSite(r).Origin == "" {
			app.problem(w, r, http.StatusBadRequest)
			return
		}
	}
	if err := app.store.saveMemberNotificationPreference(r.Context(), actor.ID, path, input); err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	seeOther(w, r, memberNotificationsPath+"?saved=1")
}

func notificationFieldIsBoolean(field string) bool {
	switch field {
	case "site_enabled", "email_enabled", "quiet_hours", "browse_suppress":
		return true
	}
	return strings.HasPrefix(field, "channel_")
}

func notificationPreferenceInput(field, value string) ([]string, any, bool) {
	if field == "site_enabled" {
		return []string{"notification_site"}, value == "true", true
	}
	if field == "email_enabled" {
		return []string{"notification_email"}, value == "true", true
	}
	if field == "quiet_hours" {
		return []string{"notification_quiet_hours"}, value == "true", true
	}
	if field == "browse_suppress" {
		return []string{"notification_browse_suppress"}, value == "true", true
	}
	if field == "email_frequency" {
		if !slices.Contains([]string{"realtime", "hourly", "daily"}, value) {
			return nil, nil, false
		}
		return []string{"notification_email_frequency"}, value, true
	}
	if field == "email_digest" {
		if !slices.Contains([]string{"weekly", "daily", "never"}, value) {
			return nil, nil, false
		}
		return []string{"notification_email_digest"}, value, true
	}
	if !strings.HasPrefix(field, "channel_") {
		return nil, nil, false
	}
	parts := strings.Split(field, "_")
	if len(parts) < 3 {
		return nil, nil, false
	}
	channel := parts[len(parts)-1]
	key := strings.TrimPrefix(strings.TrimSuffix(field, "_"+channel), "channel_")
	if (channel != "site" && channel != "email") || key == "security" || !notificationKeyAvailable(key) {
		return nil, nil, false
	}
	return []string{"notification_channels", key, channel}, value == "true", true
}

func (s store) saveMemberNotificationPreference(ctx context.Context, actorID int64, path []string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE users SET member_preferences = CASE
			WHEN cardinality(COALESCE($2::text[], '{}')) = 0 THEN member_preferences || $3::jsonb
			WHEN cardinality($2::text[]) = 1 THEN jsonb_set(member_preferences, $2::text[], $3::jsonb)
			ELSE jsonb_set(member_preferences, '{notification_channels}',
				COALESCE(member_preferences->'notification_channels', '{}') || jsonb_build_object(($2::text[])[2],
				COALESCE(member_preferences #> ARRAY['notification_channels', ($2::text[])[2]], '{}') || jsonb_build_object(($2::text[])[3], $3::jsonb))) END
			WHERE id = $1 AND account_closed_at IS NULL AND (suspended_until > now()) IS NOT TRUE`, actorID, path, encoded)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return errTrustPermission
		}
		if len(path) == 1 && path[0] == "notification_email" {
			if _, err := tx.Exec(ctx, `INSERT INTO member_notification_mail_state (user_id, enabled_at)
				VALUES ($1, CASE WHEN $2::boolean THEN clock_timestamp() END)
				ON CONFLICT (user_id) DO UPDATE SET enabled_at = CASE WHEN $2::boolean THEN
					COALESCE(member_notification_mail_state.enabled_at, EXCLUDED.enabled_at) END`, actorID, value); err != nil {
				return err
			}
		}
		return recordForumEvent(ctx, tx, "member_preferences_updated", 0, 0, 0, actorID)
	})
}

func (s store) resetMemberNotificationPreferences(ctx context.Context, actorID int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		result, err := tx.Exec(ctx, `UPDATE users SET member_preferences = member_preferences
			- 'notification_site' - 'notification_email' - 'notification_channels' - 'notification_quiet_hours'
			- 'notification_quiet_start' - 'notification_quiet_end'
			- 'notification_browse_suppress' - 'notification_email_frequency' - 'notification_email_digest'
			- 'notification_official_email' - 'notification_telegram_preview'
			WHERE id = $1 AND account_closed_at IS NULL AND (suspended_until > now()) IS NOT TRUE`, actorID)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return errTrustPermission
		}
		if _, err := tx.Exec(ctx, `UPDATE member_notification_mail_state SET enabled_at = NULL, last_batch_at = NULL, last_digest_at = NULL WHERE user_id = $1`, actorID); err != nil {
			return err
		}
		return recordForumEvent(ctx, tx, "member_preferences_updated", 0, 0, 0, actorID)
	})
}

func (app *web) testMemberNotificationMail(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	ctx := r.Context()
	var email string
	var verified bool
	if err := app.store.pool.QueryRow(ctx, `SELECT COALESCE(email, ''), email_verified_at IS NOT NULL FROM users WHERE id = $1`, actor.ID).Scan(&email, &verified); err != nil {
		app.databaseError(w, r, err)
		return
	}
	mailer, err := app.activeMailer(ctx)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if !verified || !mail.ValidMailbox(email) || mailer == nil || currentSite(r).Origin == "" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	result, err := app.store.pool.Exec(ctx, `INSERT INTO member_notification_mail_state (user_id, last_test_at) VALUES ($1, now())
		ON CONFLICT (user_id) DO UPDATE SET last_test_at = EXCLUDED.last_test_at
		WHERE member_notification_mail_state.last_test_at IS NULL OR member_notification_mail_state.last_test_at <= now() - interval '1 minute'`, actor.ID)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	status := "limited"
	if result.RowsAffected() > 0 {
		status = "sent"
		if err := mailer.Send(ctx, email, mail.Message{Subject: "论坛通知测试", Text: "这封测试邮件由 " + currentSite(r).Name + " 发出。"}); err != nil {
			status = "failed"
		}
	}
	seeOther(w, r, memberNotificationsPath+"?test="+status)
}
