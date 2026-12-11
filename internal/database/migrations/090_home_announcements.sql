ALTER TABLE topics ADD COLUMN home_announced_at timestamptz;

CREATE INDEX topics_home_announcements_idx ON topics (home_announced_at DESC, id DESC)
    WHERE home_announced_at IS NOT NULL AND NOT is_hidden AND deleted_at IS NULL;
