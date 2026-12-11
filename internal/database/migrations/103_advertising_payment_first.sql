ALTER TABLE ad_campaigns
    DROP CONSTRAINT ad_campaigns_status_check,
    DROP CONSTRAINT ad_campaigns_pricing_check,
    ADD COLUMN paid_at timestamptz,
    ADD COLUMN refunded_at timestamptz,
    ADD COLUMN payment_note text NOT NULL DEFAULT '',
    ADD COLUMN refund_note text NOT NULL DEFAULT '',
    ADD CONSTRAINT ad_campaigns_pricing_check CHECK (
        (price_unit = 'points' AND duration_days IS NOT NULL AND duration_months IS NULL)
        OR (price_unit IN ('points', 'cny') AND duration_days IS NULL AND duration_months IS NOT NULL
            AND (kind = 'partner' AND duration_months = 12
                OR kind IN ('banner', 'text', 'feed') AND duration_months IN (1, 3, 6, 12)))
    );

UPDATE ad_campaigns a SET paid_at = COALESCE(
    (SELECT p.created_at FROM point_entries p WHERE p.ad_campaign_id = a.id AND p.kind = 'ad_purchase'), a.starts_at)
WHERE a.starts_at IS NOT NULL AND a.price > 0;

UPDATE ad_campaigns SET
    status = CASE WHEN kind = 'square' THEN 'retired' WHEN price = 0 THEN 'pending' ELSE 'awaiting_payment' END,
    pending_id = COALESCE(pending_id, approved_id), approved_id = NULL, review_note = ''
WHERE status IN ('pending', 'approved') AND starts_at IS NULL;

ALTER TABLE ad_campaigns ADD CONSTRAINT ad_campaigns_status_check CHECK (
    status IN ('awaiting_payment', 'pending', 'rejected', 'live', 'paused', 'refund_pending', 'refunded', 'retired')
    AND (status <> 'awaiting_payment' OR (price > 0 AND paid_at IS NULL))
    AND (status NOT IN ('pending', 'live', 'paused') OR price = 0 OR paid_at IS NOT NULL)
    AND (status NOT IN ('refund_pending', 'refunded') OR (price > 0 AND paid_at IS NOT NULL))
    AND ((status = 'refunded') = (refunded_at IS NOT NULL))
);

UPDATE site_settings SET ads_settings = jsonb_set(ads_settings, '{payment_instructions}',
    to_jsonb('请联系站务获取收款方式，付款时注明订单号。站务确认到账后将审核素材。'::text))
WHERE ads_settings->>'payment_instructions' = '请联系站务获取收款方式，付款时注明订单号。到账后由站务确认投放。';

DROP INDEX point_entries_ad_campaign_idx;
CREATE UNIQUE INDEX point_entries_ad_campaign_idx ON point_entries (ad_campaign_id, kind) WHERE ad_campaign_id IS NOT NULL;
DO $$
DECLARE previous_check text;
BEGIN
    SELECT pg_get_expr(conbin, conrelid) INTO STRICT previous_check
    FROM pg_constraint WHERE conrelid = 'point_entries'::regclass AND conname = 'point_entries_source_check';
    ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
    EXECUTE format('ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
        CASE WHEN kind = ''ad_refund'' THEN amount > 0 AND counterparty_id IS NULL AND topic_id IS NULL
            AND post_id IS NULL AND checkin_day IS NULL AND revoked_at IS NULL AND gift_id IS NULL
            AND epay_order_id IS NULL AND shop_operation_id IS NULL AND enhancement_topic_id IS NULL
            AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
        ELSE (%s) END)', previous_check);
END $$;
