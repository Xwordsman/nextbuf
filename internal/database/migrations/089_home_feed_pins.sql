CREATE INDEX topics_home_pinned_activity_idx ON topics (
    is_pinned DESC, COALESCE(feed_rank_at, last_activity_at) DESC, id DESC
) WHERE NOT is_hidden AND deleted_at IS NULL;

CREATE INDEX topics_home_pinned_created_idx ON topics (
    is_pinned DESC, created_at DESC, id DESC
) WHERE NOT is_hidden AND deleted_at IS NULL;
