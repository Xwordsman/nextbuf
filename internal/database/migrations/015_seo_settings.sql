ALTER TABLE site_settings
    ADD COLUMN seo_title text NOT NULL DEFAULT '' CHECK (char_length(seo_title) <= 120),
    ADD COLUMN seo_keywords text NOT NULL DEFAULT '' CHECK (char_length(seo_keywords) <= 300),
    ADD COLUMN seo_description text NOT NULL DEFAULT '' CHECK (char_length(seo_description) <= 320),
    ADD COLUMN seo_separator text NOT NULL DEFAULT '·' CHECK (char_length(seo_separator) BETWEEN 1 AND 12),
    ADD COLUMN sitemap_enabled boolean NOT NULL DEFAULT true,
    ADD COLUMN robots_rules text NOT NULL DEFAULT '' CHECK (char_length(robots_rules) <= 10000);
