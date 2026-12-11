package web

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/ads"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/checkin"
	"nextbuf/internal/plugins/invite"
	"nextbuf/internal/plugins/markdown"
	"nextbuf/internal/plugins/oauth"
	"nextbuf/internal/plugins/onlineusers"
	"nextbuf/internal/plugins/pay"
	"nextbuf/internal/plugins/postenhance"
	"nextbuf/internal/plugins/shop"
	"nextbuf/internal/plugins/tip"
	"nextbuf/internal/plugins/usercard"
	"nextbuf/internal/plugins/verify"
)

const (
	siteCodePath       = "/site/custom-code"
	defaultAvatarShape = "circle"
)

type siteSettings struct {
	Name, LogoURL, FaviconURL, Origin   string
	DefaultTheme, FeedMode, AvatarShape string
	DefaultReplyLayout                  string
	Appearance                          forumTheme
	NodesExpanded                       bool
	HasProfileCover                     bool
	ICPNumber, PoliceNumber, Copyright  string
	CommunitySummary                    string
	CommunityPublished                  [communityDocumentCount]bool
	TrustLevelPrefix                    string
	CustomCode, MaintenanceMessage      string
	Open                                bool
	RegistrationOpen                    bool
	HasCustomCode                       bool
	SEO                                 seoSettings
	Links                               linkSettings
	Points                              points.Settings
	CheckIn                             checkin.Settings
	Markdown                            markdown.Settings
	Blackhouse                          blackhouse.Settings
	OnlineUsers                         onlineusers.Settings
	Invite                              invite.Settings
	UserCardEnabled                     bool
	UserCard                            usercard.Settings
	Verification                        verify.Settings
	Tip                                 tip.Settings
	PostEnhanceEnabled                  bool
	PostEnhance                         postenhance.Settings
	Shop                                shop.Settings
	Ads                                 ads.Settings
	AIAgents                            aiagents.Settings
	OAuthEnabled, OAuthEmail            bool
	OAuthApplications                   oauth.ApplicationSettings
	Pay                                 pay.Settings
	Time                                timeSettings
	Uploads                             uploadSettings
	Watermark                           media.WatermarkSettings
	Search                              searchSettings
	Security                            securitySettings
	Posting                             postingSettings
	BlockedIPs                          []netip.Prefix
	AdminEntryVersion                   int64
	PublicPageRevision                  string
}

type siteSettingsForm struct {
	Values            siteSettings
	Errors            map[string]string
	Saved, CoverSaved bool
	CoverError        string
}

type siteSettingsContextKey struct{}

func currentSite(r *http.Request) siteSettings {
	if settings, ok := r.Context().Value(siteSettingsContextKey{}).(siteSettings); ok {
		return settings
	}
	return siteSettings{Name: "NextBuf", DefaultTheme: "light", FeedMode: "pages", AvatarShape: defaultAvatarShape, DefaultReplyLayout: "nested", NodesExpanded: true,
		Open: true, RegistrationOpen: true, Time: defaultTimeSettings(), Uploads: defaultUploadSettings(), Watermark: media.DefaultWatermarkSettings(),
		Search: defaultSearchSettings(), Security: defaultSecuritySettings(), Posting: defaultPostingSettings()}
}

func (s store) siteSettings(ctx context.Context, includeCode, includeRobots bool) (siteSettings, error) {
	var settings siteSettings
	err := s.pool.QueryRow(ctx, `SELECT site_settings.name, logo_url, favicon_url, site_origin, default_theme, feed_mode,
		avatar_shape, default_reply_layout, nodes_expanded, icp_number, police_number, copyright, CASE WHEN $1 THEN custom_code ELSE '' END,
		site_open, maintenance_message, custom_code <> '', seo_title, seo_keywords, seo_description,
		seo_separator, sitemap_enabled, CASE WHEN $2 THEN robots_rules ELSE '' END, link_settings,
		(registration_settings->>'open')::boolean, point_settings, time_settings, upload_settings, watermark_settings, search_settings,
		security_settings, blocked_ips, admin_entry_version, topic_min_length, reply_min_length, title_min_length,
		forum_theme_id, forum_theme_version, COALESCE(ft.stylesheet_hash, ''), COALESCE(ft.bundle_hash, ''), checkin_settings,
		markdown_settings, blackhouse_settings, online_users_settings, invite_settings, user_card_enabled, verification_settings, tip_settings, post_enhance_enabled, post_enhance_settings, shop_settings, oauth_enabled, oauth_email_enabled, epay_settings,
		profile_cover IS NOT NULL, oauth_application_settings, user_card_settings, community_summary,
		community_guidelines <> '', community_faq <> '', community_terms <> '', community_privacy <> '', ads_settings, ai_agents_settings, trust_level_prefix,
		(SELECT revision::text FROM public_page_revision WHERE singleton)
		FROM site_settings JOIN forum_themes ft ON (ft.id, ft.version) = (forum_theme_id, forum_theme_version)
		WHERE singleton`, includeCode, includeRobots).
		Scan(&settings.Name, &settings.LogoURL, &settings.FaviconURL, &settings.Origin, &settings.DefaultTheme,
			&settings.FeedMode, &settings.AvatarShape, &settings.DefaultReplyLayout, &settings.NodesExpanded, &settings.ICPNumber, &settings.PoliceNumber, &settings.Copyright,
			&settings.CustomCode, &settings.Open, &settings.MaintenanceMessage, &settings.HasCustomCode,
			&settings.SEO.Title, &settings.SEO.Keywords, &settings.SEO.Description, &settings.SEO.Separator,
			&settings.SEO.SitemapEnabled, &settings.SEO.RobotsRules, &settings.Links, &settings.RegistrationOpen,
			&settings.Points, &settings.Time, &settings.Uploads, &settings.Watermark, &settings.Search,
			&settings.Security, &settings.BlockedIPs, &settings.AdminEntryVersion, &settings.Posting.TopicMinLength,
			&settings.Posting.ReplyMinLength, &settings.Posting.TitleMinLength, &settings.Appearance.ID,
			&settings.Appearance.Version, &settings.Appearance.Hash, &settings.Appearance.BundleHash, &settings.CheckIn,
			&settings.Markdown, &settings.Blackhouse, &settings.OnlineUsers, &settings.Invite, &settings.UserCardEnabled, &settings.Verification, &settings.Tip, &settings.PostEnhanceEnabled, &settings.PostEnhance, &settings.Shop, &settings.OAuthEnabled, &settings.OAuthEmail, &settings.Pay, &settings.HasProfileCover, &settings.OAuthApplications, &settings.UserCard,
			&settings.CommunitySummary, &settings.CommunityPublished[guidelinesDocument], &settings.CommunityPublished[faqDocument],
			&settings.CommunityPublished[termsDocument], &settings.CommunityPublished[privacyDocument], &settings.Ads, &settings.AIAgents, &settings.TrustLevelPrefix, &settings.PublicPageRevision)
	settings.UserCard.SetDefaults()
	if settings.Uploads.Naming == "date-uuid" {
		settings.Uploads.Naming = "datetime-random"
	}
	return settings, err
}

func (s store) saveSiteSettings(ctx context.Context, settings siteSettings, logo, favicon []byte) (string, error) {
	var issue string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var origin, captcha string
		var verifyRegistration, hasLogo, hasFavicon bool
		if err := tx.QueryRow(ctx, `SELECT site_origin, security_settings->>'captcha',
			registration_settings @> '{"open": true, "verify": true}'::jsonb,
			logo_png IS NOT NULL, favicon_png IS NOT NULL
			FROM site_settings WHERE singleton FOR NO KEY UPDATE`).Scan(&origin, &captcha, &verifyRegistration, &hasLogo, &hasFavicon); err != nil {
			return err
		}
		switch {
		case settings.Origin == "" && verifyRegistration:
			issue = "公开注册正在使用邮箱验证，请填写网站域名。"
		case captcha != "off" && !strings.EqualFold(originHostname(origin), originHostname(settings.Origin)):
			issue = "请先在安全设置中关闭 Turnstile，再更换域名。新域名加入 Cloudflare 小组件后即可重新开启。"
		case settings.LogoURL == siteLogoPath && logo == nil && !hasLogo:
			issue = "站点 Logo 图片已被移除，请重新上传或清空图片地址。"
		case settings.FaviconURL == siteFaviconPath && favicon == nil && !hasFavicon:
			issue = "Favicon 图片已被移除，请重新上传或清空图片地址。"
		}
		if issue != "" {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE site_settings SET name = $1, logo_url = $2, favicon_url = $3,
			site_origin = $4, default_theme = $5, feed_mode = $6, nodes_expanded = $7,
			icp_number = $8, police_number = $9, copyright = $10, custom_code = $11, site_open = $12,
			maintenance_message = $13,
			logo_png = CASE WHEN $2 = $16 THEN COALESCE($14, logo_png) END,
			favicon_png = CASE WHEN $3 = $17 THEN COALESCE($15, favicon_png) END,
			avatar_shape = COALESCE(NULLIF($18, ''), avatar_shape),
			default_reply_layout = COALESCE(NULLIF($19, ''), default_reply_layout)
			WHERE singleton`, settings.Name, settings.LogoURL, settings.FaviconURL,
			settings.Origin, settings.DefaultTheme, settings.FeedMode, settings.NodesExpanded, settings.ICPNumber,
			settings.PoliceNumber, settings.Copyright, settings.CustomCode, settings.Open, settings.MaintenanceMessage,
			logo, favicon, siteLogoPath, siteFaviconPath, settings.AvatarShape, settings.DefaultReplyLayout)
		return err
	})
	return issue, err
}

func originHostname(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (app *web) adminSiteSettings(w http.ResponseWriter, r *http.Request, actor sessionUser) {
	data := view{Kind: "admin-site-settings", Title: "站点设置", User: actor, AdminPage: true}
	data.SettingsForm.Values = currentSite(r)
	if r.Method != http.MethodPost {
		data.SettingsForm.Saved = r.URL.Query().Get("saved") == "1"
		data.SettingsForm.CoverSaved = r.URL.Query().Get("cover_saved") == "1"
		app.render(w, r, http.StatusOK, data)
		return
	}
	if !parseSettingsImageForm(w, r, 256<<10, 2) {
		data.SettingsForm.Errors = map[string]string{"form": "无法读取设置，请检查表单大小后重试。"}
		app.render(w, r, http.StatusBadRequest, data)
		return
	}
	settings, issues := readSiteSettings(r.PostForm)
	logo, err := settingsPNG(r, "logo_file")
	if err != nil {
		issues["logo_url"] = err.Error()
	}
	favicon, err := settingsPNG(r, "favicon_file")
	if err != nil {
		issues["favicon_url"] = err.Error()
	}
	data.SettingsForm = siteSettingsForm{Values: settings, Errors: issues}
	if !r.PostForm.Has("avatar_shape") {
		data.SettingsForm.Values.AvatarShape = currentSite(r).AvatarShape
	}
	if !r.PostForm.Has("default_reply_layout") {
		data.SettingsForm.Values.DefaultReplyLayout = currentSite(r).DefaultReplyLayout
	}
	data.SettingsForm.Values.HasProfileCover = currentSite(r).HasProfileCover
	if len(issues) != 0 {
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	if logo != nil {
		settings.LogoURL = siteLogoPath
	}
	if favicon != nil {
		settings.FaviconURL = siteFaviconPath
	}
	issue, err := app.store.saveSiteSettings(r.Context(), settings, logo, favicon)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if issue != "" {
		issues["site_origin"] = issue
		app.render(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	seeOther(w, r, adminSiteSettingsPath+"?saved=1")
}

func readSiteSettings(form url.Values) (siteSettings, map[string]string) {
	issues := make(map[string]string)
	text := func(field string, limit int, multiline bool) string {
		value := strings.TrimSpace(form.Get(field))
		if !utf8.ValidString(value) || utf8.RuneCountInString(value) > limit || strings.ContainsFunc(value, func(c rune) bool {
			return unicode.IsControl(c) && !(multiline && (c == '\n' || c == '\r' || c == '\t'))
		}) {
			issues[field] = "请输入最多 " + strconv.Itoa(limit) + " 个字符的有效内容。"
		}
		return value
	}
	choice := func(field, first, second string) string {
		value := form.Get(field)
		if value != first && value != second {
			issues[field] = "请选择一个有效选项。"
		}
		return value
	}
	settings := siteSettings{
		Name: text("site_name", 60, false), LogoURL: text("logo_url", 2048, false), FaviconURL: text("favicon_url", 2048, false),
		Origin: text("site_origin", 253, false), DefaultTheme: choice("default_theme", "light", "dark"),
		FeedMode: choice("feed_mode", "pages", "scroll"), NodesExpanded: choice("nodes_expanded", "expanded", "collapsed") == "expanded",
		ICPNumber: text("icp_number", 80, false), PoliceNumber: text("police_number", 80, false), Copyright: text("copyright", 200, false),
		CustomCode: text("custom_code", 20000, true), Open: choice("site_open", "open", "closed") == "open",
		MaintenanceMessage: text("maintenance_message", 500, true),
	}
	// Older forms may omit settings added after they were opened.
	if form.Has("avatar_shape") {
		settings.AvatarShape = choice("avatar_shape", defaultAvatarShape, "square")
	}
	if form.Has("default_reply_layout") {
		settings.DefaultReplyLayout = choice("default_reply_layout", "nested", "flat")
	}
	if settings.Name == "" {
		issues["site_name"] = "请输入社区名称。"
	}
	for field, value := range map[string]*string{"logo_url": &settings.LogoURL, "favicon_url": &settings.FaviconURL} {
		if *value != "" && issues[field] == "" {
			if normalized, ok := siteImageURL(*value); ok {
				*value = normalized
			} else {
				issues[field] = "请输入以 / 开头的站内路径，或完整的 HTTPS 图片地址。"
			}
		}
	}
	if settings.Origin != "" && issues["site_origin"] == "" {
		if origin, ok := siteOrigin(settings.Origin); ok {
			settings.Origin = origin
		} else {
			issues["site_origin"] = "请输入域名或 HTTP(S) 站点地址。国际化域名请用 Punycode。"
		}
	}
	return settings, issues
}

var siteHostPattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

func siteWebURL(value string) *url.URL {
	u, err := url.Parse(value)
	if err != nil || u.Opaque != "" || u.User != nil || strings.ContainsAny(value, "\\#") {
		return nil
	}
	if u.Host != "" {
		if !siteHostPattern.MatchString(u.Hostname()) || strings.HasSuffix(u.Host, ":") {
			return nil
		}
		if port := u.Port(); port != "" {
			if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
				return nil
			}
		}
		u.Host = strings.ToLower(u.Host)
	}
	return u
}

func siteOrigin(value string) (string, bool) {
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	u := siteWebURL(value)
	if u == nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || u.RawQuery != "" || u.ForceQuery {
		return "", false
	}
	return u.Scheme + "://" + u.Host, true
}

func siteImageURL(value string) (string, bool) {
	u := siteWebURL(value)
	if u == nil {
		return "", false
	}
	if u.Scheme == "https" && u.Host != "" {
		return u.String(), true
	}
	if u.Scheme == "" && u.Host == "" && strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//") {
		return u.RequestURI(), true
	}
	return "", false
}

func (settings siteSettings) imageSources() string {
	var sources string
	for _, value := range []string{settings.LogoURL, settings.FaviconURL} {
		if u := siteWebURL(value); u != nil && u.Scheme == "https" && u.Host != "" {
			sources += " https://" + u.Host
		}
	}
	return sources
}

func (app *web) withSiteSettings(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/assets/") && !strings.HasPrefix(r.URL.Path, media.UploadURLPrefix) &&
			!strings.HasPrefix(r.URL.Path, topics.NodeLogoURLPrefix) && !strings.HasPrefix(r.URL.Path, memberProfileCoverAssets) &&
			r.URL.Path != siteLogoPath && r.URL.Path != siteFaviconPath && r.URL.Path != siteProfileCoverAsset {
			next.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		ip := app.clientIP(r)
		includeCode := r.URL.Path == adminSiteSettingsPath || r.URL.Path == adminProfileCoverPath || r.URL.Path == siteCodePath
		includeRobots := r.URL.Path == adminSEOSettingsPath || r.URL.Path == robotsPath
		settings, err := app.store.siteSettings(ctx, includeCode, includeRobots)
		cancel()
		if errors.Is(err, pgx.ErrNoRows) {
			if r.URL.Path == "/setup" {
				next.ServeHTTP(w, r)
			} else {
				seeOther(w, r, "/setup")
			}
			return
		}
		if err != nil {
			app.databaseError(w, r, err)
			return
		}
		if slices.ContainsFunc(settings.BlockedIPs, func(prefix netip.Prefix) bool { return prefix.Contains(ip) }) {
			denyBlockedIP(w)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), siteSettingsContextKey{}, settings))
		if r.URL.Path == "/setup" {
			seeOther(w, r, "/")
			return
		}
		if !settings.Open && !maintenanceRoute(r.URL.Path) {
			message := settings.MaintenanceMessage
			if message == "" {
				message = "社区正在维护中，请稍后再访问。"
			}
			app.render(w, r, http.StatusServiceUnavailable, view{Kind: "maintenance", Title: "站点维护中", Description: message})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func denyBlockedIP(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "当前 IP 地址无法访问本站。", http.StatusForbidden)
}

func maintenanceRoute(path string) bool {
	path, _, _ = strings.Cut(path, "?")
	switch path {
	case adminPHPMigrationPath:
		return true
	case forgotPasswordPath, resetPasswordPath:
		return true
	case siteLogoPath, siteFaviconPath, siteProfileCoverAsset, watermarkPreview:
		return true
	case adminPath, adminSiteSettingsPath, adminCommunityPagesPath, adminProfileCoverPath, adminSEOSettingsPath, adminLinkSettingsPath, adminTrustPath, adminRegistrationPath, adminPointsPath, adminTimePath, adminUploadPath, adminWatermarkPath, adminSearchPath, adminMailPath, adminMailPath + "/test", adminMailPreviewPath, adminSecurityPath, adminEntryPath, adminTOTPPath, adminReviewPath, adminPostingPath, adminThemesPath + "/install", "/login", "/logout", "/preferences/theme":
		return true
	}
	return isAdminForumPath(path) || isAdminUserPath(path) || isAdminExtensionPath(path)
}

func (app *web) siteCustomCode(w http.ResponseWriter, r *http.Request) {
	settings := currentSite(r)
	if settings.CustomCode == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline' https:; img-src https: data:; connect-src https:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'")
	page := r.URL.Query().Get("page")
	u, err := url.ParseRequestURI(page)
	if err != nil || u.IsAbs() || !strings.HasPrefix(page, "/") || strings.HasPrefix(page, "//") || u.ForceQuery || u.RawQuery != "" || len(page) > 2048 {
		page = "/"
	}
	// The document runs in an opaque origin even when its URL is opened directly.
	_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta name="nextbuf-page-url" content="` +
		html.EscapeString(settings.publicOrigin(r)+page) + `">` + settings.CustomCode))
}

func (settings siteSettings) publicOrigin(r *http.Request) string {
	if settings.Origin != "" {
		return settings.Origin
	}
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	origin, _ := siteOrigin(scheme + r.Host)
	return origin
}

var policeRecordDigits = regexp.MustCompile(`[0-9]{14}`)

func policeRecordURL(record string) string {
	if digits := policeRecordDigits.FindString(record); digits != "" {
		return "https://beian.mps.gov.cn/#/query/webSearch?code=" + digits
	}
	return "https://beian.mps.gov.cn/"
}
