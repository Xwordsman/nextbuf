ALTER TABLE site_settings ADD COLUMN registration_settings jsonb NOT NULL DEFAULT '{
    "open": true, "email_mode": "any", "min_username": 3, "max_username": 32
}';

ALTER TABLE users
    ADD COLUMN email text UNIQUE,
    ADD COLUMN gmail_key text,
    ADD COLUMN email_verified_at timestamptz,
    ADD COLUMN copper_balance integer NOT NULL DEFAULT 0 CHECK (copper_balance >= 0),
    ADD COLUMN registration_ip inet;

CREATE INDEX users_gmail_key_idx ON users (gmail_key) WHERE gmail_key IS NOT NULL;
CREATE INDEX users_registration_ip_idx ON users (registration_ip, registered_at) WHERE registration_ip IS NOT NULL;

CREATE TABLE pending_registrations (
    token_hash bytea PRIMARY KEY,
    username text NOT NULL UNIQUE,
    email text NOT NULL UNIQUE,
    gmail_key text,
    registration_ip inet NOT NULL,
    next_path text NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX pending_registrations_gmail_key_idx ON pending_registrations (gmail_key) WHERE gmail_key IS NOT NULL;
CREATE INDEX pending_registrations_ip_idx ON pending_registrations (registration_ip, expires_at);
CREATE INDEX pending_registrations_expiry_idx ON pending_registrations (expires_at);
