ALTER TABLE site_settings
    ADD COLUMN logo_url text NOT NULL DEFAULT '',
    ADD COLUMN favicon_url text NOT NULL DEFAULT '',
    ADD COLUMN site_origin text NOT NULL DEFAULT '',
    ADD COLUMN default_theme text NOT NULL DEFAULT 'light' CHECK (default_theme IN ('light', 'dark')),
    ADD COLUMN feed_mode text NOT NULL DEFAULT 'pages' CHECK (feed_mode IN ('pages', 'scroll')),
    ADD COLUMN nodes_expanded boolean NOT NULL DEFAULT true,
    ADD COLUMN icp_number text NOT NULL DEFAULT '',
    ADD COLUMN police_number text NOT NULL DEFAULT '',
    ADD COLUMN copyright text NOT NULL DEFAULT '',
    ADD COLUMN custom_code text NOT NULL DEFAULT '',
    ADD COLUMN site_open boolean NOT NULL DEFAULT true,
    ADD COLUMN maintenance_message text NOT NULL DEFAULT '';
