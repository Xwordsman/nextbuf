ALTER TABLE site_settings ADD COLUMN default_reply_layout text NOT NULL DEFAULT 'nested'
    CHECK (default_reply_layout IN ('nested', 'flat'));
