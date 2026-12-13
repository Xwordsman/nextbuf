// Package defaulttheme embeds NextBuf's default templates and browser assets.
package defaulttheme

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"strings"

	"nextbuf/internal/themes"
)

//go:embed static/forum.css
var stylesheetSource []byte

//go:embed static/home.css
var homeStylesheet []byte

//go:embed static/tabler-icons.woff2
var iconFont []byte

//go:embed static/fonts/plus-jakarta-sans-latin.woff2
var sansFont []byte

//go:embed static/fonts/jetbrains-mono-latin.woff2
var monoFont []byte

//go:embed static/account-menu.js
var menuScript []byte

//go:embed static/auth-dialog.js
var authDialogScript []byte

//go:embed static/community-access.js
var communityAccessScript []byte

//go:embed static/navigation-progress.js
var navigationProgressScript []byte

//go:embed static/realtime.js
var realtimeScript []byte

//go:embed static/member-account.js
var memberAccountScript []byte

//go:embed static/private-panel.js
var privatePanelScript []byte

//go:embed static/scroll-pages.js
var scrollPagesScript []byte

//go:embed static/feed-layout.js
var feedLayoutScript []byte

var feedScript = bytes.Join([][]byte{scrollPagesScript, feedLayoutScript}, []byte("\n"))

//go:embed static/topic-composer.js
var topicComposerScript []byte

//go:embed static/thread-timeline.js
var timelineScript []byte

//go:embed static/thread-scroll.js
var threadScrollSource []byte

var threadScrollScript = bytes.Join([][]byte{scrollPagesScript, threadScrollSource}, []byte("\n"))

//go:embed static/thread-related.js
var threadRelatedScript []byte

//go:embed static/thread-reply.js
var threadReplyScript []byte

//go:embed static/reply-actions.js
var replyActionsScript []byte

//go:embed static/thread-share.js
var threadShareScript []byte

//go:embed static/thread-report.js
var threadReportScript []byte

//go:embed static/thread-highlight.js
var threadHighlightScript []byte

//go:embed static/thread-move.js
var threadMoveScript []byte

//go:embed static/vendor/qrcode-generator.mjs
var threadQRCodeScript []byte

//go:embed static/activity-toast.js
var activityToastScript []byte

//go:embed static/admin-settings.js
var adminSettingsScript []byte

//go:embed static/link-settings.js
var linkSettingsScript []byte

//go:embed static/trust-reading.js
var trustReadingScript []byte

//go:embed static/demo/*.svg
var demoImages embed.FS

//go:embed static/avatars/*.png
var participantAvatars embed.FS

//go:embed static/profile-cover.jpg
var profileCover []byte

//go:embed static/logo.png
var logo []byte

//go:embed static/favicon.png
var favicon []byte

var iconFontURL = fmt.Sprintf("/assets/tabler-icons-%x.woff2", sha256.Sum256(iconFont))
var sansFontURL = fmt.Sprintf("/assets/plus-jakarta-sans-latin-%x.woff2", sha256.Sum256(sansFont))
var monoFontURL = fmt.Sprintf("/assets/jetbrains-mono-latin-%x.woff2", sha256.Sum256(monoFont))
var stylesheet = []byte(strings.NewReplacer(
	`url("tabler-icons.woff2")`, `url("`+iconFontURL+`")`,
	`url("fonts/plus-jakarta-sans-latin.woff2")`, `url("`+sansFontURL+`")`,
	`url("fonts/jetbrains-mono-latin.woff2")`, `url("`+monoFontURL+`")`,
).Replace(string(stylesheetSource)))
var StylesheetURL = "/assets/forum-" + themes.AssetVersion(stylesheet) + ".css"
var HomeStylesheetURL = "/assets/home-" + themes.AssetVersion(homeStylesheet) + ".css"
var AccountMenuURL = fmt.Sprintf("/assets/account-menu-%x.js", sha256.Sum256(menuScript))
var AuthDialogURL = fmt.Sprintf("/assets/auth-dialog-%x.js", sha256.Sum256(authDialogScript))
var CommunityAccessURL = fmt.Sprintf("/assets/community-access-%x.js", sha256.Sum256(communityAccessScript))
var NavigationProgressURL = fmt.Sprintf("/assets/navigation-progress-%x.js", sha256.Sum256(navigationProgressScript))
var RealtimeURL = fmt.Sprintf("/assets/realtime-%x.js", sha256.Sum256(realtimeScript))
var MemberAccountURL = fmt.Sprintf("/assets/member-account-%x.js", sha256.Sum256(memberAccountScript))
var PrivatePanelURL = fmt.Sprintf("/assets/private-panel-%x.js", sha256.Sum256(privatePanelScript))
var FeedLayoutURL = fmt.Sprintf("/assets/feed-layout-%x.js", sha256.Sum256(feedScript))
var TopicComposerURL = fmt.Sprintf("/assets/topic-composer-%x.js", sha256.Sum256(topicComposerScript))
var ThreadTimelineURL = fmt.Sprintf("/assets/thread-timeline-%x.js", sha256.Sum256(timelineScript))
var ThreadScrollURL = fmt.Sprintf("/assets/thread-scroll-%x.js", sha256.Sum256(threadScrollScript))
var ThreadRelatedURL = fmt.Sprintf("/assets/thread-related-%x.js", sha256.Sum256(threadRelatedScript))
var ThreadReplyURL = fmt.Sprintf("/assets/thread-reply-%x.js", sha256.Sum256(threadReplyScript))
var ReplyActionsURL = fmt.Sprintf("/assets/reply-actions-%x.js", sha256.Sum256(replyActionsScript))
var ThreadShareURL = fmt.Sprintf("/assets/thread-share-%x.js", sha256.Sum256(threadShareScript))
var ThreadReportURL = fmt.Sprintf("/assets/thread-report-%x.js", sha256.Sum256(threadReportScript))
var ThreadHighlightURL = fmt.Sprintf("/assets/thread-highlight-%x.js", sha256.Sum256(threadHighlightScript))
var ThreadMoveURL = fmt.Sprintf("/assets/thread-move-%x.js", sha256.Sum256(threadMoveScript))
var ThreadQRCodeURL = fmt.Sprintf("/assets/qrcode-generator-%x.mjs", sha256.Sum256(threadQRCodeScript))
var ActivityToastURL = fmt.Sprintf("/assets/activity-toast-%x.js", sha256.Sum256(activityToastScript))
var AdminSettingsURL = fmt.Sprintf("/assets/admin-settings-%x.js", sha256.Sum256(adminSettingsScript))
var LinkSettingsURL = fmt.Sprintf("/assets/link-settings-%x.js", sha256.Sum256(linkSettingsScript))
var TrustReadingURL = fmt.Sprintf("/assets/trust-reading-%x.js", sha256.Sum256(trustReadingScript))
var ProfileCoverURL = fmt.Sprintf("/assets/default-profile-cover-%x.jpg", sha256.Sum256(profileCover))
var LogoURL = "/assets/logo-" + themes.AssetVersion(logo) + ".png"
var FaviconURL = "/assets/favicon-" + themes.AssetVersion(favicon) + ".png"

func RegisterAssets(mux *http.ServeMux) {
	mux.HandleFunc("GET "+StylesheetURL, serveAsset("forum.css", "text/css; charset=utf-8", stylesheet))
	mux.HandleFunc("GET "+HomeStylesheetURL, serveAsset("home.css", "text/css; charset=utf-8", homeStylesheet))
	mux.HandleFunc("GET "+iconFontURL, serveAsset("tabler-icons.woff2", "font/woff2", iconFont))
	mux.HandleFunc("GET "+sansFontURL, serveAsset("plus-jakarta-sans-latin.woff2", "font/woff2", sansFont))
	mux.HandleFunc("GET "+monoFontURL, serveAsset("jetbrains-mono-latin.woff2", "font/woff2", monoFont))
	mux.HandleFunc("GET "+AccountMenuURL, serveAsset("account-menu.js", "text/javascript; charset=utf-8", menuScript))
	mux.HandleFunc("GET "+AuthDialogURL, serveAsset("auth-dialog.js", "text/javascript; charset=utf-8", authDialogScript))
	mux.HandleFunc("GET "+CommunityAccessURL, serveAsset("community-access.js", "text/javascript; charset=utf-8", communityAccessScript))
	mux.HandleFunc("GET "+NavigationProgressURL, serveAsset("navigation-progress.js", "text/javascript; charset=utf-8", navigationProgressScript))
	mux.HandleFunc("GET "+RealtimeURL, serveAsset("realtime.js", "text/javascript; charset=utf-8", realtimeScript))
	mux.HandleFunc("GET "+MemberAccountURL, serveAsset("member-account.js", "text/javascript; charset=utf-8", memberAccountScript))
	mux.HandleFunc("GET "+PrivatePanelURL, serveAsset("private-panel.js", "text/javascript; charset=utf-8", privatePanelScript))
	mux.HandleFunc("GET "+FeedLayoutURL, serveAsset("feed-layout.js", "text/javascript; charset=utf-8", feedScript))
	mux.HandleFunc("GET "+TopicComposerURL, serveAsset("topic-composer.js", "text/javascript; charset=utf-8", topicComposerScript))
	mux.HandleFunc("GET "+ThreadTimelineURL, serveAsset("thread-timeline.js", "text/javascript; charset=utf-8", timelineScript))
	mux.HandleFunc("GET "+ThreadScrollURL, serveAsset("thread-scroll.js", "text/javascript; charset=utf-8", threadScrollScript))
	mux.HandleFunc("GET "+ThreadRelatedURL, serveAsset("thread-related.js", "text/javascript; charset=utf-8", threadRelatedScript))
	mux.HandleFunc("GET "+ThreadReplyURL, serveAsset("thread-reply.js", "text/javascript; charset=utf-8", threadReplyScript))
	mux.HandleFunc("GET "+ReplyActionsURL, serveAsset("reply-actions.js", "text/javascript; charset=utf-8", replyActionsScript))
	mux.HandleFunc("GET "+ThreadShareURL, serveAsset("thread-share.js", "text/javascript; charset=utf-8", threadShareScript))
	mux.HandleFunc("GET "+ThreadReportURL, serveAsset("thread-report.js", "text/javascript; charset=utf-8", threadReportScript))
	mux.HandleFunc("GET "+ThreadHighlightURL, serveAsset("thread-highlight.js", "text/javascript; charset=utf-8", threadHighlightScript))
	mux.HandleFunc("GET "+ThreadMoveURL, serveAsset("thread-move.js", "text/javascript; charset=utf-8", threadMoveScript))
	mux.HandleFunc("GET "+ThreadQRCodeURL, serveAsset("qrcode-generator.mjs", "text/javascript; charset=utf-8", threadQRCodeScript))
	mux.HandleFunc("GET "+ActivityToastURL, serveAsset("activity-toast.js", "text/javascript; charset=utf-8", activityToastScript))
	mux.HandleFunc("GET "+AdminSettingsURL, serveAsset("admin-settings.js", "text/javascript; charset=utf-8", adminSettingsScript))
	mux.HandleFunc("GET "+LinkSettingsURL, serveAsset("link-settings.js", "text/javascript; charset=utf-8", linkSettingsScript))
	mux.HandleFunc("GET "+TrustReadingURL, serveAsset("trust-reading.js", "text/javascript; charset=utf-8", trustReadingScript))
	mux.HandleFunc("GET "+ProfileCoverURL, serveAsset("profile-cover.jpg", "image/jpeg", profileCover))
	mux.HandleFunc("GET "+LogoURL, serveAsset("logo.png", "image/png", logo))
	mux.HandleFunc("GET "+FaviconURL, serveAsset("favicon.png", "image/png", favicon))
	demoFiles, _ := fs.Sub(demoImages, "static/demo")
	mux.Handle("GET /assets/demo/{filename}", http.StripPrefix("/assets/demo/", http.FileServerFS(demoFiles)))
	avatarFiles, _ := fs.Sub(participantAvatars, "static/avatars")
	mux.HandleFunc("GET /assets/avatars/{filename}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFileFS(w, r, avatarFiles, r.PathValue("filename"))
	})
}

func serveAsset(name, contentType string, content []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		themes.ServeImmutableAsset(w, r, name, contentType, bytes.NewReader(content))
	}
}
