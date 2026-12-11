package web

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"

	"nextbuf/internal/forum/topics"
)

const (
	feedStatsTTL       = 30 * time.Second
	feedStatsCacheWait = 50 * time.Millisecond
)

func (app *web) feedStats(ctx context.Context, zone string) (topics.CommunityStats, error) {
	if app.cache == nil {
		return topics.Stats(ctx, app.store.pool, zone)
	}
	key := "nextbuf:feed-stats:v1:" + zone

	readCtx, cancelRead := context.WithTimeout(ctx, feedStatsCacheWait)
	cached, cacheErr := app.cache.Get(readCtx, key).Bytes()
	cancelRead()
	if cacheErr == nil {
		var stats *topics.CommunityStats
		if err := json.Unmarshal(cached, &stats); err == nil && stats != nil {
			return *stats, nil
		}
	} else if cacheErr != redis.Nil {
		return topics.Stats(ctx, app.store.pool, zone)
	}

	stats, err := topics.Stats(ctx, app.store.pool, zone)
	if err != nil {
		return stats, err
	}
	data, err := json.Marshal(stats)
	if err == nil {
		writeCtx, cancelWrite := context.WithTimeout(ctx, feedStatsCacheWait)
		_ = app.cache.Set(writeCtx, key, data, feedStatsTTL).Err()
		cancelWrite()
	}
	return stats, nil
}
