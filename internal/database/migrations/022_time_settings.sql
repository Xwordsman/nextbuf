ALTER TABLE site_settings ADD COLUMN time_settings jsonb NOT NULL DEFAULT '{
    "zone": "Asia/Shanghai", "date_format": "ymd", "clock_format": "hms",
    "relative": true, "post_interval": 15, "edit_minutes": 1440
}';
