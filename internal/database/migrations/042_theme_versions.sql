ALTER TABLE site_settings DROP CONSTRAINT site_settings_forum_theme_id_fkey;
ALTER TABLE auth_sessions DROP CONSTRAINT auth_sessions_theme_preview_id_fkey;
ALTER TABLE forum_themes DROP CONSTRAINT forum_themes_pkey;
ALTER TABLE forum_themes ADD PRIMARY KEY (id, version);
ALTER TABLE forum_themes ADD COLUMN bundle_hash text CHECK (
    bundle_hash IS NULL OR (id <> 'default' AND bundle_hash ~ '^[a-f0-9]{64}$')
);
ALTER TABLE forum_themes DROP CONSTRAINT forum_themes_check;
ALTER TABLE forum_themes ADD CONSTRAINT forum_theme_content_check CHECK (
    (id = 'default' AND version = '' AND manifest IS NULL AND stylesheet IS NULL AND stylesheet_hash IS NULL AND bundle_hash IS NULL)
    OR (id <> 'default' AND version <> '' AND manifest IS NOT NULL AND stylesheet IS NOT NULL
        AND ((bundle_hash IS NULL AND stylesheet_hash IS NOT NULL) OR (bundle_hash IS NOT NULL AND stylesheet_hash IS NULL)))
);

ALTER TABLE site_settings ADD COLUMN forum_theme_version text NOT NULL DEFAULT '';
UPDATE site_settings SET forum_theme_version = forum_themes.version
FROM forum_themes WHERE forum_themes.id = site_settings.forum_theme_id;
ALTER TABLE site_settings ADD FOREIGN KEY (forum_theme_id, forum_theme_version) REFERENCES forum_themes (id, version);

ALTER TABLE auth_sessions ADD COLUMN theme_preview_version text;
UPDATE auth_sessions SET theme_preview_version = forum_themes.version
FROM forum_themes WHERE forum_themes.id = auth_sessions.theme_preview_id;
ALTER TABLE auth_sessions
    ADD FOREIGN KEY (theme_preview_id, theme_preview_version) REFERENCES forum_themes (id, version) MATCH FULL ON DELETE SET NULL,
    ADD COLUMN theme_preview_local boolean NOT NULL DEFAULT false;

ALTER TABLE forum_events ADD COLUMN forum_theme_version text;
