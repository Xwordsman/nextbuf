ALTER TABLE site_settings ADD COLUMN post_enhance_enabled boolean NOT NULL DEFAULT false;

UPDATE site_settings SET post_enhance_enabled =
    post_enhance_settings @> '{"poll":true}' OR
    post_enhance_settings @> '{"bounty":true}' OR
    post_enhance_settings @> '{"lottery":true}' OR
    post_enhance_settings @> '{"redpacket":true}';
