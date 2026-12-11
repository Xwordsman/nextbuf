CREATE TABLE legacy_member_notifications (
    id bigint PRIMARY KEY,
    recipient_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    sender_id bigint REFERENCES users ON DELETE SET NULL,
    topic_id bigint REFERENCES topics ON DELETE SET NULL,
    post_id bigint REFERENCES posts ON DELETE SET NULL,
    kind smallint NOT NULL CHECK (kind BETWEEN 0 AND 8),
    created_at timestamptz NOT NULL,
    read_at timestamptz,
    note text NOT NULL
);
CREATE INDEX legacy_member_notifications_inbox_idx ON legacy_member_notifications
    (recipient_id, created_at DESC, id DESC);

ALTER TABLE badge_grants ADD COLUMN imported boolean NOT NULL DEFAULT false;
ALTER TABLE post_tips ADD COLUMN imported boolean NOT NULL DEFAULT false;
