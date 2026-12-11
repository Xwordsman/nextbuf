ALTER TABLE topics ADD COLUMN view_count bigint NOT NULL DEFAULT 0 CHECK (view_count >= 0);
