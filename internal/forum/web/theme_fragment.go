package web

import (
	"html/template"

	"nextbuf/internal/forum/topics"
	"nextbuf/internal/themes"
)

func themeFragment(bundle *themes.Bundle, assets, slot string, topic topics.Topic, site siteSettings, newTab bool) template.HTML {
	if !bundle.HasFragment(slot) {
		return ""
	}
	topicURL := site.Links.TopicPath(topic.ID)
	if slot != themes.TopicHeader && topic.MatchedReply > 0 {
		topicURL = site.Links.ReplyLocation(topic.ID, topic.MatchedReply)
	}
	data := themes.Topic{
		Title: topic.Title, TopicURL: topicURL, Author: topic.Author, AuthorURL: site.Links.UserPath(topic.Username),
		AvatarURL: avatarURL(topic.Username, topic.AvatarKey), Node: topic.NodeName, NodeURL: site.Links.NodePath(topic.NodeSlug),
		Created: site.Time.Display(topic.CreatedAt), CreatedISO: dateTime(topic.CreatedAt), Excerpt: topicSnippet(topic.Preview),
		Replies: topic.ReplyCount, Views: topic.ViewCount, Featured: topic.Featured,
		Assets: assets,
	}
	if topic.LastReplyAt != nil {
		data.LastReply = site.Time.Display(*topic.LastReplyAt)
		data.LastReplyISO = dateTime(*topic.LastReplyAt)
		data.LastReplyAuthor = topic.LastReplyAuthor
	}
	output, _ := bundle.Render(slot, data, newTab)
	return output
}
