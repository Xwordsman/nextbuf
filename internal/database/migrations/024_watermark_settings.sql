ALTER TABLE site_settings ADD COLUMN watermark_settings jsonb NOT NULL DEFAULT '{
    "enabled": false, "type": "text", "text": "NextBuf Community",
    "font_size": 14, "color": "#ffffff", "image_path": "static/images/watermark.png",
    "opacity": 80, "position": 9, "min_width": 300, "min_height": 300
}';
