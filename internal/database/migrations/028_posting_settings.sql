ALTER TABLE site_settings
    ADD COLUMN topic_min_length integer NOT NULL DEFAULT 4 CHECK (topic_min_length BETWEEN 1 AND 20000),
    ADD COLUMN reply_min_length integer NOT NULL DEFAULT 1 CHECK (reply_min_length BETWEEN 1 AND 20000);
