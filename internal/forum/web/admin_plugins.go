package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/plugins"
	"nextbuf/internal/plugins/invite"
	"nextbuf/internal/plugins/oauth"
	"nextbuf/internal/plugins/pay"
)

type builtinPlugin struct {
	Directory, Name, Description, Icon, Path string
	Enabled                                  bool
	Detail                                   string
	Requirements                             []pluginRequirement
	ToggleColumn                             string
}

type pluginRequirement struct {
	Label, URL string
}

const (
	pluginEnabled  = "enabled"
	pluginDisabled = "disabled"
	pluginBlocked  = "blocked"
	pluginImported = "imported"
)

func (plugin builtinPlugin) State() string {
	if !plugin.Enabled {
		return pluginDisabled
	}
	if len(plugin.Requirements) > 0 {
		return pluginBlocked
	}
	return pluginEnabled
}

func builtinPlugins(site siteSettings) []builtinPlugin {
	var pointsRequired, issuerRequired, payRequired []pluginRequirement
	if !site.Points.Enabled {
		pointSettings := pluginRequirement{"请开启积分系统", adminPointsPath}
		pointsRequired = []pluginRequirement{pointSettings}
		payRequired = append(payRequired, pointSettings)
	}
	if !oauth.ValidIssuer(site.Origin) {
		siteSettings := pluginRequirement{"请配置有效的网站域名", adminSiteSettingsPath + "#site-origin"}
		issuerRequired = []pluginRequirement{siteSettings}
		payRequired = append(payRequired, siteSettings)
	}
	var inviteDetail string
	if site.Invite.PluginEnabled {
		inviteDetail = map[string]string{
			invite.Off: "注册不使用邀请码", invite.Optional: "注册时选填邀请码", invite.Required: "注册时必须填写邀请码",
		}[site.Invite.RegistrationMode()]
	}
	var enhancements []string
	for _, feature := range []struct {
		enabled bool
		name    string
	}{
		{site.PostEnhance.Poll, "投票"}, {site.PostEnhance.Bounty, "悬赏"},
		{site.PostEnhance.Lottery, "抽奖"}, {site.PostEnhance.Redpacket, "红包"},
	} {
		if feature.enabled {
			enhancements = append(enhancements, feature.name)
		}
	}
	enhanceDetail := ""
	if site.PostEnhanceEnabled {
		enhanceDetail = strings.Join(enhancements, "、")
		if enhanceDetail == "" {
			enhanceDetail = "尚未开启子功能"
		}
	}
	return []builtinPlugin{
		{Directory: "checkin", Name: "每日签到", Description: "每日签到、月度日历、排行榜与积分奖励。", Icon: "checkbox", Path: adminCheckInPath, Enabled: site.CheckIn.Enabled, ToggleColumn: "checkin_settings"},
		{Directory: "markdown", Name: "Markdown 编辑器", Description: "为发帖、回帖和编辑提供 Markdown 工具栏与预览。", Icon: "edit", Path: adminMarkdownPath, Enabled: site.Markdown.Enabled, ToggleColumn: "markdown_settings"},
		{Directory: "blackhouse", Name: "小黑屋", Description: "管理禁言与停权记录，按设置公开公示。", Icon: "user-off", Path: adminBlackhousePath, Enabled: site.Blackhouse.Enabled, ToggleColumn: "blackhouse_settings"},
		{Directory: "onlineusers", Name: "在线用户", Description: "在社区统计中显示公开在线状态的活跃会员。", Icon: "activity", Path: adminOnlineUsersPath, Enabled: site.OnlineUsers.Enabled, ToggleColumn: "online_users_settings"},
		{Directory: "invite", Name: "用户邀请", Description: "管理邀请码、注册验证与邀请奖励。", Icon: "user-plus", Path: adminInvitePath, Enabled: site.Invite.PluginEnabled, Detail: inviteDetail, ToggleColumn: "invite_settings"},
		{Directory: "ai-agents", Name: "AI 虚拟会员", Description: "按专业领域分配问题，试答历史帖子，审核或自动发表回复。", Icon: "sparkles", Path: adminAIAgentsPath, Enabled: site.AIAgents.Enabled, ToggleColumn: "ai_agents_settings"},
		{Directory: "usercard", Name: "用户卡片", Description: "在前台会员入口展示资料卡片。", Icon: "user", Path: adminUserCardPath, Enabled: site.UserCardEnabled, ToggleColumn: "user_card_enabled"},
		{Directory: "verify", Name: "身份认证", Description: "审核会员认证申请，在前台显示认证标识。", Icon: "certificate", Path: adminVerifyPath, Enabled: site.Verification.Enabled, ToggleColumn: "verification_settings"},
		{Directory: "tip", Name: "帖子打赏", Description: "用积分打赏主题或回复，支持快捷金额与抽成。", Icon: "heart", Path: adminTipPath, Enabled: site.Tip.Enabled, Requirements: pointsRequired, ToggleColumn: "tip_settings"},
		{Directory: "postenhance", Name: "发帖增强", Description: "为主题添加投票、悬赏、抽奖与红包。", Icon: "sparkles", Path: adminPostEnhancePath, Enabled: site.PostEnhanceEnabled, Detail: enhanceDetail, ToggleColumn: "post_enhance_enabled"},
		{Directory: "shop", Name: "积分商城", Description: "管理商品、会员道具与主题推广。", Icon: "box", Path: adminShopPath, Enabled: site.Shop.Enabled, Requirements: pointsRequired, ToggleColumn: "shop_settings"},
		{Directory: "oauth", Name: "开放登录", Description: "管理 OAuth / OpenID Connect 应用接入与审核。", Icon: "link", Path: adminOAuthPath, Enabled: site.OAuthEnabled, Requirements: issuerRequired, ToggleColumn: "oauth_enabled"},
		{Directory: "ads", Name: "广告推广", Description: "管理广告位、投放价格、审核排期与合作伙伴。", Icon: "chart-bar", Path: adminAdsPath, Enabled: site.Ads.Enabled, ToggleColumn: "ads_settings"},
		{Directory: "pay", Name: "开放支付", Description: "管理商户审核、积分结算与订单通知。", Icon: "chart-bar", Path: adminPayPath, Enabled: site.Pay.Enabled, Requirements: payRequired, ToggleColumn: "epay_settings"},
	}
}

type adminPluginsView struct {
	Builtins                                 []builtinPlugin
	Versions                                 []plugins.Version
	BuiltinCount, EnabledCount, VersionCount int
	Query, State, Notice, Error              string
}

func pluginFilter(values url.Values) (query, state string) {
	query = strings.TrimSpace(values.Get("q"))
	if runes := []rune(query); len(runes) > 100 {
		query = string(runes[:100])
	}
	switch values.Get("state") {
	case pluginEnabled, pluginDisabled, pluginBlocked, pluginImported:
		state = values.Get("state")
	}
	return query, state
}

func filterPlugins(builtins []builtinPlugin, versions []plugins.Version, values url.Values) adminPluginsView {
	query, state := pluginFilter(values)
	needle := strings.ToLower(query)
	data := adminPluginsView{Query: query, State: state, BuiltinCount: len(builtins), VersionCount: len(versions)}
	for _, plugin := range builtins {
		if plugin.State() == pluginEnabled {
			data.EnabledCount++
		}
		if (state == "" || state == plugin.State()) && strings.Contains(strings.ToLower(plugin.Directory+" "+plugin.Name+" "+plugin.Description+" NextBuf"), needle) {
			data.Builtins = append(data.Builtins, plugin)
		}
	}
	if state == "" || state == pluginImported {
		for _, version := range versions {
			manifest := version.Manifest
			if strings.Contains(strings.ToLower(manifest.ID+" "+manifest.Name+" "+manifest.Author+" "+manifest.Description+" "+manifest.Version), needle) {
				data.Versions = append(data.Versions, version)
			}
		}
	}
	return data
}

func (app *web) adminPlugins(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	notices := map[string]string{
		"imported": "插件包已导入。",
		"existing": "该插件版本已导入。",
		"enabled":  "插件已启用。",
		"disabled": "插件已停用。",
	}
	params := r.URL.Query()
	app.renderPluginAdmin(w, r, actor, http.StatusOK, params, notices[params.Get("notice")], "")
}

func (app *web) renderPluginAdmin(w http.ResponseWriter, r *http.Request, actor sessionUser, status int, filters url.Values, notice, issue string) {
	versions, err := app.plugins.List(r.Context())
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	data := filterPlugins(builtinPlugins(currentSite(r)), versions, filters)
	data.Notice, data.Error = notice, issue
	app.render(w, r, status, view{Kind: "admin-plugins", Title: "插件管理", AdminPage: true, User: actor, AdminPlugins: data})
}

func (app *web) toggleBuiltinPlugin(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	directory, action := r.PostForm.Get("plugin"), r.PostForm.Get("action")
	if action != pluginEnabled && action != pluginDisabled {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	for _, plugin := range builtinPlugins(currentSite(r)) {
		if directory != plugin.Directory || plugin.ToggleColumn == "" {
			continue
		}
		if err := app.saveBuiltinPluginState(r, actor.ID, plugin, action == pluginEnabled); err != nil {
			if errors.Is(err, oauth.ErrIssuer) || errors.Is(err, pay.ErrConfiguration) {
				app.renderPluginAdmin(w, r, actor, http.StatusUnprocessableEntity, r.PostForm, "", err.Error())
				return
			}
			app.databaseError(w, r, err)
			return
		}
		query, state := pluginFilter(r.PostForm)
		params := url.Values{"notice": {action}}
		if query != "" {
			params.Set("q", query)
		}
		if state != "" {
			params.Set("state", state)
		}
		seeOther(w, r, adminPluginsPath+"?"+params.Encode())
		return
	}
	app.problem(w, r, http.StatusBadRequest)
}

func (app *web) saveBuiltinPluginState(r *http.Request, actorID int64, plugin builtinPlugin, enabled bool) error {
	ctx := r.Context()
	column := pgx.Identifier{plugin.ToggleColumn}.Sanitize()
	current, updated := column+" @> '{\"enabled\":true}'", column+" || jsonb_build_object('enabled', $1::boolean)"
	if plugin.ToggleColumn == "user_card_enabled" || plugin.ToggleColumn == "post_enhance_enabled" {
		current, updated = column, "$1::boolean"
	}
	return pgx.BeginFunc(ctx, app.store.pool, func(tx pgx.Tx) error {
		if plugin.ToggleColumn == "oauth_enabled" {
			changed, err := oauth.SetEnabled(ctx, tx, enabled)
			if err != nil || !changed {
				return err
			}
		} else {
			result, err := tx.Exec(ctx, `UPDATE site_settings SET `+column+` = `+updated+` WHERE singleton AND (`+current+`) <> $1`, enabled)
			if err != nil || result.RowsAffected() == 0 {
				return err
			}
			if enabled && plugin.ToggleColumn == "epay_settings" {
				if err := pay.CheckEnableRequirements(ctx, tx); err != nil {
					return err
				}
			}
		}
		event := "forum_plugin_disabled"
		if enabled {
			event = "forum_plugin_enabled"
		}
		_, err := tx.Exec(ctx, `INSERT INTO forum_events (event_type, node_id, topic_id, post_id, actor_id, forum_plugin_id)
			VALUES ($1, 0, 0, 0, $2, $3)`, event, actorID, plugin.Directory)
		return err
	})
}

func (app *web) importPlugin(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	bundle, err := uploadedPlugin(w, r)
	if err != nil {
		app.renderPluginAdmin(w, r, actor, http.StatusUnprocessableEntity, r.URL.Query(), "", err.Error())
		return
	}
	imported, err := app.plugins.Import(r.Context(), bundle, actor.ID)
	if errors.Is(err, plugins.ErrVersionConflict) {
		app.renderPluginAdmin(w, r, actor, http.StatusConflict, r.URL.Query(), "", err.Error())
		return
	}
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	notice := "existing"
	if imported {
		notice = "imported"
	}
	seeOther(w, r, adminPluginsPath+"?notice="+notice)
}

func uploadedPlugin(w http.ResponseWriter, r *http.Request) (*plugins.Bundle, error) {
	r.Body = http.MaxBytesReader(w, r.Body, plugins.MaxZIPSize+(8<<10))
	if err := r.ParseMultipartForm(plugins.MaxZIPSize); err != nil {
		return nil, errors.New("请选择一个 4 MiB 以内的 ZIP 插件包。")
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["package"]
	if len(files) != 1 || !strings.EqualFold(filepath.Ext(files[0].Filename), ".zip") || files[0].Size > plugins.MaxZIPSize {
		return nil, errors.New("请选择一个 4 MiB 以内的 ZIP 插件包。")
	}
	file, err := files[0].Open()
	if err != nil {
		return nil, errors.New("无法打开插件包。")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, plugins.MaxZIPSize+1))
	if err != nil {
		return nil, errors.New("无法读取插件包。")
	}
	return plugins.ReadZIP(raw)
}
