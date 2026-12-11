ALTER TABLE site_settings ADD COLUMN oauth_enabled boolean NOT NULL DEFAULT false;
ALTER TABLE site_settings ADD COLUMN oauth_email_enabled boolean NOT NULL DEFAULT false;

CREATE TABLE oauth_clients (
    id text PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    name text NOT NULL,
    redirect_uris text[] NOT NULL CHECK (cardinality(redirect_uris) BETWEEN 1 AND 10),
    scopes text[] NOT NULL CHECK (scopes <@ ARRAY['openid','profile','email'] AND cardinality(scopes) > 0),
    secret_hash bytea NOT NULL CHECK (octet_length(secret_hash) = 32),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','rejected','disabled','withdrawn')),
    created_at timestamptz NOT NULL DEFAULT now(),
    revision bigint NOT NULL DEFAULT 1
);
CREATE INDEX oauth_clients_owner_idx ON oauth_clients (owner_id, created_at DESC);

CREATE TABLE oauth_subjects (
    client_id text NOT NULL REFERENCES oauth_clients ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    subject text NOT NULL,
    PRIMARY KEY (client_id, user_id),
    UNIQUE (client_id, subject)
);
CREATE INDEX oauth_subjects_user_idx ON oauth_subjects (user_id, client_id);

CREATE TABLE oauth_codes (
    hash bytea PRIMARY KEY,
    client_id text NOT NULL,
    user_id bigint NOT NULL,
    issuer text NOT NULL,
    redirect_uri text NOT NULL,
    scope text NOT NULL,
    nonce text NOT NULL,
    challenge text NOT NULL CHECK (length(challenge) = 43),
    expires_at timestamptz NOT NULL,
    FOREIGN KEY (client_id, user_id) REFERENCES oauth_subjects ON DELETE CASCADE
);
CREATE INDEX oauth_codes_account_idx ON oauth_codes (client_id, user_id);
CREATE INDEX oauth_codes_expiry_idx ON oauth_codes (expires_at);

CREATE TABLE oauth_tokens (
    hash bytea PRIMARY KEY,
    client_id text NOT NULL,
    user_id bigint NOT NULL,
    issuer text NOT NULL,
    scope text NOT NULL,
    expires_at timestamptz NOT NULL,
    FOREIGN KEY (client_id, user_id) REFERENCES oauth_subjects ON DELETE CASCADE
);
CREATE INDEX oauth_tokens_account_idx ON oauth_tokens (client_id, user_id);
CREATE INDEX oauth_tokens_expiry_idx ON oauth_tokens (expires_at);

CREATE TABLE oauth_signing_keys (
    kid text PRIMARY KEY,
    private_key bytea,
    modulus text NOT NULL,
    exponent text NOT NULL,
    retired_until timestamptz,
    CHECK ((private_key IS NULL) = (retired_until IS NOT NULL))
);
CREATE UNIQUE INDEX oauth_active_key_idx ON oauth_signing_keys ((true)) WHERE private_key IS NOT NULL;
