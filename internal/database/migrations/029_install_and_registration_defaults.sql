INSERT INTO nodes (slug, name, description)
SELECT 'general', '综合讨论', '分享观点、交流经验和提出问题。'
WHERE EXISTS (SELECT FROM site_settings WHERE singleton)
    AND NOT EXISTS (SELECT FROM nodes);

UPDATE site_settings
SET registration_settings = jsonb_set(registration_settings, '{initial_trust}', '0')
WHERE (registration_settings->>'initial_trust')::integer > 2;
