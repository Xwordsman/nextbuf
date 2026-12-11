ALTER TABLE topics ADD COLUMN feed_rank_at timestamptz;

CREATE INDEX topics_feed_activity_idx ON topics (
    COALESCE(feed_rank_at, last_activity_at) DESC, id DESC
) WHERE NOT is_hidden;
CREATE INDEX topics_node_feed_activity_idx ON topics (
    node_id, COALESCE(feed_rank_at, last_activity_at) DESC, id DESC
) WHERE NOT is_hidden;

-- The ledger retains the original references and daily limits after a purge.
ALTER TABLE point_entries
    DROP CONSTRAINT point_entries_topic_id_fkey,
    DROP CONSTRAINT point_entries_post_id_fkey;

ALTER TABLE uploads ADD COLUMN delete_after timestamptz;
CREATE INDEX uploads_pending_deletion_idx ON uploads (delete_after, key) WHERE delete_after IS NOT NULL;
