DROP TABLE forum_event_deliveries;

ALTER TABLE site_settings
    DROP COLUMN welcome_bot_enabled,
    DROP COLUMN welcome_bot_user_id;

-- Existing automatic replies retain their authors and event history.
