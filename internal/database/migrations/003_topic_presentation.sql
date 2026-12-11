ALTER TABLE topics
    ADD COLUMN is_pinned boolean NOT NULL DEFAULT false,
    ADD COLUMN is_featured boolean NOT NULL DEFAULT false,
    ADD COLUMN tags text[] NOT NULL DEFAULT '{}';
