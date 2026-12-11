ALTER TABLE site_settings ADD COLUMN upload_settings jsonb NOT NULL DEFAULT '{
    "extensions": "jpg,jpeg,png,gif,webp,zip,rar,7z,txt,pdf,doc,docx",
    "image_mb": 5, "attachment_mb": 10, "avatar_mb": 2, "daily_limit": 50,
    "storage": "local", "directory": "uploads", "naming": "uuid", "webp": true
}';

CREATE TABLE uploads (
    key text PRIMARY KEY,
    owner_id bigint NOT NULL REFERENCES users (id),
    post_id bigint REFERENCES posts (id) ON DELETE SET NULL,
    is_avatar boolean NOT NULL,
    directory text NOT NULL,
    original_name text NOT NULL,
    media_type text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp()
);
CREATE INDEX uploads_owner_day_idx ON uploads (owner_id, created_at);
CREATE INDEX uploads_post_idx ON uploads (post_id, created_at, key) WHERE post_id IS NOT NULL;

ALTER TABLE users ADD COLUMN avatar_key text REFERENCES uploads (key);
