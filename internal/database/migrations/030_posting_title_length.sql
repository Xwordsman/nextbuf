ALTER TABLE site_settings ADD COLUMN title_min_length integer NOT NULL DEFAULT 1
    CHECK (title_min_length BETWEEN 1 AND 160);
