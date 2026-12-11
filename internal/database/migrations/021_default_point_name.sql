ALTER TABLE site_settings ALTER COLUMN point_settings SET DEFAULT '{
    "enabled": false, "name": "金币", "initial": 0, "topic": {"mode": "free"}, "reply": {"mode": "free"},
    "daily_total": 50, "pair_limit": 5, "topic_limit": 3, "min_letters": 12
}';

UPDATE site_settings
SET point_settings = jsonb_set(point_settings, '{name}', '"金币"'::jsonb)
WHERE point_settings->>'name' = '铜币';
