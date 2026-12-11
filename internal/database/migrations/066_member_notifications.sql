CREATE TABLE member_security_notifications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    title text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    read_at timestamptz
);
CREATE INDEX member_security_notifications_inbox_idx ON member_security_notifications (user_id, created_at DESC);

CREATE TABLE user_follow_notifications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    follower_id bigint NOT NULL,
    followed_id bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    read_at timestamptz,
    UNIQUE (follower_id, followed_id),
    FOREIGN KEY (follower_id, followed_id) REFERENCES user_follows ON DELETE CASCADE
);
CREATE INDEX user_follow_notifications_inbox_idx ON user_follow_notifications (followed_id, created_at DESC);

CREATE TABLE member_notification_mail_state (
    user_id bigint PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    enabled_at timestamptz,
    next_attempt_at timestamptz NOT NULL DEFAULT '-infinity',
    last_batch_at timestamptz,
    last_digest_at timestamptz,
    last_test_at timestamptz
);
CREATE INDEX member_notification_mail_due_idx ON member_notification_mail_state (next_attempt_at, user_id);

CREATE TABLE member_notification_mail_deliveries (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    kind text NOT NULL,
    notification_id bigint NOT NULL,
    PRIMARY KEY (user_id, kind, notification_id)
);

-- Keep the stored opt-in of existing accounts. Start delivery with new activity.
INSERT INTO member_notification_mail_state (user_id, enabled_at)
SELECT id, clock_timestamp() FROM users WHERE member_preferences->'notification_email' = 'true'::jsonb;
