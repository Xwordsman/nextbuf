ALTER TABLE site_settings ADD COLUMN link_settings jsonb NOT NULL DEFAULT
    '{"style":"directory","topic":"t","node":"go","user":"u","prefixes":{"t":"topic","go":"node","n":"node","u":"user"}}';
