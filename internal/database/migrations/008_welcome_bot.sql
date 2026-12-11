ALTER TABLE users
    ADD COLUMN is_bot boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT bot_has_no_credentials CHECK (NOT is_bot OR (password_hash IS NULL AND NOT is_admin));

ALTER TABLE site_settings
    ADD COLUMN welcome_bot_user_id bigint REFERENCES users (id),
    ADD COLUMN welcome_bot_enabled boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT enabled_welcome_bot_has_user CHECK (NOT welcome_bot_enabled OR welcome_bot_user_id IS NOT NULL);

ALTER TABLE forum_events
    ADD COLUMN source text NOT NULL DEFAULT 'member' CHECK (source IN ('member', 'app'));

CREATE TABLE forum_event_deliveries (
    subscriber text NOT NULL,
    event_id bigint NOT NULL REFERENCES forum_events (id),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'completed', 'skipped', 'failed')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (subscriber, event_id)
);

CREATE INDEX forum_event_deliveries_pending_idx
    ON forum_event_deliveries (subscriber, next_attempt_at, event_id) WHERE status = 'pending';
