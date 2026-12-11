ALTER TABLE ad_creatives
    ADD COLUMN text_color text NOT NULL DEFAULT '' CHECK (text_color = '' OR text_color ~ '^#[0-9a-f]{6}$'),
    ADD COLUMN background_color text NOT NULL DEFAULT '' CHECK (background_color = '' OR background_color ~ '^#[0-9a-f]{6}$');
