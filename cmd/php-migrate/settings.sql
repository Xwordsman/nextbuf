CREATE TEMP TABLE php_settings ON COMMIT DROP AS
SELECT jsonb_object_agg(payload::jsonb->>'k', payload::jsonb->'v') AS config
FROM php_legacy.source_rows WHERE table_name = 'bbs_setting';

CREATE FUNCTION pg_temp.php_plugin(plugin text) RETURNS jsonb LANGUAGE SQL STABLE AS $$
    SELECT settings FROM php_legacy.plugin_settings_archive WHERE filename = 'plugin_' || plugin || '.inc.php'
$$;

CREATE FUNCTION pg_temp.php_plugin_enabled(plugin text) RETURNS boolean LANGUAGE SQL STABLE AS $$
    SELECT COALESCE((settings->plugin->>'enable')::boolean, false)
    FROM php_legacy.plugin_settings_archive WHERE filename = 'plugin.inc.php'
$$;

UPDATE site_settings SET
    name = config->>'sitename', default_theme = config->>'theme_default_mode',
    logo_url = config->>'site_logo', favicon_url = config->>'site_favicon',
    community_summary = config->>'sitebrief', icp_number = config->>'beian', police_number = config->>'beian_police',
    copyright = config->>'copyright', maintenance_message = config->>'close_website_reason',
    site_open = NOT (config->>'close_website')::boolean,
    feed_mode = CASE config->>'topic_list_mode' WHEN 'page' THEN 'pages' ELSE 'scroll' END,
    nodes_expanded = (config->>'home_left_nodes_open')::boolean,
    seo_title = config->>'seo_title', seo_description = config->>'description', seo_keywords = config->>'keywords',
    seo_separator = config->>'seo_delimiter', sitemap_enabled = (config->>'seo_sitemap_open')::boolean,
    robots_rules = config->>'seo_robots', trust_level_prefix = config->>'tl_prefix',
    time_settings = time_settings || jsonb_build_object('zone', config->>'timezone', 'post_interval', (config->>'post_interval')::int),
    link_settings = link_settings || jsonb_build_object('style', config->>'url_rewrite_style', 'suffix', config->>'url_suffix',
        'topic', config->>'url_topic_prefix', 'node', config->>'url_node_prefix', 'user', config->>'url_user_prefix'),
    topic_min_length = (config->>'content_min_len')::integer, reply_min_length = (config->>'content_min_len')::integer,
    point_settings = point_settings || jsonb_build_object(
        'enabled', (config->>'currency_open')::boolean, 'name', config->>'currency_name',
        'initial', COALESCE(NULLIF(config->>'reg_init_credits', '')::int, (config->>'currency_init')::int),
        'topic', jsonb_build_object('mode', config->>'currency_topic_action', 'amount', (config->>'currency_topic_num')::int,
            'daily', (config->>'currency_topic_daily_limit')::int),
        'reply', jsonb_build_object('mode', config->>'currency_reply_action', 'amount', (config->>'currency_reply_num')::int,
            'daily', (config->>'currency_reply_daily_limit')::int),
        'owner_award', (config->>'currency_reply_reward')::int, 'like_cost', (config->>'currency_thank_cost')::int,
        'like_award', (config->>'currency_thank_reward')::int, 'daily_total', (config->>'currency_reward_daily_cap')::int,
        'pair_limit', (config->>'currency_reward_pair_cap')::int, 'topic_limit', (config->>'currency_reward_topic_cap')::int,
        'min_letters', (config->>'currency_reward_min_chars')::int),
    registration_settings = registration_settings || jsonb_build_object(
        'open', (config->>'reg_open')::boolean, 'verify', (config->>'reg_email_verify')::boolean,
        'email_mode', COALESCE(NULLIF(config->>'reg_email_mode', ''), 'any'),
        'allowed', config->>'reg_email_whitelist', 'blocked', config->>'reg_email_blacklist',
        'gmail_unique', COALESCE(NULLIF(config->>'reg_email_canonical_check','')::boolean, false),
        'initial_trust', (config->>'reg_init_tl')::int, 'min_username', (config->>'reg_name_min_len')::int,
        'max_username', (config->>'reg_name_max_len')::int, 'ip_limit', (config->>'reg_ip_limit')::int,
        'reserved', config->>'reg_reserved_names', 'terms', config->>'reg_terms'),
    upload_settings = upload_settings || jsonb_build_object(
        'extensions', config->>'upload_exts', 'image_mb', (config->>'upload_image_max')::int / 1048576,
        'attachment_mb', (config->>'upload_attach_max')::int / 1048576, 'webp', (config->>'upload_image_to_webp')::boolean),
    mail_settings = jsonb_build_object('enabled', (config->>'email_open')::boolean, 'host', config->>'email_host',
        'port', config->>'email_port', 'security', CASE config->>'email_secure' WHEN 'ssl' THEN 'tls' ELSE 'starttls' END,
        'username', config->>'email_user', 'from', config->>'email_user', 'from_name', config->>'email_from_name'),
    smtp_secret = config->>'email_pass'
FROM php_settings WHERE singleton;

UPDATE trust_settings t SET settings = t.settings || jsonb_build_object(
    'Name', p.name, 'TopicCooldown', (p.permissions->>'post_interval')::int, 'ReplyCooldown', (p.permissions->>'post_interval')::int,
    'DailyTopics', (p.permissions->>'daily_topics_limit')::int, 'DailyReplies', (p.permissions->>'daily_replies_limit')::int,
    'FirstDayTopics', 0, 'FirstDayReplies', 0, 'EditTopic', (p.permissions->>'can_edit_title')::boolean,
    'Topics', COALESCE((p.requirements->>'topics_entered')::int,0), 'Posts', COALESCE((p.requirements->>'posts_read')::int,0),
    'Minutes', COALESCE((p.requirements->>'read_time_mins')::int,0), 'Days', COALESCE((p.requirements->>'active_days')::int,0),
    'Replies', COALESCE((p.requirements->>'replies_count')::int,0), 'LikesGiven', COALESCE((p.requirements->>'likes_given')::int,0),
    'LikesGot', COALESCE((p.requirements->>'likes_received')::int,0),
    'CumulativePromotion', p.level IN (2, 3),
    'WindowDays', CASE WHEN p.level = 3 THEN greatest(100, (p.requirements->>'active_days')::int) ELSE 0 END)
FROM php_legacy.source_rows src CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb)
    raw(level smallint, name text, permissions text, requirements text)
CROSS JOIN LATERAL (SELECT raw.level, raw.name, raw.permissions::jsonb, raw.requirements::jsonb) p
WHERE src.table_name = 'bbs_trust_level' AND p.level = t.level;

UPDATE site_settings SET
    checkin_settings = jsonb_build_object('enabled', pg_temp.php_plugin_enabled('checkin'),
        'automatic', (checkin->>'auto_checkin_open')::boolean, 'reward', (checkin->>'reward_min')::int,
        'reward_max', (checkin->>'reward_max')::int, 'continuous_bonus_open', (checkin->>'continuous_bonus_open')::boolean,
        'continuous_tiers', checkin->'continuous_tiers', 'notify', (checkin->>'notice_open')::boolean),
    oauth_enabled = pg_temp.php_plugin_enabled('oauth'), oauth_email_enabled = (oauth->>'allow_email_scope')::boolean,
    oauth_application_settings = oauth_application_settings || jsonb_build_object('min_trust', (oauth->>'min_apply_trust_level')::int,
        'auto_approve', (oauth->>'auto_approve')::boolean, 'access_minutes', (oauth->>'token_expire_days')::int * 1440),
    epay_settings = jsonb_build_object('enabled', pg_temp.php_plugin_enabled('epay'),
        'min_apply_trust_level', (epay->>'min_apply_trust_level')::int, 'auto_approve', (epay->>'auto_approve')::boolean,
        'rate', (epay->>'exchange_rate')::numeric * 100, 'fee', (epay->>'fee_rate')::numeric * 100,
        'treasury_uid', CASE epay->>'fee_target' WHEN 'burn' THEN 0 ELSE (epay->>'treasury_uid')::bigint END),
    invite_settings = jsonb_build_object('enabled', pg_temp.php_plugin_enabled('invite'),
        'mode', CASE invites->>'mode' WHEN '1' THEN 'optional' WHEN '2' THEN 'required' ELSE 'off' END,
        'min_trust', (invites->>'min_trust_level')::int, 'days', (invites->>'valid_days')::int,
        'active_limit', (invites->>'max_active_codes')::int, 'cost', (invites->>'buy_price')::int,
        'inviter_reward', (invites->>'inviter_reward')::int, 'new_member_reward', (invites->>'invitee_reward')::int),
    user_card_enabled = pg_temp.php_plugin_enabled('user_card'),
    user_card_settings = jsonb_build_object('hover_delay', (cards->>'hover_delay')::int, 'leave_delay', (cards->>'leave_delay')::int,
        'hide_signature', NOT (cards->>'show_bio')::boolean, 'hide_stats', NOT (cards->>'show_stats')::boolean,
        'hide_level', NOT (cards->>'show_trust_level')::boolean, 'hide_follow', NOT (cards->>'show_follow_btn')::boolean,
        'hide_message', NOT (cards->>'show_message_btn')::boolean),
    online_users_settings = jsonb_build_object('enabled', pg_temp.php_plugin_enabled('online_users') AND (online->>'enable')::boolean,
        'minutes', (online->>'timeout_minutes')::int, 'limit', (online->>'sidebar_limit')::int,
        'hide_sidebar', NOT (online->>'sidebar_enable')::boolean, 'hide_dot', NOT (online->>'avatar_dot_enable')::boolean,
        'dot_color', online->>'dot_color', 'dot_pulse', (online->>'dot_pulse')::boolean),
    blackhouse_settings = jsonb_build_object('enabled', pg_temp.php_plugin_enabled('blackhouse'),
        'public', (blackhouse->>'open_public_view')::boolean, 'hide_nav', NOT (blackhouse->>'nav_entry')::boolean,
        'default_note', blackhouse->>'default_ban_reason'),
    verification_settings = jsonb_build_object('enabled', pg_temp.php_plugin_enabled('verify'),
        'applications_open', (verify->>'allow_apply')::boolean, 'min_trust', (verify->>'min_trust_level')::int,
        'fee', (verify->>'apply_fee')::int, 'personal_name', verify->>'yellow_v_name', 'organization_name', verify->>'blue_v_name',
        'official_name', verify->>'red_v_name', 'show_list', (verify->>'tag_show_in_list')::boolean,
        'hide_topic', NOT (verify->>'tag_show_in_topic')::boolean, 'hide_reply', NOT (verify->>'tag_show_in_reply')::boolean,
        'hide_card', NOT (verify->>'show_badge_in_card')::boolean, 'hide_avatar', NOT (verify->>'show_avatar_badge')::boolean),
    tip_settings = jsonb_build_object('enabled', pg_temp.php_plugin_enabled('tip'), 'minimum', (tip->>'min_amount')::int,
        'maximum', (tip->>'max_amount')::int, 'presets', regexp_split_to_array(tip->>'preset_amounts', '\s*,\s*')::int[],
        'fee_percent', (tip->>'fee_rate')::int, 'disable_topic', NOT (tip->>'enable_topic_tip')::boolean,
        'disable_reply', NOT (tip->>'enable_reply_tip')::boolean, 'disable_anonymous', NOT (tip->>'allow_anonymous')::boolean,
        'quick_messages', regexp_split_to_array(tip->>'quick_messages', E'\r?\n')),
    markdown_settings = markdown_settings || jsonb_build_object('enabled', pg_temp.php_plugin_enabled('markdown_editor'),
        'preview', (editor->>'preview_enabled')::boolean, 'fullscreen', (editor->>'fullscreen_enabled')::boolean,
        'attachments', (editor->>'upload_enabled')::boolean, 'emoji_groups', editor->'emoji_groups'),
    shop_settings = shop_settings || jsonb_build_object('enabled', pg_temp.php_plugin_enabled('shop') AND (shop->>'open')::boolean,
        'promotion_limit', (shop->>'max_concurrent_promote')::int),
    post_enhance_enabled = pg_temp.php_plugin_enabled('post_enhance'),
    post_enhance_settings = post_enhance_settings || jsonb_build_object('poll', (enhance->>'enable_poll')::boolean,
        'max_options', (enhance->>'poll_max_options')::int, 'bounty', (enhance->>'enable_bounty')::boolean,
        'bounty_min', (enhance->>'bounty_min')::int, 'bounty_max', (enhance->>'bounty_max')::int,
        'lottery', (enhance->>'enable_lottery')::boolean, 'lottery_cost', (enhance->>'lottery_cost')::int,
        'redpacket', (enhance->>'enable_redpacket')::boolean, 'packet_min', (enhance->>'redpacket_min_amount')::int,
        'packet_max', (enhance->>'redpacket_max_amount')::int, 'packet_count_max', (enhance->>'redpacket_max_num')::int)
FROM (SELECT pg_temp.php_plugin('checkin') AS checkin, pg_temp.php_plugin('oauth') AS oauth, pg_temp.php_plugin('epay') AS epay,
    pg_temp.php_plugin('invite') AS invites, pg_temp.php_plugin('user_card') AS cards, pg_temp.php_plugin('online_users') AS online,
    pg_temp.php_plugin('blackhouse') AS blackhouse, pg_temp.php_plugin('verify') AS verify, pg_temp.php_plugin('tip') AS tip,
    pg_temp.php_plugin('markdown_editor') AS editor, pg_temp.php_plugin('shop') AS shop, pg_temp.php_plugin('post_enhance') AS enhance) plugins
WHERE singleton;

DROP FUNCTION pg_temp.php_plugin(text);
DROP FUNCTION pg_temp.php_plugin_enabled(text);
