ALTER TABLE site_settings
    ADD COLUMN avatar_shape text NOT NULL DEFAULT 'circle'
        CHECK (avatar_shape IN ('circle', 'square'));
