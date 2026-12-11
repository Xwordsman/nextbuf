CREATE TABLE forum_plugin_versions (
    id text NOT NULL CHECK (id ~ '^[a-z][a-z0-9-]{1,39}$'),
    version text NOT NULL CHECK (length(version) BETWEEN 5 AND 32),
    manifest jsonb NOT NULL,
    bundle_hash text NOT NULL CHECK (bundle_hash ~ '^[0-9a-f]{64}$'),
    imported_by bigint REFERENCES users (id) ON DELETE SET NULL,
    imported_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, version)
);

ALTER TABLE forum_events ADD COLUMN forum_plugin_id text, ADD COLUMN forum_plugin_version text;
