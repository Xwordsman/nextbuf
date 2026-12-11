CREATE TABLE reply_notifications (
    post_id bigint PRIMARY KEY REFERENCES posts (id) ON DELETE CASCADE,
    recipient_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    read_at timestamptz
);

CREATE INDEX reply_notifications_inbox_idx ON reply_notifications (recipient_id, post_id DESC);
CREATE INDEX reply_notifications_unread_idx ON reply_notifications (recipient_id) WHERE read_at IS NULL;
