INSERT INTO user_follows (follower_id, followed_id, created_at)
SELECT f.uid, f.follow_uid, to_timestamp(f.create_time) FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS f (uid bigint, follow_uid bigint, create_time bigint)
WHERE src.table_name = 'bbs_user_follow';

INSERT INTO reply_reactions (post_id, user_id, kind, created_at)
SELECT m.post_id, f.uid, CASE src.table_name WHEN 'bbs_like' THEN 'like' ELSE 'bookmark' END,
    to_timestamp(f.create_time)
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS f (uid bigint, target_type text, target_id bigint, create_time bigint)
JOIN php_legacy.post_map m ON m.source_table = 'bbs_' || f.target_type AND m.source_id = f.target_id
WHERE src.table_name IN ('bbs_like', 'bbs_favorite');

INSERT INTO node_bookmarks (user_id, node_id, created_at)
SELECT f.uid, f.target_id, to_timestamp(f.create_time)
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS f (uid bigint, target_type text, target_id bigint, create_time bigint)
WHERE src.table_name = 'bbs_favorite' AND f.target_type = 'node';

INSERT INTO point_first_likes (post_id, user_id)
SELECT m.post_id, f.liker_uid FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS f (liker_uid bigint, target_type text, target_id bigint)
JOIN php_legacy.post_map m ON m.source_table = 'bbs_' || f.target_type AND m.source_id = f.target_id
WHERE src.table_name = 'bbs_like_reward_claim';

INSERT INTO daily_checkins (user_id, checkin_day, checked_in_at, source, reward, streak)
SELECT c.uid, to_date(c.checkin_date, 'YYYYMMDD'), to_timestamp(c.checkin_time), 'import', c.reward, c.continuous_days
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS c (
    uid bigint, checkin_date text, checkin_time bigint, reward bigint, continuous_days integer
)
WHERE src.table_name = 'bbs_checkin';

INSERT INTO legacy_point_entries (id, user_id, kind, amount, balance_after, note, created_at)
SELECT p.id, p.uid, p.type, p.change, p.balance_after, COALESCE(p.note, ''), to_timestamp(p.create_time)
FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
    id bigint, uid bigint, type text, change bigint, balance_after bigint, note text, create_time bigint
)
WHERE src.table_name = 'bbs_balance_log';

CREATE TEMP TABLE php_conversations ON COMMIT DROP AS
SELECT c.* FROM php_legacy.source_rows src
CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS c (
    id bigint, user1_uid bigint, user2_uid bigint, user1_unread integer, user2_unread integer,
    user1_deleted integer, user2_deleted integer
)
WHERE src.table_name = 'bbs_conversation';

INSERT INTO private_conversations (id, member_low, member_high)
OVERRIDING SYSTEM VALUE
SELECT id, least(user1_uid, user2_uid), greatest(user1_uid, user2_uid) FROM php_conversations;

CREATE TEMP TABLE php_conversation_members ON COMMIT DROP AS
SELECT c.id, m.* FROM php_conversations c
CROSS JOIN LATERAL (VALUES
    (c.user1_uid, c.user1_unread, c.user1_deleted),
    (c.user2_uid, c.user2_unread, c.user2_deleted)
) m (user_id, unread, archived);

WITH message_order AS (
    SELECT m.*, row_number() OVER (PARTITION BY m.conversation_id, m.receiver_uid ORDER BY m.id DESC) AS newest
    FROM php_legacy.source_rows src
    CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS m (
        id bigint, conversation_id bigint, sender_uid bigint, receiver_uid bigint, content text, create_time bigint
    )
    WHERE src.table_name = 'bbs_message'
)
INSERT INTO private_messages (id, conversation_id, sender_id, recipient_id, body, submission_key, created_at, notification_read_at)
OVERRIDING SYSTEM VALUE
SELECT m.id, m.conversation_id, m.sender_uid, m.receiver_uid, m.content,
    translate(upper(md5('php-message:' || m.id::text)), '0189', 'WXYZ'), to_timestamp(m.create_time),
    CASE WHEN m.newest > members.unread THEN to_timestamp(m.create_time) END
FROM message_order m JOIN php_conversation_members members
    ON members.id = m.conversation_id AND members.user_id = m.receiver_uid;

INSERT INTO private_conversation_members (user_id, conversation_id, archived, last_read_id)
SELECT m.user_id, m.id, m.archived <> 0, COALESCE(max(p.id), 0)
FROM php_conversation_members m LEFT JOIN private_messages p
    ON p.conversation_id = m.id AND p.recipient_id = m.user_id AND p.notification_read_at IS NOT NULL
GROUP BY m.user_id, m.id, m.archived;

UPDATE private_conversations c SET last_message_id = m.id
FROM (SELECT conversation_id, max(id) AS id FROM private_messages GROUP BY conversation_id) m
WHERE c.id = m.conversation_id;

DO $$ DECLARE
    relation text;
    next_id bigint;
BEGIN
    IF EXISTS (
        SELECT FROM php_conversation_members legacy JOIN private_conversation_members m
            ON m.user_id = legacy.user_id AND m.conversation_id = legacy.id
        WHERE legacy.unread <> (SELECT count(*) FROM private_messages p
            WHERE p.conversation_id = m.conversation_id AND p.recipient_id = m.user_id AND p.id > m.last_read_id)
    ) THEN
        RAISE EXCEPTION 'The migrated private message unread counts differ';
    END IF;
    FOREACH relation IN ARRAY ARRAY['private_conversations', 'private_messages'] LOOP
        EXECUTE format('SELECT COALESCE(max(id), 0) + 1 FROM %I', relation) INTO next_id;
        EXECUTE format('ALTER SEQUENCE %s RESTART WITH %s', pg_get_serial_sequence(relation, 'id'), next_id);
    END LOOP;
END $$;
