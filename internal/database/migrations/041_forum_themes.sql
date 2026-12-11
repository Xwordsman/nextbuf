CREATE TABLE forum_themes (
    id text PRIMARY KEY CHECK (id ~ '^[a-z][a-z0-9-]{1,39}$'),
    name text NOT NULL,
    version text NOT NULL,
    description text NOT NULL,
    manifest jsonb,
    stylesheet text,
    stylesheet_hash text CHECK (stylesheet_hash ~ '^[0-9a-f]{64}$'),
    CHECK ((id = 'default' AND manifest IS NULL AND stylesheet IS NULL AND stylesheet_hash IS NULL)
        OR (id <> 'default' AND manifest IS NOT NULL AND stylesheet IS NOT NULL AND stylesheet_hash IS NOT NULL))
);

INSERT INTO forum_themes (id, name, version, description)
VALUES ('default', 'NextBuf 默认主题', '', '随 NextBuf 提供的黑白外观，支持白天与暗黑模式。');

ALTER TABLE site_settings ADD COLUMN forum_theme_id text NOT NULL DEFAULT 'default' REFERENCES forum_themes (id);

ALTER TABLE auth_sessions
    ADD COLUMN theme_preview_id text REFERENCES forum_themes (id) ON DELETE SET NULL,
    ADD COLUMN theme_preview_until timestamptz;
CREATE INDEX auth_sessions_theme_preview_idx ON auth_sessions (theme_preview_id) WHERE theme_preview_id IS NOT NULL;

ALTER TABLE forum_events ADD COLUMN forum_theme_id text;
