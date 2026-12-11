package web

import (
	"nextbuf/internal/plugins/ads"
	"nextbuf/internal/plugins/aiagents"
	"nextbuf/internal/plugins/blackhouse"
	"nextbuf/internal/plugins/checkin"
	"nextbuf/internal/plugins/invite"
	"nextbuf/internal/plugins/markdown"
	"nextbuf/internal/plugins/onlineusers"
	"nextbuf/internal/plugins/verify"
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

	if data.AdminPage {
		add(data.Kind == "admin-ads", ads.StylesheetURL)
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
		add(data.Kind == "admin-shop" || shopEnabled(data.Site), shopStylesheetURL)
		add(data.CanManageBlackhouse(), blackhouse.StylesheetURL)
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
	return urls
}
