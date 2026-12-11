ALTER TABLE users ADD COLUMN legacy_recovery_email_hash bytea;

-- Match the address carried over by the completed PHP core import.
UPDATE users u SET legacy_recovery_email_hash = sha256(convert_to(u.email, 'UTF8'))
FROM php_legacy.source_rows src
WHERE src.table_name = 'bbs_user'
    AND EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'core')
    AND u.id::text = src.payload::jsonb->>'uid'
    AND u.username = lower(src.payload::jsonb->>'username')
    AND u.email = lower(src.payload::jsonb->>'email')
    AND u.email <> '' AND u.email_verified_at IS NULL
    AND u.account_closed_at IS NULL AND NOT u.is_bot;

CREATE TABLE pending_password_resets (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    email text NOT NULL,
    email_verified_at timestamptz,
    credential_hash bytea NOT NULL CHECK (octet_length(credential_hash) = 32),
    requested_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    expires_at timestamptz NOT NULL
);

CREATE INDEX pending_password_resets_user_idx ON pending_password_resets (user_id, requested_at);
CREATE INDEX pending_password_resets_expiry_idx ON pending_password_resets (expires_at);
