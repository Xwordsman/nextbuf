ALTER TABLE site_settings ADD COLUMN quick_sidebar_settings jsonb NOT NULL DEFAULT
    '{"enabled":false,"position":"middle","profile":true,"checkin":true,"messages":true,"search":true,"theme":true,"top":true}';
