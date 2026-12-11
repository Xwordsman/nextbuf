ALTER TABLE site_settings ADD COLUMN mail_settings jsonb;
ALTER TABLE site_settings ADD COLUMN smtp_secret text NOT NULL DEFAULT '';

CREATE TABLE mail_templates (
    kind text PRIMARY KEY,
    subject text NOT NULL,
    html_body text NOT NULL
);
