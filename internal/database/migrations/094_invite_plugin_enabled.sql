UPDATE site_settings
SET invite_settings = invite_settings || jsonb_build_object(
    'enabled', COALESCE(invite_settings->>'mode' IN ('optional', 'required'), false)
)
WHERE NOT (invite_settings ? 'enabled');

ALTER TABLE site_settings ALTER COLUMN invite_settings
    SET DEFAULT '{"enabled":false,"mode":"off","min_trust":1,"days":30,"active_limit":10,"cost":10,"inviter_reward":20,"new_member_reward":10}';
