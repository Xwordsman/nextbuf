CREATE TEMP TABLE php_enhance_rows ON COMMIT DROP AS
SELECT substring(table_name FROM length('bbs_post_enhance_') + 1) AS kind, payload::jsonb AS data
FROM php_legacy.source_rows WHERE table_name LIKE 'bbs\_post\_enhance\_%';

CREATE TEMP TABLE php_poll_options ON COMMIT DROP AS
SELECT o.*, row_number() OVER (PARTITION BY poll_id ORDER BY sort, option_id)::integer AS choice
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS o (poll_id bigint, option_id bigint, sort integer, title text)
WHERE src.kind = 'poll_option';

INSERT INTO post_enhancements (topic_id, owner_id, kind, config, deadline, created_at)
SELECT p.topic_id, p.uid, 'poll', jsonb_build_object('Kind', 'poll', 'Choices', CASE WHEN p.mode = 1 THEN 1 ELSE p.max_choices END,
    'Results', CASE WHEN p.is_visible = 0 THEN 'public' ELSE 'legacy-after-vote' END,
    'Options', (SELECT jsonb_agg(title ORDER BY choice) FROM php_poll_options o WHERE o.poll_id = p.poll_id)),
    to_timestamp(NULLIF(p.expire_time, 0)), to_timestamp(p.create_time)
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS p (
    poll_id bigint, topic_id bigint, uid bigint, mode integer, max_choices integer,
    expire_time bigint, is_visible integer, create_time bigint
)
WHERE src.kind = 'poll';

INSERT INTO post_enhancement_members (topic_id, user_id, choices, created_at)
SELECT v.topic_id, v.uid, array_agg(o.choice ORDER BY o.choice), to_timestamp(min(v.create_time))
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS v (poll_id bigint, topic_id bigint, uid bigint, option_id bigint, create_time bigint)
JOIN php_poll_options o USING (poll_id, option_id)
WHERE src.kind = 'poll_vote'
GROUP BY v.topic_id, v.uid
ORDER BY min(v.create_time), v.topic_id, v.uid;

CREATE TEMP TABLE php_bounties ON COMMIT DROP AS
SELECT b.*, p.id AS accepted_id, p.position AS accepted_position
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS b (
    topic_id bigint, uid bigint, amount bigint, status integer, adopted_reply_id bigint, adopted_uid bigint,
    create_time bigint, adopt_time bigint
)
LEFT JOIN php_legacy.post_map m ON m.source_table = 'bbs_reply' AND m.source_id = b.adopted_reply_id AND m.topic_id = b.topic_id
LEFT JOIN posts p ON p.id = m.post_id
WHERE src.kind = 'bounty';

INSERT INTO post_enhancements (topic_id, owner_id, kind, status, config, remaining, accepted_position, created_at, closed_at)
SELECT topic_id, uid, 'bounty', CASE WHEN status = 0 THEN 'open' ELSE 'settled' END,
    jsonb_build_object('Kind', 'bounty', 'Amount', amount), CASE WHEN status = 0 THEN amount ELSE 0 END,
    accepted_position, to_timestamp(create_time), to_timestamp(NULLIF(adopt_time, 0))
FROM php_bounties;

INSERT INTO post_enhancement_members (topic_id, user_id, post_id, amount, created_at)
SELECT topic_id, adopted_uid, accepted_id, amount, to_timestamp(adopt_time)
FROM php_bounties WHERE status = 1;

CREATE TEMP TABLE php_lottery_prizes ON COMMIT DROP AS
SELECT p.*, row_number() OVER (PARTITION BY lottery_id ORDER BY sort, prize_id)::integer AS prize,
    COALESCE(NULLIF(winners_json, ''), '[]')::jsonb AS winners
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS p (
    lottery_id bigint, prize_id bigint, prize_name text, quota integer, sort integer, codes_text text, winners_json text
)
WHERE src.kind = 'lottery_prize';

CREATE TEMP TABLE php_lottery_winners ON COMMIT DROP AS
SELECT p.lottery_id, p.prize, (w.data->>'uid')::bigint AS uid, w.slot::integer AS slot, COALESCE(w.data->>'code', '') AS code
FROM php_lottery_prizes p CROSS JOIN LATERAL jsonb_array_elements(p.winners) WITH ORDINALITY AS w(data, slot);

CREATE TEMP TABLE php_lottery_entries ON COMMIT DROP AS
SELECT e.*, m.post_id, w.prize, w.slot
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS e (id bigint, lottery_id bigint, topic_id bigint, uid bigint, reply_id bigint, create_time bigint)
LEFT JOIN php_legacy.post_map m ON m.source_table = 'bbs_reply' AND m.source_id = e.reply_id AND m.topic_id = e.topic_id
LEFT JOIN php_lottery_winners w ON w.lottery_id = e.lottery_id AND w.uid = e.uid
WHERE src.kind = 'lottery_participant';

INSERT INTO post_enhancements (topic_id, owner_id, kind, status, config, deadline, created_at, closed_at)
SELECT l.topic_id, l.uid, 'lottery', CASE WHEN l.status = 0 THEN 'open' ELSE 'settled' END,
    jsonb_build_object('Kind', 'lottery', 'Amount', l.cost_per_user, 'LegacyReply', l.reply_content,
        'LegacyManualDraw', l.join_type = 2, 'Prizes', prizes.data), to_timestamp(NULLIF(l.draw_time, 0)),
    to_timestamp(l.create_time), CASE WHEN l.status <> 0 THEN to_timestamp(
        CASE WHEN l.join_type = 1 THEN greatest(l.create_time, l.draw_time)
            ELSE greatest(l.create_time, (SELECT max(create_time) FROM php_lottery_entries e WHERE e.lottery_id = l.lottery_id)) END) END
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS l (
    lottery_id bigint, topic_id bigint, uid bigint, draw_time bigint, join_type integer,
    cost_per_user bigint, reply_content text, status integer, create_time bigint
)
CROSS JOIN LATERAL (
    SELECT jsonb_agg(jsonb_build_object('Name', p.prize_name, 'Reward', p.prize_name, 'Quota', p.quota,
        'Codes', CASE WHEN l.status = 0 THEN raw_codes.data ELSE winning_codes.data END) ORDER BY p.prize) AS data
    FROM php_lottery_prizes p
    LEFT JOIN LATERAL (
        SELECT jsonb_agg(trim(code) ORDER BY position) AS data
        FROM regexp_split_to_table(replace(p.codes_text, chr(13), ''), chr(10)) WITH ORDINALITY AS raw(code, position)
        WHERE trim(code) NOT IN ('', '0')
    ) raw_codes ON l.status = 0
    LEFT JOIN LATERAL (
        SELECT jsonb_agg(w.code ORDER BY w.slot) AS data FROM php_lottery_winners w
        WHERE w.lottery_id = p.lottery_id AND w.prize = p.prize
    ) winning_codes ON l.status <> 0
    WHERE p.lottery_id = l.lottery_id
) prizes
WHERE src.kind = 'lottery';

INSERT INTO post_enhancement_members (topic_id, user_id, post_id, prize, prize_slot, created_at)
SELECT topic_id, uid, post_id, prize, slot, to_timestamp(create_time)
FROM php_lottery_entries ORDER BY id;

CREATE TEMP TABLE php_packet_claims ON COMMIT DROP AS
SELECT l.*, m.post_id
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS l (
    id bigint, packet_id bigint, topic_id bigint, uid bigint, reply_id bigint, amount bigint, is_best integer, create_time bigint
)
LEFT JOIN php_legacy.post_map m ON m.source_table = 'bbs_reply' AND m.source_id = l.reply_id AND m.topic_id = l.topic_id
WHERE src.kind = 'redpacket_log';

INSERT INTO post_enhancements (topic_id, owner_id, kind, status, config, remaining, remaining_count, created_at, closed_at)
SELECT p.topic_id, p.uid, 'redpacket', CASE WHEN p.status = 0 THEN 'open' ELSE 'settled' END,
    jsonb_build_object('Kind', 'redpacket', 'Amount', p.total_amount, 'Count', p.total_num, 'Entry', 'reply',
        'Random', p.calc_type = 1, 'LegacyPacketShares', slices.data,
        'LegacyPacketUnavailable', p.status = 0 AND NOT slices.valid),
    p.remain_amount, p.remain_num, to_timestamp(p.create_time), CASE WHEN p.status <> 0 THEN to_timestamp(
        greatest(p.create_time, (SELECT max(create_time) FROM php_packet_claims l WHERE l.packet_id = p.packet_id))) END
FROM php_enhance_rows src
CROSS JOIN LATERAL jsonb_to_record(src.data) AS p (
    packet_id bigint, topic_id bigint, uid bigint, total_amount bigint, total_num integer,
    remain_amount bigint, remain_num integer, calc_type integer, dist_type integer, packets_json text, status integer, create_time bigint
)
CROSS JOIN LATERAL (
    SELECT CASE WHEN p.status = 0 AND count(*) = p.remain_num AND sum(share::bigint) = p.remain_amount AND min(share::bigint) > 0
        THEN jsonb_agg(share::bigint ORDER BY position) END AS data,
        COALESCE(count(*) = p.remain_num AND sum(share::bigint) = p.remain_amount AND min(share::bigint) > 0, false) AS valid
    FROM jsonb_array_elements_text(COALESCE(NULLIF(p.packets_json, ''), '[]')::jsonb) WITH ORDINALITY AS parts(share, position)
) slices
WHERE src.kind = 'redpacket';

INSERT INTO post_enhancement_members (topic_id, user_id, post_id, amount, created_at, legacy_packet_best)
SELECT topic_id, uid, post_id, amount, to_timestamp(create_time),
    CASE WHEN a.status = 'settled' THEN l.is_best <> 0 END
FROM php_packet_claims l JOIN post_enhancements a USING (topic_id) ORDER BY l.id;

DO $$
BEGIN
    IF EXISTS (
        SELECT (data->>'topic_id')::bigint, data->>'enhance_type' FROM php_enhance_rows WHERE kind = 'topic'
        EXCEPT SELECT topic_id, kind FROM post_enhancements
    ) OR (SELECT count(*) FROM post_enhancements) <> (SELECT count(*) FROM php_enhance_rows WHERE kind = 'topic')
       OR (SELECT sum(cardinality(choices)) FROM post_enhancement_members) IS DISTINCT FROM
           (SELECT count(*) FROM php_enhance_rows WHERE kind = 'poll_vote')
       OR (SELECT count(*) FROM post_enhancement_members WHERE prize IS NOT NULL) <> (SELECT count(*) FROM php_lottery_winners)
       OR (SELECT sum(jsonb_array_length(config->'Prizes')) FROM post_enhancements WHERE kind = 'lottery') <>
           (SELECT count(*) FROM php_lottery_prizes)
       OR (SELECT count(*) FROM post_enhancement_members) <>
           (SELECT count(*) FROM php_bounties WHERE status = 1) + (SELECT count(*) FROM php_lottery_entries)
           + (SELECT count(*) FROM php_packet_claims) + (SELECT count(DISTINCT (data->>'topic_id', data->>'uid')) FROM php_enhance_rows WHERE kind = 'poll_vote')
       OR EXISTS (SELECT FROM php_enhance_rows WHERE kind = 'redpacket' AND data->>'dist_type' <> '1') THEN
        RAISE EXCEPTION 'Legacy post enhancement records failed reconciliation';
    END IF;
END $$;
