ALTER TABLE ad_campaigns ADD COLUMN request_key text;
CREATE UNIQUE INDEX ad_campaigns_request_idx ON ad_campaigns (owner_id, request_key) WHERE request_key IS NOT NULL;

CREATE TABLE ad_checkouts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    request_key text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('banner', 'text', 'feed', 'partner')),
    duration_months integer NOT NULL CHECK (kind = 'partner' AND duration_months = 12
        OR kind <> 'partner' AND duration_months IN (1, 3, 6, 12)),
    price bigint NOT NULL CHECK (price > 0),
    title text NOT NULL,
    creative_id bigint REFERENCES ad_creatives,
    reference text NOT NULL DEFAULT '' CHECK (char_length(reference) <= 100),
    campaign_id bigint UNIQUE REFERENCES ad_campaigns ON DELETE CASCADE,
    returned boolean NOT NULL DEFAULT false,
    note text NOT NULL DEFAULT '',
    UNIQUE (owner_id, request_key),
    CHECK ((creative_id IS NULL) = (campaign_id IS NOT NULL OR returned)),
    CHECK (NOT (returned AND campaign_id IS NOT NULL)),
    CHECK (reference <> '' OR (campaign_id IS NULL AND NOT returned))
);
CREATE INDEX ad_checkouts_to_verify_idx ON ad_checkouts (id DESC) WHERE reference <> '' AND campaign_id IS NULL AND NOT returned;
CREATE UNIQUE INDEX ad_checkouts_settled_reference_idx ON ad_checkouts (lower(reference)) WHERE campaign_id IS NOT NULL;

UPDATE site_settings SET ads_settings = jsonb_set(ads_settings, '{payment_instructions}',
    to_jsonb('请联系站务获取收款方式。转账后，在此提交支付平台提供的交易流水号。'::text))
WHERE ads_settings->>'payment_instructions' = '请联系站务获取收款方式，付款时注明订单号。站务确认到账后将审核素材。';
