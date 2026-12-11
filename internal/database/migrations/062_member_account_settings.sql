ALTER TABLE auth_sessions
    ADD COLUMN device_id bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    ADD COLUMN signed_in_at timestamptz,
    ADD COLUMN signed_in_ip inet,
    ADD COLUMN user_agent text NOT NULL DEFAULT '';

ALTER TABLE admin_totp ADD COLUMN member_enabled boolean NOT NULL DEFAULT false;

ALTER TABLE users ADD COLUMN account_closed_at timestamptz,
    ADD CONSTRAINT closed_accounts_are_members CHECK (account_closed_at IS NULL OR admin_group_id = 1);

CREATE TABLE pending_member_emails (
    user_id bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    email text NOT NULL,
    token_hash bytea NOT NULL CHECK (octet_length(token_hash) = 32),
    requested_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    expires_at timestamptz NOT NULL
);
