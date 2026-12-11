ALTER TABLE users
    ADD COLUMN profile_website text NOT NULL DEFAULT '' CHECK (char_length(profile_website) <= 500),
    ADD COLUMN profile_company text NOT NULL DEFAULT '' CHECK (char_length(profile_company) <= 80),
    ADD COLUMN profile_position text NOT NULL DEFAULT '' CHECK (char_length(profile_position) <= 80),
    ADD COLUMN profile_location text NOT NULL DEFAULT '' CHECK (char_length(profile_location) <= 80),
    ADD COLUMN profile_bio text NOT NULL DEFAULT '' CHECK (char_length(profile_bio) <= 500),
    ADD COLUMN profile_signature text NOT NULL DEFAULT '' CHECK (char_length(profile_signature) <= 300),
    ADD COLUMN show_profile_title boolean NOT NULL DEFAULT true,
    ADD COLUMN show_joined_nodes boolean NOT NULL DEFAULT false,
    ADD COLUMN show_online_status boolean NOT NULL DEFAULT false,
    ADD COLUMN show_profile_level boolean NOT NULL DEFAULT true;

-- Keep the existing public presence behavior on sites that enabled the sidebar.
UPDATE users SET show_online_status = true
WHERE NOT is_bot AND account_closed_at IS NULL AND EXISTS (
    SELECT 1 FROM site_settings WHERE singleton AND online_users_settings @> '{"enabled":true}'::jsonb
);
