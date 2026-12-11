ALTER TABLE topics
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN deleted_by bigint REFERENCES users (id) ON DELETE SET NULL;

CREATE INDEX topics_deleted_idx ON topics (deleted_at, id DESC)
    WHERE deleted_at IS NOT NULL;

-- Keep the feed indexes aligned with the public-topic predicate. Existing
-- topics retain their rank and can still be restored by an administrator.
DROP INDEX IF EXISTS topics_feed_activity_idx;
CREATE INDEX topics_feed_activity_idx ON topics (
    COALESCE(feed_rank_at, last_activity_at) DESC, id DESC
) WHERE NOT is_hidden AND deleted_at IS NULL;

DROP INDEX IF EXISTS topics_node_feed_activity_idx;
CREATE INDEX topics_node_feed_activity_idx ON topics (
    node_id, COALESCE(feed_rank_at, last_activity_at) DESC, id DESC
) WHERE NOT is_hidden AND deleted_at IS NULL;
