CREATE TABLE topic_notification_preferences (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    topic_id bigint NOT NULL REFERENCES topics ON DELETE CASCADE,
    level text NOT NULL CHECK (level IN ('watching', 'tracking', 'muted')),
    tracking_since timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (user_id, topic_id)
);

CREATE INDEX topic_watchers_idx ON topic_notification_preferences (topic_id, user_id)
    WHERE level = 'watching';
