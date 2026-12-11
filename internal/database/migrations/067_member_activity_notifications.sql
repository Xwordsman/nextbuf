CREATE TABLE member_like_notifications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    recipient_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    post_id bigint NOT NULL,
    user_id bigint NOT NULL,
    kind text NOT NULL DEFAULT 'like' CHECK (kind = 'like'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    read_at timestamptz,
    UNIQUE (post_id, kind, user_id),
    FOREIGN KEY (post_id, kind, user_id) REFERENCES reply_reactions ON DELETE CASCADE
);
CREATE INDEX member_like_notifications_inbox_idx ON member_like_notifications (recipient_id, created_at DESC);

ALTER TABLE post_enhancement_members ADD COLUMN packet_notification_at timestamptz;
CREATE INDEX post_enhancement_members_packet_notifications_idx ON post_enhancement_members (user_id, packet_notification_at DESC)
    WHERE packet_notification_at IS NOT NULL;

ALTER TABLE trust_level_changes ADD COLUMN notify boolean NOT NULL DEFAULT false, ADD COLUMN read_at timestamptz;
ALTER TABLE trust_level_changes ALTER COLUMN notify SET DEFAULT true;
CREATE INDEX trust_level_changes_notifications_idx ON trust_level_changes (user_id, changed_at DESC)
    WHERE notify AND level <> previous_level;
