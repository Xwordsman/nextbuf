ALTER TABLE users
    ADD COLUMN profile_title text NOT NULL DEFAULT '' CHECK (char_length(profile_title) <= 40),
    ADD COLUMN last_login_at timestamptz,
    ADD COLUMN last_login_ip inet,
    ADD COLUMN admin_edit_revision bigint NOT NULL DEFAULT 0;

CREATE INDEX users_last_login_ip_idx ON users (last_login_ip) WHERE last_login_ip IS NOT NULL;
CREATE INDEX auth_sessions_user_idx ON auth_sessions (user_id);

CREATE TABLE admin_user_edits (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    revision bigint NOT NULL,
    actor_id bigint NOT NULL REFERENCES users,
    changed_fields text[] NOT NULL,
    point_delta bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (user_id, revision)
);
