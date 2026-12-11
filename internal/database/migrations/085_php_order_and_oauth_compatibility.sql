ALTER TABLE epay_orders ADD COLUMN closed boolean NOT NULL DEFAULT false;
ALTER TABLE epay_orders ADD CONSTRAINT epay_orders_closed_unpaid_check CHECK (NOT closed OR paid_at IS NULL);
CREATE INDEX epay_orders_pending_merchant_idx ON epay_orders (merchant_id) WHERE paid_at IS NULL AND NOT closed;

ALTER TABLE epay_merchants ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE epay_merchants ADD COLUMN reject_reason text NOT NULL DEFAULT '';
ALTER TABLE epay_merchants ADD COLUMN currency text NOT NULL DEFAULT 'CNY';
ALTER TABLE epay_merchants ADD COLUMN updated_at timestamptz;
ALTER TABLE epay_notifications ADD COLUMN legacy_response text NOT NULL DEFAULT '';

ALTER TABLE oauth_subjects ADD COLUMN legacy_uid bigint CHECK (legacy_uid > 0);
ALTER TABLE oauth_clients ADD COLUMN description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 255);
ALTER TABLE oauth_clients ADD COLUMN min_trust integer NOT NULL DEFAULT 0 CHECK (min_trust BETWEEN 0 AND 4);
ALTER TABLE oauth_clients ADD COLUMN reject_reason text NOT NULL DEFAULT '' CHECK (char_length(reject_reason) <= 255);
ALTER TABLE oauth_clients ADD COLUMN updated_at timestamptz;
ALTER TABLE oauth_clients ADD COLUMN legacy_optional_pkce boolean NOT NULL DEFAULT false;
ALTER TABLE oauth_codes DROP CONSTRAINT oauth_codes_challenge_check;
ALTER TABLE oauth_codes ADD CHECK (challenge = '' OR length(challenge) = 43);

CREATE TABLE oauth_grants (
    client_id text NOT NULL,
    user_id bigint NOT NULL,
    scope text NOT NULL,
    created_at timestamptz,
    last_used_at timestamptz,
    revoked boolean NOT NULL DEFAULT false,
    PRIMARY KEY (client_id, user_id),
    FOREIGN KEY (client_id, user_id) REFERENCES oauth_subjects ON DELETE CASCADE
);
CREATE INDEX oauth_grants_user_idx ON oauth_grants (user_id, client_id);

-- Older Go releases recorded consent only through access tokens. Keep the latest scope
-- from usable tokens. Timestamps and revoked grants cannot be reconstructed from them.
INSERT INTO oauth_grants (client_id, user_id, scope)
SELECT DISTINCT ON (client_id, user_id) client_id, user_id, scope FROM oauth_tokens
WHERE expires_at > now()
ORDER BY client_id, user_id, expires_at DESC, hash;

-- Existing Go orders were checked at creation. Snapshot the approved origin for
-- new orders, and require review of the approved origin when importing PHP orders.
ALTER TABLE epay_orders ADD COLUMN callback_origin text;
