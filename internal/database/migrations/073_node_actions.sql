CREATE TABLE node_bookmarks (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    node_id bigint NOT NULL REFERENCES nodes ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (user_id, node_id)
);
CREATE INDEX node_bookmarks_node_idx ON node_bookmarks (node_id);

CREATE TABLE node_reports (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id bigint NOT NULL REFERENCES nodes ON DELETE CASCADE,
    reporter_id bigint NOT NULL REFERENCES users,
    kind text NOT NULL CHECK (kind IN ('spam', 'inappropriate', 'other')),
    reason text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 500),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    resolved_at timestamptz,
    resolved_by bigint REFERENCES users,
    resolution text CHECK (resolution IN ('confirmed', 'dismissed')),
    UNIQUE (node_id, reporter_id),
    CHECK ((resolved_at IS NULL) = (resolved_by IS NULL) AND
           (resolved_at IS NULL) = (resolution IS NULL))
);
CREATE INDEX node_reports_queue_idx ON node_reports ((resolved_at IS NOT NULL), id DESC);
CREATE INDEX node_reports_reporter_idx ON node_reports (reporter_id, created_at DESC);

ALTER TABLE topics ADD COLUMN is_node_pinned boolean NOT NULL DEFAULT false;
CREATE INDEX topics_node_pinned_idx ON topics (node_id, created_at DESC, id DESC) WHERE is_node_pinned;
