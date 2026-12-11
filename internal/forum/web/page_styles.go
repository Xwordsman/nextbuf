package web

import (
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
	defaulttheme "nextbuf/internal/themes/default"
)

func (data view) PageStyles() []string {
	var urls []string
	link := func(url string) {
		if url != "" {
			urls = append(urls, url)
		}
	}
	add := func(enabled bool, url string) {
		if enabled {
			link(url)
		}
	}

	if !data.IsAuthPage() {
		add(data.IsHomeFeed(), defaulttheme.HomeStylesheetURL)
		add(data.Site.Verification.Enabled && !data.AdminPage, verify.BadgeStylesheetURL)
		add(data.IsAdsPage() || data.Kind == "admin-ads" || data.Site.Ads.Enabled && (data.Kind == "list" || data.Kind == "thread"), ads.StylesheetURL)
		if data.IsVerificationPage() {
			link(verify.StylesheetURL)
		}
		if data.IsPayPortal() {
			link(pay.StylesheetURL)
		}
		if data.IsOAuthPortal() {
			link(oauth.StylesheetURL)
		}
		switch data.Kind {
		case "admin-verification", "admin-verification-review":
			link(verify.AdminStylesheetURL)
		case "admin-ai-agents":
			link(aiagents.AdminStylesheetURL)
		case "admin-invite":
			link(invite.AdminStylesheetURL)
		}
		add(data.Site.Open && data.Site.CheckIn.Enabled && data.Kind != "maintenance", checkin.StylesheetURL)
		if data.ShowMarkdownStyles() || data.CommunityBody != "" {
			link(markdown.StylesheetURL)
		}
		if data.ShowMarkdownEditor() {
			link(data.Site.Markdown.ColorStylesheet())
		}
		add(data.ShowOnlineUsers, onlineusers.StylesheetURL)
		link(data.Site.OnlineUsers.DotStylesheet())
		if data.Kind == "thread" {
			switch data.Enhancement.Config.Kind {
			case "poll", "bounty", "lottery", "redpacket":
				link(postenhance.ActivityPanelsStylesheetURL)
			}
		}
		add(data.Site.Open && data.Site.UserCardEnabled && !data.AdminPage && data.Kind != "maintenance", usercard.StylesheetURL)
		if data.Kind == "admin-shop" || shopEnabled(data.Site) {
			link("/assets/plugins/shop/shop.css")
		}
	}
	link(data.AppearanceCSS)
	switch data.Kind {
	case "thread":
		color := data.Topic.HighlightColor
		if !data.Topic.Highlighted {
			color = data.ShopHighlights[data.Topic.ID]
		}
		link(topicHighlightAsset(color))
	case "thread-management":
		if data.ThreadManagement.Action == "highlight" {
			link(topicHighlightAsset(data.ThreadManagement.Highlight.PreviewColor()))
		}
	}
	if !data.IsAuthPage() {
		switch data.Kind {
		case "blackhouse", "blackhouse-manage", "list", "thread", "profile":
			link(blackhouse.StylesheetURL)
		default:
			add(data.CanManageBlackhouse(), blackhouse.StylesheetURL)
		}
		add(data.Kind == "tip" || data.Kind == "thread" && data.ShowTipTotals(), tip.StylesheetURL)
	}
	return urls
}
