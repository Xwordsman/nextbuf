ALTER TABLE site_settings ALTER COLUMN checkin_settings
    SET DEFAULT '{"enabled": false, "automatic": false, "reward": 3, "reward_max": 6}'::jsonb;
