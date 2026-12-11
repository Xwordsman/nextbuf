ALTER TABLE ad_campaigns RENAME COLUMN duration TO duration_days;
ALTER TABLE ad_campaigns
    ALTER COLUMN duration_days DROP NOT NULL,
    ADD COLUMN duration_months integer,
    ADD COLUMN price_unit text NOT NULL DEFAULT 'points',
    ADD CONSTRAINT ad_campaigns_pricing_check CHECK (
        (price_unit = 'points' AND duration_days IS NOT NULL AND duration_months IS NULL)
        OR (price_unit = 'cny' AND duration_days IS NULL AND duration_months IS NOT NULL
            AND (kind = 'partner' AND duration_months = 12
                OR kind IN ('banner', 'text', 'feed') AND duration_months IN (1, 3, 6, 12)))
    );
ALTER TABLE ad_campaigns ALTER COLUMN price_unit SET DEFAULT 'cny';
