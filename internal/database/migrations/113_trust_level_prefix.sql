ALTER TABLE site_settings ADD COLUMN trust_level_prefix text NOT NULL DEFAULT 'TL'
    CHECK (char_length(trust_level_prefix) BETWEEN 1 AND 16);
