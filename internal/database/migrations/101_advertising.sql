ALTER TABLE site_settings ADD COLUMN ads_settings jsonb NOT NULL DEFAULT '{}';

CREATE TABLE ad_creatives (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 80),
    description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 240),
    destination text NOT NULL,
    image bytea,
    image_type text NOT NULL DEFAULT '',
    CHECK ((image IS NULL AND image_type = '') OR (image IS NOT NULL AND octet_length(image) <= 2097152
        AND image_type IN ('image/png', 'image/jpeg', 'image/webp')))
);

CREATE TABLE ad_campaigns (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('banner', 'square', 'text', 'feed', 'partner')),
    status text NOT NULL CHECK (status IN ('pending', 'approved', 'rejected', 'live', 'paused')),
    price bigint NOT NULL CHECK (price >= 0),
    duration integer NOT NULL CHECK (duration BETWEEN 1 AND 366),
    approved_id bigint REFERENCES ad_creatives,
    pending_id bigint REFERENCES ad_creatives,
    starts_at timestamptz,
    ends_at timestamptz,
    requested_start timestamptz,
    review_note text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    CHECK (approved_id IS NOT NULL OR pending_id IS NOT NULL),
    CHECK (starts_at IS NULL AND ends_at IS NULL OR starts_at IS NOT NULL AND ends_at > starts_at)
);
CREATE INDEX ad_campaigns_owner_idx ON ad_campaigns (owner_id, id DESC);
CREATE INDEX ad_campaigns_active_idx ON ad_campaigns (kind, starts_at, ends_at) WHERE status = 'live';
CREATE INDEX ad_campaigns_approved_idx ON ad_campaigns (approved_id) WHERE approved_id IS NOT NULL;
CREATE INDEX ad_campaigns_pending_idx ON ad_campaigns (pending_id) WHERE pending_id IS NOT NULL;

CREATE TABLE ad_statistics (
    campaign_id bigint REFERENCES ad_campaigns ON DELETE CASCADE,
    placement text CHECK (placement IN ('home-sidebar', 'node-sidebar', 'topic-sidebar', 'home-feed', 'node-feed', 'topic-post')),
    impressions bigint NOT NULL DEFAULT 0,
    clicks bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (campaign_id, placement)
);

ALTER TABLE point_entries ADD COLUMN ad_campaign_id bigint REFERENCES ad_campaigns ON DELETE SET NULL;
CREATE UNIQUE INDEX point_entries_ad_campaign_idx ON point_entries (ad_campaign_id) WHERE ad_campaign_id IS NOT NULL;
DO $$
DECLARE previous_check text;
BEGIN
    SELECT pg_get_expr(conbin, conrelid) INTO STRICT previous_check
    FROM pg_constraint WHERE conrelid = 'point_entries'::regclass AND conname = 'point_entries_source_check';
    ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
    EXECUTE format('ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
        CASE WHEN kind = ''ad_purchase'' THEN amount < 0 AND counterparty_id IS NULL AND topic_id IS NULL
            AND post_id IS NULL AND checkin_day IS NULL AND revoked_at IS NULL AND gift_id IS NULL
            AND epay_order_id IS NULL AND shop_operation_id IS NULL AND enhancement_topic_id IS NULL
            AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
        ELSE ad_campaign_id IS NULL AND (%s) END)', previous_check);
END $$;
