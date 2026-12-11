ALTER TABLE ad_creatives ADD COLUMN partner_category text NOT NULL DEFAULT 'other'
    CHECK (partner_category IN ('hosting', 'proxy', 'domains', 'ai', 'development', 'design', 'other'));
