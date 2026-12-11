package web

import (
	"context"
	"log/slog"
	"slices"

	"nextbuf/internal/forum/topics"
)

type relatedTopicGroup struct {
	Key, Label, MoreURL string
	Batches             [][]topics.RelatedTopic
}

func (data view) ThreadNodeTopics() []topics.RelatedTopic {
	for _, group := range data.RelatedTopics {
		if group.Key == "node" && len(group.Batches) > 0 {
			batch := group.Batches[0]
			return batch[:min(3, len(batch))]
		}
	}
	return nil
}

func (app *web) relatedTopics(ctx context.Context, topic topics.Topic, actor sessionUser, site siteSettings) []relatedTopicGroup {
	const batchSize = 5
	items, err := topics.Related(ctx, app.store.pool, topic, actor.ID, 2*batchSize)
	if err != nil {
		slog.WarnContext(ctx, "load related topics", "topic", topic.ID, "error", err)
		return nil
	}
	byGroup := make(map[string][]topics.RelatedTopic)
	for _, item := range items {
		byGroup[item.Group] = append(byGroup[item.Group], item)
	}
	groups := []relatedTopicGroup{
		{Key: "recommended", Label: "相关推荐", MoreURL: "/latest"},
		{Key: "node", Label: topic.NodeName, MoreURL: site.Links.NodePath(topic.NodeSlug)},
		{Key: "weekly", Label: "本周热门", MoreURL: feedPath("/", "hot")},
	}
	for i := range groups {
		for batch := range slices.Chunk(byGroup[groups[i].Key], batchSize) {
			groups[i].Batches = append(groups[i].Batches, batch)
		}
	}
	return slices.DeleteFunc(groups, func(group relatedTopicGroup) bool { return len(group.Batches) == 0 })
}
