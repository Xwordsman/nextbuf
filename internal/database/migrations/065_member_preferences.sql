ALTER TABLE users ADD COLUMN member_preferences jsonb NOT NULL DEFAULT '{}'
    CHECK (jsonb_typeof(member_preferences) = 'object');
