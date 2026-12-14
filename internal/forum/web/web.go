package web

import (
	"context"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"nextbuf/internal/forum/avatars"
	"nextbuf/internal/forum/mail"
	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/topics"
	"nextbuf/internal/plugins"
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
	"nextbuf/internal/plugins/tip"
	"nextbuf/internal/plugins/usercard"
	"nextbuf/internal/plugins/verify"
	"nextbuf/internal/themes"
	"nextbuf/internal/themes/default"
)

const (
	adminPath             = "/admin"
	adminSiteSettingsPath = adminPath + "/settings/site"
	layoutCookie          = "nextbuf_feed_layout"
	legacyLayoutCookie    = "nextbuf_view"
	themeCookie           = "nextbuf_theme"
	feedFragmentType      = "text/vnd.nextbuf.feed+html"
)

type web struct {
	store              store
	registrationMail   *mail.Mailer
	passwordResetMail  chan struct{}
	trustedProxies     []netip.Prefix
	httpSessionAddr    netip.AddrPort
	searchLimiter      searchLimiter
	captcha            turnstile
	themeFiles         *themes.Files
	plugins            *plugins.Store
	live               *liveHub
	cache              *redis.Client
	nodeLogoThumbnails sync.Map
}

func NewHandler(pool *pgxpool.Pool) http.Handler {
	return newHandler(pool, nil, nil)
}

func NewRealtimeHandler(ctx context.Context, pool *pgxpool.Pool, cache *redis.Client) http.Handler {
	hub := &liveHub{subscribers: make(map[string]map[*liveSubscriber]uint32)}
	go hub.listen(ctx, pool)
	return newHandler(pool, hub, cache)
}

func newHandler(pool *pgxpool.Pool, hub *liveHub, cache *redis.Client) http.Handler {
	httpSessionAddr, _ := netip.ParseAddrPort(strings.TrimSpace(os.Getenv("NEXTBUF_HTTP_SESSION_ADDR")))
	app := &web{
		store: store{pool: pool}, registrationMail: mail.FromEnvironment(), trustedProxies: configuredTrustedProxies(),
		passwordResetMail: make(chan struct{}, 16),
		httpSessionAddr:   httpSessionAddr,
		captcha:           configuredTurnstile(), themeFiles: configuredThemeFiles(), plugins: plugins.NewStore(pool, os.Getenv("NEXTBUF_PLUGIN_DIR")),
		live: hub, cache: cache,
	}
	mux := http.NewServeMux()
	originProtection := http.NewCrossOriginProtection()
	app.registerFeedRoutes(mux)
	mux.HandleFunc("GET "+livePath, app.liveEvents)
	app.registerNodeDirectoryRoutes(mux)
	app.registerNodeMemberRoutes(mux)
	mux.HandleFunc("GET "+adminPath, app.backendOnly(app.adminDashboard))
	mux.HandleFunc("GET "+adminPHPMigrationPath, app.adminOnly(privateRoute(app.adminPHPMigration)))
	app.registerAdminForumRoutes(mux)
	app.registerAdminUserRoutes(mux)
	app.registerAdminExtensionRoutes(mux)
	app.registerShopRoutes(mux)
	app.registerAdsRoutes(mux)
	app.registerOAuthRoutes(mux)
	app.registerPayRoutes(mux, originProtection)
	app.registerAdminSettingsRoutes(mux)
	app.registerCommunityPages(mux)
	registerPluginRoute(mux, "GET", checkInPath, app.checkInPage)
	registerPluginRoute(mux, "POST", checkInPath, app.memberOnly(app.submitCheckIn))
	registerPluginRoute(mux, "POST", markdownPreviewPath, app.memberOnly(app.previewMarkdown))
	registerPluginRoute(mux, "POST", markdownImagePath, app.memberRoute(app.uploadInlineImage, false))
	registerPluginRoute(mux, "POST", markdownEditablePath, app.memberOnly(app.previewMarkdown))
	registerPluginRoute(mux, "GET", markdownMentionsPath, app.memberOnly(app.markdownMentionSuggestions))
	registerPluginRoute(mux, "GET", markdownTagsPath, app.memberOnly(app.markdownTagSuggestions))
	app.registerBlackhouseRoutes(mux)
	registerPluginRoute(mux, "POST", onlineusers.PingPath, app.memberOnly(app.onlineUserActivity))
	registerPluginRoute(mux, "GET", invite.Path, app.memberOnly(app.memberInvites))
	registerPluginRoute(mux, "GET", invite.Path+"/page/{page}", app.memberOnly(app.memberInvites))
	registerPluginRoute(mux, "POST", invite.Path, app.memberOnly(app.memberInvites))
	registerPluginRoute(mux, "GET", usercard.Path+"/{username}", app.userCard)
	registerPluginRoute(mux, "POST", usercard.Path+"/{username}/relationship", app.memberOnly(privateRoute(app.userCardRelationship)))
	registerPluginRoute(mux, "GET", userCardGiftPattern, app.memberOnly(privateRoute(app.userCardGift)))
	registerPluginRoute(mux, "POST", userCardGiftPattern, app.memberOnly(privateRoute(app.userCardGift)))
	app.registerVerificationRoutes(mux)
	mux.HandleFunc("GET /t/{topic}/tip/{position}", app.memberOnly(app.memberTip))
	mux.HandleFunc("POST /t/{topic}/tip/{position}", app.memberOnly(app.memberTip))
	mux.HandleFunc("POST /t/{topic}/enhancement", app.memberOnly(app.postEnhanceAction))
	mux.HandleFunc("GET /t/{topic}/enhancement/participants", app.lotteryParticipants)
	registerPluginRoute(mux, "GET", postenhance.WinsPath, app.memberOnly(privateRoute(app.postEnhanceWins)))
	registerPluginRoute(mux, "GET", postenhance.WinsPath+"/page/{page}", app.memberOnly(privateRoute(app.postEnhanceWins)))
	registerPluginRoute(mux, "GET", tip.ReceiptPath+"/{id}", app.memberOnly(app.tipReceipt))
	mux.HandleFunc("GET "+pointHistoryPath, app.memberOnly(app.pointHistory))
	mux.HandleFunc("GET "+wealthPath, app.wealthLeaderboard)
	mux.HandleFunc("GET "+siteLogoPath, app.serveBranding)
	mux.HandleFunc("GET "+siteFaviconPath, app.serveBranding)
	mux.HandleFunc("GET "+siteProfileCoverAsset, app.serveProfileCover)
	mux.HandleFunc("GET "+memberProfileCoverAssets+"{id}", app.serveProfileCover)
	mux.HandleFunc("GET "+topics.NodeLogoURLPrefix+"{id}", app.serveNodeLogo)
	mux.HandleFunc("GET "+topicHighlightAssetPrefix+"{rgb}", serveTopicHighlight)
	app.registerMemberSettingsRoutes(mux)
	mux.HandleFunc("GET "+media.UploadURLPrefix+"{key}", app.serveUpload)
	mux.HandleFunc("GET /uploads/{legacy...}", app.serveLegacyUpload)
	mux.HandleFunc("POST "+trustReadingPath, app.memberOnly(app.recordReading))
	mux.HandleFunc("GET "+sitemapPath, app.sitemap)
	mux.HandleFunc("GET "+robotsPath, app.robots)
	mux.HandleFunc("GET "+siteCodePath, app.siteCustomCode)
	mux.HandleFunc("GET /topics/new", app.memberOnly(app.createTopic))
	mux.HandleFunc("POST /topics/new", app.memberOnly(app.createTopic))
	mux.HandleFunc("GET /t/{topic}/edit/{position}", app.memberOnly(app.editPost))
	mux.HandleFunc("POST /t/{topic}/edit/{position}", app.memberOnly(app.editPost))
	mux.HandleFunc("POST /t/{topic}/moderation", app.memberOnly(app.moderate))
	mux.HandleFunc("GET /t/{topic}/manage/{action}", app.memberOnly(privateRoute(app.manageThread)))
	mux.HandleFunc("POST /t/{topic}/manage/{action}", app.memberOnly(privateRoute(app.manageThread)))
	mux.HandleFunc("POST /t/{topic}/node-pin", app.memberOnly(privateRoute(app.changeTopicNodePin)))
	mux.HandleFunc("GET /t/{topic}/report/{position}", app.memberOnly(app.reportPost))
	mux.HandleFunc("POST /t/{topic}/report/{position}", app.memberOnly(app.reportPost))
	mux.HandleFunc("POST /t/{topic}/replies/{position}/actions", app.memberOnly(app.replyAction))
	mux.HandleFunc("GET /t/{topic}/replies/{position}/likes", app.replyLikes)
	mux.HandleFunc("POST /t/{topic}/notifications", app.memberOnly(app.setTopicNotification))
	mux.HandleFunc("POST /t/{topic}/reply-layout", app.setThreadReplyLayout)
	mux.HandleFunc("GET "+bookmarksPath, app.memberOnly(app.bookmarks))
	mux.HandleFunc("GET /setup", app.setup)
	mux.HandleFunc("POST /setup", app.setup)
	mux.HandleFunc("GET /login", app.login)
	mux.HandleFunc("POST /login", app.login)
	mux.HandleFunc("GET "+forgotPasswordPath, app.forgotPassword)
	mux.HandleFunc("POST "+forgotPasswordPath, app.forgotPassword)
	mux.HandleFunc("GET "+resetPasswordPath, app.resetPassword)
	mux.HandleFunc("POST "+resetPasswordPath, app.resetPassword)
	mux.HandleFunc("GET /register", app.register)
	mux.HandleFunc("POST /register", app.register)
	mux.HandleFunc("GET "+registrationVerifyPath, app.verifyRegistration)
	mux.HandleFunc("POST "+registrationVerifyPath, app.verifyRegistration)
	mux.HandleFunc("POST /logout", app.logout)
	mux.HandleFunc("GET "+notificationsPath, app.memberOnly(app.notifications))
	mux.HandleFunc("POST "+notificationsPath+"/node/{id}/open", app.memberOnly(privateRoute(app.openNodeNotification)))
	mux.HandleFunc("POST "+notificationsPath+"/security/{id}/open", app.memberOnly(app.openSecurityNotification))
	mux.HandleFunc("POST "+notificationsPath+"/verification/{id}/open", app.memberOnly(app.openVerificationNotification))
	mux.HandleFunc("POST "+notificationsPath+"/follower/{id}/open", app.memberOnly(app.openFollowNotification))
	mux.HandleFunc("POST "+notificationsPath+"/like/{id}/open", app.memberOnly(app.openLikeNotification))
	mux.HandleFunc("POST "+notificationsPath+"/redpacket/{id}/open", app.memberOnly(app.openRedpacketNotification))
	mux.HandleFunc("POST "+notificationsPath+"/checkin/{id}/open", app.memberOnly(app.openCheckInNotification))
	mux.HandleFunc("POST "+notificationsPath+"/trust/{id}/open", app.memberOnly(app.openTrustNotification))
	app.registerPrivateMessageRoutes(mux)
	app.registerCommunityChatRoutes(mux)
	mux.HandleFunc("POST "+notificationsPath+"/message/{id}/open", app.memberOnly(privateRoute(app.openPrivateNotification)))
	mux.HandleFunc("POST "+notificationsPath+"/badge/{id}/open", app.memberOnly(app.openBadgeNotification))
	mux.HandleFunc("POST "+notificationsPath+"/legacy/{id}/open", app.memberOnly(app.openLegacyNotification))
	mux.HandleFunc("POST "+notificationsPath+"/tip/{id}/open", app.memberOnly(app.openTipNotification))
	mux.HandleFunc("POST "+notificationsPath+"/lottery/{id}/open", app.memberOnly(app.openLotteryNotification))
	for _, path := range []string{badgesPath, badgeFallbackPath} {
		mux.HandleFunc("GET "+path, app.badgeCatalog)
		mux.HandleFunc("GET "+path+"/{id}", app.badgeDetail)
	}
	mux.HandleFunc("POST "+badgeTitlePath, app.memberOnly(app.chooseBadgeTitle))
	mux.HandleFunc("POST "+notificationsPath+"/read-all", app.memberOnly(app.readAllNotifications))
	mux.HandleFunc("POST "+notificationsPath+"/{id}/open", app.memberOnly(app.openNotification))
	mux.HandleFunc("POST /preferences/theme", app.theme)
	mux.HandleFunc("POST "+followPath+"{username}", app.memberOnly(app.followMember))
	avatars.RegisterAssets(mux)
	defaulttheme.RegisterAssets(mux)
	registerForumAssets(mux)
	ads.RegisterAssets(mux)
	checkin.RegisterAssets(mux)
	markdown.RegisterAssets(mux)
	postenhance.RegisterAssets(mux)
	onlineusers.RegisterAssets(mux)
	usercard.RegisterAssets(mux)
	aiagents.RegisterAssets(mux)
	invite.RegisterAssets(mux)
	verify.RegisterAssets(mux)
	oauth.RegisterAssets(mux)
	pay.RegisterAssets(mux)
	blackhouse.RegisterAssets(mux)
	tip.RegisterAssets(mux)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		app.problem(w, r, http.StatusNotFound)
	})
	return originProtection.Handler(app.withSiteSettings(app.publicLinks(mux)))
}

func preference(r *http.Request, name string) string {
	if cookie, err := r.Cookie(name); err == nil {
		return cookie.Value
	}
	return ""
}

func writePreference(w http.ResponseWriter, r *http.Request, name, value string, httpOnly bool) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: 365 * 24 * 60 * 60,
		HttpOnly: httpOnly, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode,
	})
}

func (app *web) theme(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r) {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	theme := r.PostForm.Get("theme")
	if theme != "light" && theme != "dark" {
		app.problem(w, r, http.StatusBadRequest)
		return
	}
	actor, err := app.store.session(r.Context(), r)
	if err != nil {
		app.databaseError(w, r, err)
		return
	}
	if actor.ID == 0 {
		writePreference(w, r, themeCookie, theme, true)
	} else if err := app.store.saveMemberPreference(r.Context(), actor.ID, "theme", theme); err != nil {
		app.contentError(w, r, err)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	returnTo := r.PostForm.Get("return")
	destination, err := url.ParseRequestURI(returnTo)
	if err != nil || destination.IsAbs() || !strings.HasPrefix(destination.Path, "/") ||
		strings.HasPrefix(destination.Path, "//") || strings.ContainsRune(destination.Path, '\\') {
		returnTo = "/"
	}
	seeOther(w, r, returnTo)
}
