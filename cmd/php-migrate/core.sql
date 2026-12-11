DO $$ BEGIN
    IF EXISTS (SELECT FROM users) OR EXISTS (SELECT FROM nodes) OR EXISTS (SELECT FROM site_settings) THEN
        RAISE EXCEPTION 'Core import requires a new, uninstalled rehearsal database';
    END IF;
END $$;

CREATE TEMP VIEW php_settings AS
SELECT payload::jsonb->>'k' AS key, payload::jsonb->>'v' AS value
FROM php_legacy.source_rows WHERE table_name = 'bbs_setting';

INSERT INTO site_settings (name)
SELECT value FROM php_settings WHERE key = 'sitename';

UPDATE admin_groups g
SET name = p.data->>'name', description = COALESCE(p.data->>'desc', '')
FROM (SELECT payload::jsonb AS data FROM php_legacy.source_rows WHERE table_name = 'bbs_user_group') p
WHERE g.id = (p.data->>'group_id')::bigint;

CREATE TEMP VIEW php_members AS
SELECT fields.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS fields (
    uid bigint, username text, nickname text, email text, password text, group_id bigint,
    trust_level smallint, trust_level_locked integer, balance bigint, reg_time bigint,
    login_time bigint, reg_ip text, login_ip text, status integer, intro text, title text, website text
)
WHERE src.table_name = 'bbs_user';

WITH bots AS (
    SELECT (payload::jsonb->>'uid')::bigint AS id FROM php_legacy.source_rows WHERE table_name = 'bbs_ai_agent'
)
INSERT INTO users (id, username, display_name, email, password_hash, is_admin, is_bot, admin_group_id,
    trust_level, trust_locked, copper_balance, registered_at, last_login_at, registration_ip, last_login_ip,
    profile_signature, profile_title, profile_website, legacy_recovery_email_hash)
OVERRIDING SYSTEM VALUE
SELECT p.uid, lower(p.username), COALESCE(NULLIF(trim(p.nickname), ''), p.username), lower(p.email),
    CASE WHEN b.id IS NULL THEN p.password END, p.group_id = 99, b.id IS NOT NULL, p.group_id,
    p.trust_level, p.trust_level_locked <> 0, p.balance, to_timestamp(NULLIF(p.reg_time, 0)),
    to_timestamp(NULLIF(p.login_time, 0)), CASE WHEN pg_input_is_valid(p.reg_ip, 'inet') THEN p.reg_ip::inet END,
    CASE WHEN pg_input_is_valid(p.login_ip, 'inet') THEN p.login_ip::inet END,
    COALESCE(p.intro, ''), p.title, COALESCE(p.website, ''),
    CASE WHEN b.id IS NULL THEN sha256(convert_to(NULLIF(lower(p.email), ''), 'UTF8')) END
FROM php_members p LEFT JOIN bots b ON b.id = p.uid;

INSERT INTO member_penalties (id, user_id, kind, actor_id, created_at, ends_at, public_note, revoked_at, revoked_by, revoked_note)
OVERRIDING SYSTEM VALUE
SELECT b.id, b.uid, CASE b.ban_action WHEN 'post' THEN 'silence' WHEN 'login' THEN 'login' WHEN 'all' THEN 'suspend' END,
    NULLIF(b.operator_uid, 0), to_timestamp(b.start_time),
    CASE WHEN b.ban_type = 'forever' THEN '9999-12-31 00:00:00+00' ELSE to_timestamp(b.end_time) END,
    COALESCE(b.ban_reason, ''), CASE WHEN b.status = 0 THEN to_timestamp(NULLIF(b.unban_time, 0)) END,
    CASE WHEN b.status = 0 AND b.unban_time > 0 THEN COALESCE(NULLIF(b.unban_operator_uid, 0), b.operator_uid) END,
    COALESCE(b.unban_reason, '')
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS b (
    id bigint, uid bigint, operator_uid bigint, ban_type text, ban_action text, start_time bigint, end_time bigint,
    ban_reason text, status integer, unban_time bigint, unban_operator_uid bigint, unban_reason text
)
WHERE src.table_name = 'bbs_blackhouse';

UPDATE users u SET silenced_until = active.silenced, suspended_until = active.suspended
FROM (
    SELECT user_id, max(ends_at) FILTER (WHERE kind = 'silence') AS silenced,
        max(ends_at) FILTER (WHERE kind IN ('suspend', 'login')) AS suspended
    FROM member_penalties WHERE revoked_at IS NULL AND ends_at > now() GROUP BY user_id
) active WHERE u.id = active.user_id;

DO $$ BEGIN
    IF EXISTS (SELECT FROM php_members p JOIN users u ON u.id = p.uid
        WHERE (p.status = 2) IS DISTINCT FROM (u.suspended_until IS NOT NULL)) THEN
        RAISE EXCEPTION 'Account status conflicts with the penalty history';
    END IF;
END $$;

INSERT INTO nodes (id, slug, name, description, is_public, sort_order, show_on_home, created_at)
OVERRIDING SYSTEM VALUE
SELECT n.node_id, n.slug, n.name, COALESCE(n."desc", ''), n.status = 0, n.sort, n.show_in_home <> 0, NULL
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS n (
    node_id bigint, slug text, name text, "desc" text, status integer, sort integer, show_in_home integer
)
WHERE src.table_name = 'bbs_node';

CREATE TEMP TABLE php_topics ON COMMIT DROP AS
SELECT t.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS t (
    topic_id bigint, node_id bigint, uid bigint, title text, content text, views bigint, last_reply_time bigint,
    is_top integer, is_essence integer, is_closed integer, is_sink integer, highlight_color text, highlight_bold integer,
    status integer, create_time bigint, update_time bigint
)
WHERE src.table_name = 'bbs_topic';

CREATE TEMP TABLE php_replies ON COMMIT DROP AS
SELECT r.*, (row_number() OVER (PARTITION BY r.topic_id ORDER BY r.floor, r.reply_id) + 1)::integer AS position
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS r (
    reply_id bigint, topic_id bigint, uid bigint, content text, content_html text, floor integer,
    reply_to_floor integer, reply_to_uid bigint, create_time bigint, status integer
)
WHERE src.table_name = 'bbs_reply';
CREATE UNIQUE INDEX ON php_replies (topic_id, floor, reply_id);

INSERT INTO topics (id, node_id, author_id, slug, title, created_at, last_activity_at, view_count,
    is_pinned, is_node_pinned, is_featured, is_locked, feed_rank_at, is_highlighted, highlight_color,
    highlight_bold, deleted_at)
OVERRIDING SYSTEM VALUE
SELECT t.topic_id, t.node_id, t.uid, t.topic_id::text, t.title, to_timestamp(t.create_time),
    to_timestamp(GREATEST(t.create_time, t.last_reply_time)), t.views, t.is_top = 2, t.is_top <> 0,
    t.is_essence <> 0, t.is_closed <> 0, CASE WHEN t.is_sink <> 0 THEN '-infinity'::timestamptz END,
    COALESCE(t.highlight_color <> '', false) OR t.highlight_bold <> 0,
    COALESCE(NULLIF(lower(t.highlight_color), ''), 'accent'), t.highlight_bold <> 0,
    CASE WHEN t.status <> 0 THEN to_timestamp(GREATEST(t.create_time, t.update_time)) END
FROM php_topics t
ORDER BY t.topic_id;

WITH identities AS (SELECT COALESCE(max(reply_id), 0) AS reserved FROM php_replies), inserted AS (
    INSERT INTO posts (id, topic_id, author_id, position, body, body_markdown, created_at)
    OVERRIDING SYSTEM VALUE
    SELECT reserved + topic_id, topic_id, uid, 1, content, true, to_timestamp(create_time) FROM php_topics CROSS JOIN identities
    RETURNING id, topic_id
)
INSERT INTO php_legacy.post_map (source_table, source_id, topic_id, post_id, source_floor)
SELECT 'bbs_topic', topic_id, topic_id, id, NULL FROM inserted;

CREATE TEMP TABLE php_ordered_replies ON COMMIT DROP AS
SELECT r.*, parent.position AS parent_position
FROM php_replies r LEFT JOIN LATERAL (
    SELECT p.position FROM php_replies p
    WHERE p.topic_id = r.topic_id AND p.floor = r.reply_to_floor AND p.uid = r.reply_to_uid AND p.position < r.position
    ORDER BY p.position DESC LIMIT 1
) parent ON true;

DO $$ BEGIN
    IF EXISTS (SELECT FROM php_ordered_replies WHERE reply_to_floor > 0 AND parent_position IS NULL) THEN
        RAISE EXCEPTION 'A historical reply target has no mapped parent';
    END IF;
END $$;

WITH inserted AS (
    INSERT INTO posts (id, topic_id, author_id, position, body, body_markdown, created_at,
        reply_to_position, is_hidden, deleted_at, hidden_before_trash)
    OVERRIDING SYSTEM VALUE
    SELECT reply_id, topic_id, uid, position, COALESCE(NULLIF(content, ''), ' '), true, to_timestamp(create_time),
        parent_position, status <> 0, CASE WHEN status <> 0 THEN to_timestamp(create_time) END, CASE WHEN status <> 0 THEN false END
    FROM php_ordered_replies ORDER BY topic_id, position
    RETURNING id, topic_id
)
INSERT INTO php_legacy.post_map (source_table, source_id, topic_id, post_id, source_floor)
SELECT 'bbs_reply', r.reply_id, p.topic_id, p.id, r.floor FROM inserted p JOIN php_ordered_replies r ON r.reply_id = p.id;

UPDATE topics t SET reply_count = r.total FROM (
    SELECT topic_id, count(*) FILTER (WHERE status = 0)::integer AS total FROM php_replies GROUP BY topic_id
) r WHERE r.topic_id = t.id;

DO $$ DECLARE
    relation text;
    next_id bigint;
BEGIN
    FOREACH relation IN ARRAY ARRAY['users', 'nodes', 'topics', 'posts', 'member_penalties'] LOOP
        EXECUTE format('SELECT COALESCE(max(id), 0) + 1 FROM %I', relation) INTO next_id;
        EXECUTE format('ALTER SEQUENCE %s RESTART WITH %s', pg_get_serial_sequence(relation, 'id'), next_id);
    END LOOP;
END $$;

DROP VIEW php_members, php_settings;
