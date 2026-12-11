ALTER TABLE posts ADD COLUMN body_markdown boolean NOT NULL DEFAULT false;

ALTER TABLE site_settings ADD COLUMN markdown_settings jsonb NOT NULL DEFAULT
    '{"enabled":false,"preview":true,"fullscreen":true,"attachments":true}';
