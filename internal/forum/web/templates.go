package web

import (
	"hash/crc32"
	"html/template"
	"strings"
	"time"

	"nextbuf/internal/forum/avatars"
	"nextbuf/internal/forum/media"
	"nextbuf/internal/forum/messages"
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
	"nextbuf/internal/themes/default"
)

var pageTemplates = loadPageTemplates()

func loadPageTemplates() *template.Template {
	pages := template.Must(defaulttheme.ParseTemplates(template.FuncMap{
		"adminForumPages":             func() []adminNavPage { return adminForumPages[:] },
		"adminUserPages":              func() []adminNavPage { return adminUserPages[:] },
		"stylesheet":                  func() string { return defaulttheme.StylesheetURL },
		"homeStylesheet":              func() string { return defaulttheme.HomeStylesheetURL },
		"communityAccessPage":         func() communityDocument { return communityAccessPage },
		"communityAccessScript":       func() string { return defaulttheme.CommunityAccessURL },
		"accountScript":               func() string { return defaulttheme.AccountMenuURL },
		"authDialogScript":            func() string { return defaulttheme.AuthDialogURL },
		"navigationProgressScript":    func() string { return defaulttheme.NavigationProgressURL },
		"realtimeScript":              func() string { return defaulttheme.RealtimeURL },
		"memberAccountScript":         func() string { return defaulttheme.MemberAccountURL },
		"feedScript":                  func() string { return defaulttheme.FeedLayoutURL },
		"topicComposerScript":         func() string { return defaulttheme.TopicComposerURL },
		"attachmentField":             postAttachmentField,
		"timelineScript":              func() string { return defaulttheme.ThreadTimelineURL },
		"threadScrollScript":          func() string { return defaulttheme.ThreadScrollURL },
		"threadRelatedScript":         func() string { return defaulttheme.ThreadRelatedURL },
		"threadReplyScript":           func() string { return defaulttheme.ThreadReplyURL },
		"replyActionsScript":          func() string { return defaulttheme.ReplyActionsURL },
		"threadShareScript":           func() string { return defaulttheme.ThreadShareURL },
		"threadReportScript":          func() string { return defaulttheme.ThreadReportURL },
		"threadHighlightScript":       func() string { return defaulttheme.ThreadHighlightURL },
		"threadMoveScript":            func() string { return defaulttheme.ThreadMoveURL },
		"topicHighlightPresets":       func() any { return topicHighlightPresets[:] },
		"topicHighlightAsset":         topicHighlightAsset,
		"reportCategories":            func() []reportCategory { return reportCategories[:] },
		"threadQRCodeScript":          func() string { return defaulttheme.ThreadQRCodeURL },
		"activityToastScript":         func() string { return defaulttheme.ActivityToastURL },
		"adminSettingsScript":         func() string { return defaulttheme.AdminSettingsURL },
		"blackhousePath":              func() string { return blackhouse.Path },
		"blackhouseManagePath":        blackhouseManagePath,
		"blackhouseStylesheet":        func() string { return blackhouse.StylesheetURL },
		"blackhouseScript":            func() string { return blackhouse.ScriptURL },
		"aiAgentsAdminStylesheet":     func() string { return aiagents.AdminStylesheetURL },
		"inviteAdminStylesheet":       func() string { return invite.AdminStylesheetURL },
		"verificationPath":            func() string { return verify.Path },
		"verificationApplyPath":       func() string { return verify.ApplyPath },
		"verificationRecordsPath":     func() string { return verify.RecordsPath },
		"verificationDirectoryPath":   func() string { return verify.DirectoryPath },
		"verificationStylesheet":      func() string { return verify.StylesheetURL },
		"verificationBadgeStylesheet": func() string { return verify.BadgeStylesheetURL },
		"verificationAdminStylesheet": func() string { return verify.AdminStylesheetURL },
		"promotionStylesheet":         func() string { return ads.StylesheetURL },
		"promotionPortalScript":       func() string { return ads.PortalScriptURL },
		"adPlacementScript":           func() string { return ads.PlacementScriptURL },
		"oauthStylesheet":             func() string { return oauth.StylesheetURL },
		"oauthPortalScript":           func() string { return oauth.PortalScriptURL },
		"oauthDocsPath":               func() string { return oauth.DocsPath },
		"payPath":                     func() string { return pay.Path },
		"payOrdersPath":               func() string { return pay.OrdersPath },
		"payDocsPath":                 func() string { return pay.DocsPath },
		"payCashierPath":              func() string { return pay.CashierPath },
		"payStylesheet":               func() string { return pay.StylesheetURL },
		"payPortalScript":             func() string { return pay.PortalScriptURL },
		"tipStylesheet":               func() string { return tip.StylesheetURL },
		"tipScript":                   func() string { return tip.ScriptURL },
		"restrictionBadge":            restrictionBadge,
		"lotteryDetailScript":         func() string { return postenhance.LotteryDetailScriptURL },
		"activityPanelsStyle":         func() string { return postenhance.ActivityPanelsStylesheetURL },
		"lotteryDateTimeScript":       func() string { return postenhance.LotteryDateTimeScriptURL },
		"lotteryDateTimeStyle":        func() string { return postenhance.LotteryDateTimeStylesheetURL },
		"topicActionPath":             topicActionPath,
		"linkSettingsScript":          func() string { return defaulttheme.LinkSettingsURL },
		"trustReadingScript":          func() string { return defaulttheme.TrustReadingURL },
		"automaticCheckInScript":      func() string { return checkin.AutomaticScriptURL },
		"checkInDialogScript":         func() string { return checkin.DialogScriptURL },
		"checkInStylesheet":           func() string { return checkin.StylesheetURL },
		"markdownStylesheet":          func() string { return markdown.StylesheetURL },
		"verifiedAvatar":              verifiedAvatar,
		"markdownScript":              func() string { return markdown.ScriptURL },
		"markdownPreviewPath":         func() string { return markdownPreviewPath },
		"markdownEditablePath":        func() string { return markdownEditablePath },
		"markdownMentionsPath":        func() string { return markdownMentionsPath },
		"markdownRichScript":          func() string { return markdown.RichScriptURL },
		"onlineUsersStylesheet":       func() string { return onlineusers.StylesheetURL },
		"onlineUsersScript":           func() string { return onlineusers.ScriptURL },
		"onlineUsersPingPath":         func() string { return onlineusers.PingPath },
		"userCardStylesheet":          func() string { return usercard.StylesheetURL },
		"userCardScript":              func() string { return usercard.ScriptURL },
		"userCardPath":                func() string { return usercard.Path },
		"renderPostBody":              markdown.Render,
		"renderReadingBody":           renderReadingBody,
		"cardImages":                  cardImages,
		"postPageSize":                func() int { return topics.PostPageSize },
		"authURL":                     authURL,
		"topicSnippet":                topicSnippet,
		"themeFragment":               themeFragment,
		"memberAvatar":                memberAvatar,
		"memberUID":                   memberUID,
		"replyLikesMenu":              func(count int64, url string) replyLikesMenuData { return replyLikesMenuData{Count: count, URL: url} },
		"threadShareMenu":             threadShareMenu,
		"topicParticipantAvatar":      topicParticipantAvatar,
		"colorIndex":                  colorIndex,
		"nodeLogoURL":                 topics.NodeLogoURL,
		"number":                      func(i int) int { return i + 1 },
		"wealthNumber":                wealthNumber,
		"activityBars":                activityBars,
		"dateTime":                    dateTime,
		"privateInboxPath":            func() string { return messages.Path },
		"privatePanelPath":            func() string { return privatePanelPath },
		"privatePanelScript":          func() string { return defaulttheme.PrivatePanelURL },
		"shopLabel":                   shop.Label,
		"shopNumberCategory":          shop.NumberCategoryLabel,
		"shopStock":                   func(p shop.Product) int { return p.Stock - p.Sold },
		"shopRequestKey":              shopRequestKey,
		"shopExpires":                 func(s timeSettings, t *time.Time) string { return s.Absolute(*t) },
		"payReady":                    payReady,
		"oauthReady":                  oauthReady,
	}))
	template.Must(pages.ParseFS(checkin.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(markdown.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(blackhouse.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(onlineusers.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(invite.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(aiagents.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(usercard.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(verify.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(tip.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(postenhance.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(shop.Files, "templates/*.html"))
	template.Must(pages.ParseFS(ads.Files, "templates/*.html"))
	template.Must(pages.ParseFS(oauth.Templates, "templates/*.html"))
	template.Must(pages.ParseFS(pay.Templates, "templates/*.html"))
	return pages
}

func topicSnippet(body string) string {
	characters := []rune(body)
	if len(characters) <= 240 {
		return strings.TrimSpace(body)
	}
	return strings.TrimSpace(string(characters[:240])) + "…"
}

type avatarView struct {
	URL, Class, Frame string
	Size              int
	Online            bool
	Verification      verify.Badge
}

func verifiedAvatar(avatar avatarView, badge verify.Badge, enabled bool) avatarView {
	if enabled {
		avatar.Verification = badge
	}
	return avatar
}

type uidView struct {
	ID   int64
	Gold bool
}

func memberUID(id int64, gold bool) uidView {
	return uidView{ID: id, Gold: gold}
}

func memberAvatar(username, _, key string, size int, class, frame string, online ...bool) avatarView {
	return avatarView{
		URL: avatarURL(username, key), Size: size, Class: class, Frame: frame,
		Online: len(online) > 0 && online[0],
	}
}

func (u sessionUser) Avatar(size int, online ...bool) avatarView {
	if u.ID == 0 {
		return avatarView{Size: size}
	}
	return memberAvatar(u.Username, u.Name, u.AvatarKey, size, "", "", online...)
}

type participantAvatarView struct {
	Username, Label, URL string
	Avatar               avatarView
}

func topicParticipantAvatar(site siteSettings, username, label string, avatar avatarView) participantAvatarView {
	participant := participantAvatarView{Username: username, Label: label, Avatar: avatar}
	if site.UserCardEnabled {
		participant.URL = site.Links.UserPath(username)
	}
	return participant
}

func colorIndex(key string) uint32 {
	return crc32.ChecksumIEEE([]byte(key)) % 6
}

func avatarURL(username, key string) string {
	if key != "" {
		return media.UploadURLPrefix + key
	}
	return avatars.DefaultURL(username)
}

func dateTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

type activityBar struct {
	Label  string
	Date   string
	Count  int64
	Height int64
	Today  bool
}

func activityBars(stats topics.CommunityStats) []activityBar {
	counts := stats.DailyTopics
	var peak int64 = 1
	for _, count := range counts {
		peak = max(peak, count)
	}
	weekdays := [...]string{"日", "一", "二", "三", "四", "五", "六"}
	bars := make([]activityBar, len(counts))
	for i, count := range counts {
		date := stats.ActivityDate.AddDate(0, 0, i+1-len(counts))
		bar := activityBar{Label: weekdays[date.Weekday()], Date: date.Format("01-02"), Count: count, Height: count * 36 / peak}
		if i == len(counts)-1 {
			bar.Today, bar.Label = true, "今"
		}
		bars[i] = bar
	}
	return bars
}
