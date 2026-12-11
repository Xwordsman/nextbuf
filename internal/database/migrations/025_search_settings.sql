ALTER TABLE site_settings ADD COLUMN search_settings jsonb NOT NULL DEFAULT '{
    "enabled": true, "min_length": 2, "cooldown_seconds": 3, "page_size": 20,
    "scope": "title-body", "recommendations": []
}';
