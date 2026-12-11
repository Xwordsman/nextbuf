ALTER TABLE site_settings
    ADD COLUMN community_summary text NOT NULL DEFAULT '交流开发与运维经验，分享开源工具，记录独立项目的实践与复盘。' CHECK (char_length(community_summary) <= 200),
    ADD COLUMN community_about text NOT NULL DEFAULT '' CHECK (char_length(community_about) <= 20000),
    ADD COLUMN community_guidelines text NOT NULL DEFAULT '' CHECK (char_length(community_guidelines) <= 20000);
