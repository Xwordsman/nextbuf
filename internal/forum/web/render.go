package web

import (
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"nextbuf/internal/forum/pagination"
	"nextbuf/internal/forum/points"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/markdown"
	"nextbuf/internal/plugins/onlineusers"
	"nextbuf/internal/plugins/pay"
	"nextbuf/internal/plugins/postenhance"
	"nextbuf/internal/plugins/shop"
	"nextbuf/internal/themes"
)

type view struct {
	SiteName                 string
	Site                     siteSettings
	SettingsForm             siteSettingsForm
	CommunityPagesForm       communityPagesForm
	CommunityPage            communityDocument
	CommunityBody            template.HTML
	CommunityHeadings        []communityHeading
	CommunityAbout           communityAboutView
	CommunityAccess          communityAccessView
	SEOForm                  seoSettingsForm
	LinkForm                 linkSettingsForm
	TrustForm                trustSettingsForm
	RegistrationForm         registrationSettingsForm
	Registration             registrationForm
	PointsForm               pointSettingsForm
	CheckInForm              checkInForm
	CheckIn                  checkInView
	AutomaticCheckInDay      string
	MarkdownForm             markdown.Form
	Blackhouse               blackhouseView
	BlackhouseManagement     blackhouseManagementView
	Invites                  inviteView
	AIAgents                 aiagents.AdminView
	Verification             verificationView
	Tip                      tipView
	UserCardGift             userCardGiftView
	ActivitySuccess          string
	Enhancement              postEnhanceView
	EnhancementCards         map[int64]postenhance.FeedCard
	EnhancementLabel         string
	Shop                     shopView
	Ads                      adsView
	OAuth                    oauthView
	Pay                      payView
	ShopLooks                map[string]shop.Appearance
	ShopHighlights           map[int64]string
	ShopPromotions           []shop.Promotion
	PluginSettingsSaved      bool
	UserCardSettingError     string
	OnlineUsersForm          onlineusers.Form
	OnlineMembers            []onlineusers.Member
	OnlineTotal              int64
	ShowOnlineUsers          bool
	OnlineHeartbeat          bool
	OnlineUsernames          map[string]bool
	PublicUsernames          []string
	PublicAuthors            map[string]publicAuthor
	PointEntries             []points.Entry
	Wealth                   wealthView
	TimeForm                 timeSettingsForm
	UploadForm               uploadSettingsForm
	WatermarkForm            watermarkSettingsForm
	SearchForm               searchSettingsForm
	MailForm                 mailSettingsForm
	SecurityForm             securitySettingsForm
	PostingForm              postingSettingsForm
	AdminAuth                adminAuthForm
	Review                   adminContentReviewView
	Profile                  memberProfileView
	MemberSettings           memberSettingsView
	BadgeCategories          []badgeCategory
	Badge                    badgeDefinition
	BadgeGrants              []badgeGrant
	AdminBadge               adminBadgeView
	PageTitle                string
	MetaKeywords             string
	MetaDescription          string
	NoIndex                  bool
	Canonical                string
	CustomCodeURL            string
	PoliceRecord             string
	User                     sessionUser
	Kind                     string
	AdminPage                bool
	PHPMigration             phpMigrationView
	AdminForumPath           string
	AdminUserPath            string
	AdminNodes               []adminNode
	AdminNodeForm            adminNodeForm
	AdminNodeNotice          string
	AdminNodeIssue           string
	AdminNodeCategories      []topics.NodeCategory
	AdminNodeCategoryForm    adminNodeCategoryForm
	AdminTopics              adminTopicsView
	AdminReplies             adminRepliesView
	AdminAttachments         adminAttachmentsView
	AdminReports             adminReportsView
	AdminUsers               adminUsersView
	AdminUserEdit            adminUserEditForm
	AdminGroups              []adminGroup
	AdminGroupForm           adminGroupForm
	AdminGroupSaved          bool
	Status                   int
	Title                    string
	Description              string
	Nodes                    []topics.Node
	NodeDirectory            nodeDirectoryView
	NodeApplications         nodeApplicationView
	NodeMemberships          nodeMembershipView
	CurrentNodeMembership    nodeMembership
	ActiveNode               string
	CurrentNode              *topics.Node
	Topics                   []topics.Topic
	Announcements            []topics.Topic
	Popular                  []topics.Topic
	SidebarTags              []string
	SidebarMember            *sidebarMemberView
	LatestMembers            []latestMember
	Stats                    topics.CommunityStats
	Topic                    topics.Topic
	ThreadManagement         threadManagementView
	ThreadNode               *topics.NodeSummary
	RelatedTopics            []relatedTopicGroup
	Posts                    []topics.Post
	PostMentions             postMentions
	PostVisibility           map[int]readingVisibility
	ThreadAppendices         []threadAppendix
	ReplyQuotes              map[int]threadReplyQuote
	Thread                   threadPresentation
	ReplyLikes               replyLikesView
	FeedReading              map[int64]topics.FeedTopicReading
	TimelineEnd              topics.Timeline
	ThreadFloorMore          map[int]int
	ThreadBranchMore         string
	Links                    pagination.Links
	FeedPages                []pagination.NumberedLink
	LiveFeedScope            string
	LiveFeedSnapshot         string
	LiveThreadBaseline       int
	ScrollFeed               bool
	ScrollReplies            bool
	ThreadFragment           bool
	ThreadPostsRefresh       bool
	ThreadReplyCountIncluded bool
	Form                     formView
	PasswordReset            passwordResetForm
	TopicForm                topicForm
	ReplyForm                replyForm
	EditForm                 editForm
	Notifications            []memberNotification
	Messages                 privateMessagesView
	AdminMessages            adminPrivateMessagesView
	AdminPlugins             adminPluginsView
	AdminThemes              adminThemesView
	AppearanceCSS            string
	PreviewThemeName         string
	PreviewThemeError        string
	ThemeBundle              *themes.Bundle
	ThemeAssets              string
	ThemeHideRightSidebar    bool
	Bookmarks                []replyBookmark
	NodeBookmarks            []nodeBookmark
	NodeBookmarksActive      bool
	Report                   reportForm
	Search                   string
	Tag                      string
	Order                    string
	FeedPath                 string
	LatestFeedPath           string
	FeedTabs                 []feedTab
	ThemeMode                string
	Cards                    bool
	ReturnURL                string
}

func (data view) ShowSidebars() bool {
	return data.AdminPage || data.Kind == "list" || data.Kind == "thread" || data.Kind == "nodes" ||
		data.Kind == "profile" || data.Kind == "my-nodes" || data.Kind == "node-apply" || data.Kind == "node-manage" || data.Kind == "wealth" ||
		data.Kind == "bookmarks" || data.Kind == "point-history" ||
		data.IsMemberSettings() || data.IsCommunityPage() || data.IsBadgePage() || data.IsVerificationPage() || data.IsAdsPage() || data.IsOAuthPortal() || data.IsPayPortal() || data.Kind == "blackhouse"
}

func (data view) IsAuthPage() bool {
	switch data.Kind {
	case "login", "register", "register-verify", "forgot-password", "reset-password":
		return true
	}
	return false
}

func (data view) IsCommunityPage() bool {
	return data.CommunityPage.Path != ""
}

func (data view) IsBadgePage() bool {
	return data.Kind == "badges" || data.Kind == "badge-detail"
}

func (data view) IsAdsPage() bool {
	switch data.Kind {
	case "ads", "ads-partners", "ads-apply", "ads-mine", "ads-order", "ads-payments":
		return true
	}
	return false
}

func (data view) IsVerificationPage() bool {
	switch data.Kind {
	case "verification", "verification-apply", "verification-records", "verification-directory":
		return true
	}
	return false
}

func (data view) HideRightSidebar() bool {
	return data.ThemeHideRightSidebar || data.IsAdsPage() || data.IsCommunityPage() || data.IsBadgePage() || data.IsVerificationPage() || data.IsOAuthPortal() || data.IsPayPortal() || data.Kind == "blackhouse" || data.Kind == "wealth"
}

func (data view) IsOAuthPortal() bool { return data.Kind == "oauth" && !data.OAuth.Authorization }

func (data view) IsPayPortal() bool { return data.Kind == "pay" && data.Pay.Base == pay.Path }

func (data view) IsMemberSettings() bool {
	return data.MemberSettings.Active.Path != ""
}

func (data view) IsHomeFeed() bool {
	return data.Kind == "list" && data.ActiveNode == "" && data.Search == "" && data.Tag == ""
}

func (data view) ShowTopicComposer() bool {
	return data.User.ID != 0 && !data.User.Silenced && data.Site.Open &&
		!data.AdminPage && data.Kind != "new-topic" && data.Kind != "edit-post"
}

func (data view) ShowAuthDialog() bool {
	return data.User.ID == 0 && !data.AdminPage && data.Site.Open && !data.IsAuthPage() && data.Kind != "admin-entry" && data.Kind != "maintenance"
}

func (data view) AuthReturnURL() string {
	switch data.Kind {
	case "login", "forgot-password":
		return data.Form.Next
	case "register", "register-verify":
		return data.Registration.Next
	default:
		return data.ReturnURL
	}
}

func (app *web) databaseError(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "forum database", "route", r.Pattern, "error", err)
	app.problem(w, r, http.StatusServiceUnavailable)
}

func (app *web) problem(w http.ResponseWriter, r *http.Request, status int) {
	title, description := "论坛暂时无法加载", "请稍后刷新页面重试。"
	switch status {
	case http.StatusBadRequest:
		title, description = "无法打开这一页", "请返回首页，重新从主题列表浏览。"
	case http.StatusForbidden:
		title, description = "没有操作权限", "请使用有权限的账号打开此页面。"
	case http.StatusNotFound:
		title, description = "找不到这个页面", "请返回首页查看公开节点和主题。"
	}
	app.render(w, r, status, view{Kind: "problem", Status: status, Title: title, Description: description})
}

func (app *web) render(w http.ResponseWriter, r *http.Request, status int, data view) {
	if authDialogRequest(r) && (data.Kind == "login" || data.Kind == "register" || data.Kind == "forgot-password") {
		renderPage(w, r, status, "auth-dialog-content", data)
		return
	}
	data.Site = currentSite(r)
	data.SiteName = data.Site.Name
	if !data.AdminPage && data.ShowSidebars() {
		homeTags := data.Kind != "list" || data.IsHomeFeed()
		tags, err := topics.PopularTags(r.Context(), app.store.pool, homeTags, data.User.ID)
		if err != nil {
			slog.WarnContext(r.Context(), "load sidebar tags", "error", err)
		}
		data.SidebarTags = tags
	}
	if shopEnabled(data.Site) && (data.Kind == "list" || data.Kind == "thread" || data.Kind == "profile") {
		if err := app.shopPresentation(r, &data); err != nil {
			slog.ErrorContext(r.Context(), "render shop appearance", "error", err)
		}
	}
	data.ThemeMode = data.User.themeMode(r, data.Site)
	data.PoliceRecord = policeRecordURL(data.Site.PoliceNumber)
	data.PageTitle = data.Title + " · " + data.SiteName
	public := status == http.StatusOK && (data.Kind == "list" || data.Kind == "nodes" || data.Kind == "ads" || data.Kind == "ads-partners" || data.IsCommunityPage() || data.Kind == "thread" && !data.Topic.Hidden && !data.Topic.Deleted)
	indexableProfile := status == http.StatusOK && data.Kind == "profile" && data.Profile.Section == "" && data.Profile.IndexProfile
	data.NoIndex = (!public && !indexableProfile) || data.Search != "" || data.NodeDirectory.Query != "" || data.NodeDirectory.Official
	app.themePresentation(r, &data, public)
	if public && data.IsHomeFeed() && !data.HideRightSidebar() {
		members, err := app.store.latestMembers(r.Context())
		if err != nil {
			slog.WarnContext(r.Context(), "load latest members", "error", err)
		}
		data.LatestMembers = members
	}
	app.populateSidebarMember(r, &data)
	app.adsPresentation(r, &data)
	if status == http.StatusOK {
		data.AutomaticCheckInDay = app.automaticCheckInDay(r, data)
		if r.Method == http.MethodGet && (data.Kind == "thread" || data.Kind == "profile" || data.Kind == "list" && data.CurrentNode != nil) {
			data.ActivitySuccess = takeActivitySuccess(w, r, r.URL.EscapedPath(), data.User.ID)
		}
	}
	if data.Kind == "list" || data.Kind == "thread" || data.Kind == "profile" || data.Kind == "nodes" || data.IsMemberSettings() {
		app.populateMemberDisplay(r, &data)
		app.populateOnlineUsers(r, &data)
	}
	if public && data.PreviewThemeName == "" {
		path := r.URL.EscapedPath()
		data.applySEO(path)
		if data.Site.Origin != "" {
			data.Canonical = data.Site.Origin + path
			if data.Kind == "list" && data.Search != "" {
				data.Canonical += "?q=" + url.QueryEscape(data.Search)
			}
		}
		if data.Site.HasCustomCode && r.Method == http.MethodGet {
			data.CustomCodeURL = siteCodePath + "?" + url.Values{"page": {path}}.Encode()
		}
	}
	if w.Header().Get("Content-Security-Policy") == "" {
		allowSiteFrames := data.CustomCodeURL != "" || data.MailForm.Templates
		imageSources := data.Site.imageSources()
		if data.User.ID != 0 && data.Site.Markdown.Enabled && data.Site.Uploads.PostFileLimit() > 0 ||
			data.Kind == "ads-apply" || data.Kind == "ads-order" || data.Kind == "admin-ads" && data.Ads.Filter == "new" {
			imageSources += " blob:"
		}
		policy := pageCSP(imageSources, allowSiteFrames)
		dialogCaptcha := data.ShowAuthDialog() && app.captcha.siteKey != "" &&
			(data.Site.Security.Captcha == "all" || data.Site.RegistrationOpen && data.Site.Security.Captcha != "off")
		if data.Form.CaptchaKey != "" || data.Registration.CaptchaKey != "" || dialogCaptcha {
			policy = strings.Replace(policy, "script-src 'self'", "script-src 'self' "+turnstileOrigin, 1)
			policy = strings.Replace(policy, "connect-src 'self'", "connect-src 'self' "+turnstileOrigin, 1)
			if allowSiteFrames {
				policy += " " + turnstileOrigin
			} else {
				policy += "; frame-src " + turnstileOrigin
			}
		}
		w.Header().Set("Content-Security-Policy", policy)
	}
	data.ReturnURL = r.URL.RequestURI()
	switch r.URL.Path {
	case resetPasswordPath:
		data.ReturnURL = forgotPasswordPath
	case registrationVerifyPath:
		data.ReturnURL = "/register"
	}
	if r.Method == http.MethodPost && data.Kind != "thread" && data.Kind != "new-topic" && data.Kind != "edit-post" && data.Kind != "register" && data.Kind != "report-post" && data.Kind != "thread-management" {
		data.ReturnURL = "/login"
	}
	body := renderPage(w, r, status, "forum.html", data)
	app.savePublicPage(w, r, status, data, body)
}

// A new document lets the browser navigate to a validated callback without
// relaxing the Content Security Policy of the form that submitted the POST.
func continueToCallback(w http.ResponseWriter, r *http.Request, destination string) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Refresh", "0; url="+destination)
	renderPage(w, r, http.StatusOK, "plugin-callback.html", destination)
}

func renderPage(w http.ResponseWriter, r *http.Request, status int, name string, data any) string {
	var body strings.Builder
	if err := pageTemplates.ExecuteTemplate(&body, name, data); err != nil {
		slog.ErrorContext(r.Context(), "render page", "route", r.Pattern, "error", err)
		http.Error(w, "页面暂时无法加载", http.StatusInternalServerError)
		return ""
	}
	content := []byte(body.String())
	if name == "feed-chunk" || name == "thread-posts-chunk" {
		w.Header().Add("Vary", "Accept-Encoding")
		if len(content) >= 1024 && acceptsGzip(r) && w.Header().Get("Content-Encoding") == "" {
			content = gzipContent(content)
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	writePage(w, status, content)
	return body.String()
}

func writePage(w http.ResponseWriter, status int, body []byte) {
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-store")
	if w.Header().Get("Content-Security-Policy") == "" {
		w.Header().Set("Content-Security-Policy", pageCSP("", false))
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func pageCSP(imageSources string, allowFrames bool) string {
	policy := "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'" + imageSources +
		"; media-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	if allowFrames {
		policy += "; frame-src 'self'"
	}
	return policy
}
