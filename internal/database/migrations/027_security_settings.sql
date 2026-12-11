ALTER TABLE site_settings
    ADD COLUMN security_settings jsonb NOT NULL DEFAULT '{"login_limit":5,"word_action":"mask","text_mode":"escaped","captcha":"off"}',
    ADD COLUMN blocked_ips inet[] NOT NULL DEFAULT '{}',
    ADD COLUMN admin_entry_hash text NOT NULL DEFAULT '',
    ADD COLUMN admin_entry_version bigint NOT NULL DEFAULT 0;

ALTER TABLE auth_sessions
    ADD COLUMN admin_entry_version bigint NOT NULL DEFAULT 0,
    ADD COLUMN admin_totp_version bigint NOT NULL DEFAULT 0;

CREATE SEQUENCE admin_entry_versions;

CREATE TABLE admin_totp (
    user_id bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    secret bytea NOT NULL CHECK (octet_length(secret) = 20),
    version bigint NOT NULL DEFAULT 1,
    last_step bigint NOT NULL,
    recovery_codes bytea[] NOT NULL
);

CREATE TABLE auth_attempts (
    scope text NOT NULL,
    subject text NOT NULL,
    failures integer NOT NULL CHECK (failures > 0),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (scope, subject)
);
CREATE INDEX auth_attempts_expiry_idx ON auth_attempts (expires_at);

CREATE TABLE content_reviews (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    author_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('topic', 'reply', 'edit')),
    submission text NOT NULL,
    topic_id bigint REFERENCES topics (id) ON DELETE CASCADE,
    payload jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    resolved_at timestamptz,
    resolved_by bigint REFERENCES users (id),
    resolution text CHECK (resolution IN ('approved', 'rejected')),
    UNIQUE (author_id, kind, submission)
);
CREATE INDEX content_reviews_pending_idx ON content_reviews (id) WHERE resolved_at IS NULL;

ALTER TABLE uploads ADD COLUMN content_review_id bigint REFERENCES content_reviews (id) ON DELETE SET NULL;
CREATE INDEX uploads_content_review_idx ON uploads (content_review_id) WHERE content_review_id IS NOT NULL;
