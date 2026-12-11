CREATE TABLE node_notification_preferences (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    node_id bigint NOT NULL REFERENCES nodes ON DELETE CASCADE,
    level text NOT NULL CHECK (level IN ('all', 'hot', 'off')),
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (user_id, node_id)
);
CREATE INDEX node_notification_preferences_node_idx ON node_notification_preferences (node_id);
