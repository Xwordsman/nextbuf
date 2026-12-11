ALTER TABLE site_settings
    ADD COLUMN logo_png bytea,
    ADD COLUMN favicon_png bytea,
    ADD COLUMN watermark_png bytea;
