CREATE TEMP TABLE php_topic_reads ON COMMIT DROP AS
SELECT r.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS r (
    uid bigint, topic_id bigint, last_read_floor integer, last_read_time bigint, read_seconds integer
)
WHERE src.table_name = 'bbs_topic_user';

INSERT INTO trust_topic_visits (user_id, topic_id, first_seen_at)
SELECT r.uid, r.topic_id, to_timestamp(r.last_read_time)
FROM php_topic_reads r JOIN topics t ON t.id = r.topic_id;

INSERT INTO trust_post_reads (user_id, post_id, first_read_at)
SELECT r.uid, m.post_id, to_timestamp(r.last_read_time) FROM php_topic_reads r
JOIN php_legacy.post_map m ON m.topic_id = r.topic_id AND m.source_floor BETWEEN 1 AND r.last_read_floor
JOIN posts p ON p.id = m.post_id AND NOT p.is_hidden AND p.deleted_at IS NULL;

INSERT INTO trust_visit_days (user_id, day, reading_seconds, posts_read)
SELECT uid, (to_timestamp(last_read_time) AT TIME ZONE 'UTC')::date, sum(read_seconds), sum(last_read_floor)
FROM php_topic_reads GROUP BY 1, 2;

SELECT php_legacy.restore_reading_history();

INSERT INTO post_reports (id, post_id, reporter_id, reason, kind, created_at, resolved_at, resolved_by, resolution)
OVERRIDING SYSTEM VALUE
SELECT r.report_id, m.post_id, r.uid, concat_ws('：', NULLIF(r.reason, ''), NULLIF(r.content, '')), 'other', to_timestamp(r.create_time),
    CASE WHEN r.status <> 0 THEN to_timestamp(r.handled_time) END,
    CASE WHEN r.status <> 0 THEN r.handler_uid END,
    CASE r.status WHEN 1 THEN 'hidden' WHEN 2 THEN 'dismissed' END
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS r (
    report_id bigint, uid bigint, target_type text, target_id bigint, reason text, content text,
    create_time bigint, handled_time bigint, handler_uid bigint, status integer
)
JOIN php_legacy.post_map m ON m.source_table = 'bbs_' || r.target_type AND m.source_id = r.target_id
WHERE src.table_name = 'bbs_report';

UPDATE badges b SET description = p.description, grade = CASE p.level WHEN 1 THEN 'gold' WHEN 2 THEN 'silver' WHEN 3 THEN 'bronze' END,
    category = p.group_name, repeatable = p.multiple_grant <> 0, sort_order = p.sort,
    rule = CASE WHEN b.rule = 'unavailable' AND p.status = 0 THEN 'manual' ELSE b.rule END,
    enabled = p.status = 0
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
    id bigint, name text, description text, level integer, group_name text, multiple_grant integer, sort integer, status integer
)
WHERE src.table_name = 'bbs_badge' AND b.id = p.id AND b.name = p.name;

WITH grants AS (
    SELECT g.*, row_number() OVER (PARTITION BY g.uid,g.badge_id ORDER BY g.create_time,g.id) AS grant_number
    FROM php_legacy.source_rows src
    CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS g (
        id bigint, uid bigint, badge_id bigint, create_time bigint, granted_by bigint, granted_reason text
    )
    WHERE src.table_name = 'bbs_user_badge'
)
INSERT INTO badge_grants (id, badge_id, user_id, granted_by, occurrence, automatic, reason, granted_at, read_at, imported)
OVERRIDING SYSTEM VALUE
SELECT g.id, g.badge_id, g.uid, NULLIF(g.granted_by, 0),
    CASE WHEN NOT b.repeatable AND g.grant_number = 1 THEN 'once' ELSE 'php:' || g.id END,
    g.granted_by = 0, COALESCE(g.granted_reason, ''), to_timestamp(g.create_time), to_timestamp(g.create_time), true
FROM grants g JOIN badges b ON b.id = g.badge_id;

INSERT INTO badge_titles (user_id, badge_id)
SELECT p.uid, p.primary_badge_id FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (uid bigint, primary_badge_id bigint)
JOIN badges b ON b.id = p.primary_badge_id
WHERE src.table_name = 'bbs_user' AND p.primary_badge_id > 0;

INSERT INTO user_invites (id, code, inviter_id, source, created_at, expires_at, used_at, used_by,
    revoked_at, inviter_reward, new_member_reward, registration_reward_override)
OVERRIDING SYSTEM VALUE
SELECT i.id, i.code, NULLIF(i.uid, 0), CASE WHEN i.uid = 0 THEN 'system' ELSE 'import' END,
    to_timestamp(i.create_time), to_timestamp(NULLIF(i.expire_time, 0)),
    CASE WHEN i.status = 1 THEN to_timestamp(i.used_time) END,
    CASE WHEN i.status = 1 THEN NULLIF(i.used_uid, 0) END,
    CASE WHEN i.status = 2 THEN to_timestamp(i.create_time) END,
    i.inviter_reward, i.invitee_reward, CASE WHEN i.uid = 0 THEN i.invitee_reward END
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS i (
    id bigint, uid bigint, code text, create_time bigint, expire_time bigint, used_time bigint, used_uid bigint,
    status integer, inviter_reward bigint, invitee_reward bigint
)
WHERE src.table_name = 'bbs_invite_code';

INSERT INTO post_tips (id, sender_id, recipient_id, topic_id, post_id, position, request_key,
    gross, fee, anonymous, note, created_at, read_at, imported)
OVERRIDING SYSTEM VALUE
SELECT i.id, i.uid, i.to_uid, i.topic_id, p.id, p.position, 'php:' || i.id,
    i.amount, i.fee, i.is_anonymous <> 0, COALESCE(i.message, ''), to_timestamp(i.create_time), to_timestamp(i.create_time), true
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS i (
    id bigint, uid bigint, to_uid bigint, topic_id bigint, reply_id bigint, amount bigint, fee bigint,
    actual_amount bigint, is_anonymous integer, message text, create_time bigint
)
JOIN php_legacy.post_map m ON m.topic_id = i.topic_id AND m.source_table = CASE WHEN i.reply_id = 0 THEN 'bbs_topic' ELSE 'bbs_reply' END
    AND m.source_id = COALESCE(NULLIF(i.reply_id, 0), i.topic_id)
JOIN posts p ON p.id = m.post_id
WHERE src.table_name = 'bbs_tip_log' AND i.actual_amount = i.amount - i.fee;

INSERT INTO legacy_member_notifications (id, recipient_id, sender_id, topic_id, post_id, kind, created_at, read_at, note)
SELECT i.id, i.uid, NULLIF(i.from_uid, 0), t.id, m.post_id, i.type, to_timestamp(i.create_time),
    CASE WHEN i.is_read <> 0 THEN to_timestamp(i.create_time) END, COALESCE(i.note, '')
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS i (
    id bigint, uid bigint, from_uid bigint, topic_id bigint, reply_id bigint, type smallint,
    create_time bigint, is_read integer, note text
)
LEFT JOIN topics t ON t.id = i.topic_id
LEFT JOIN php_legacy.post_map m ON m.topic_id = t.id AND m.source_table = 'bbs_reply' AND m.source_id = i.reply_id
WHERE src.table_name = 'bbs_notification';

DO $$ DECLARE
    relation text;
    next_id bigint;
BEGIN
    FOREACH relation IN ARRAY ARRAY['post_reports', 'badge_grants', 'user_invites', 'post_tips'] LOOP
        EXECUTE format('SELECT COALESCE(max(id), 0) + 1 FROM %I', relation) INTO next_id;
        EXECUTE format('ALTER SEQUENCE %s RESTART WITH %s', pg_get_serial_sequence(relation, 'id'), next_id);
    END LOOP;
END $$;
