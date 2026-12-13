-- PHP kept one last-read timestamp per topic, but also kept lifetime totals.
-- Preserve the totals separately: invented visit dates would grant streak badges.
CREATE TABLE trust_reading_history (
    user_id bigint PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    active_days integer NOT NULL CHECK (active_days >= 0),
    last_day date,
    extra_seconds bigint NOT NULL CHECK (extra_seconds >= 0),
    extra_posts bigint NOT NULL CHECK (extra_posts >= 0)
);

CREATE VIEW trust_reading_totals AS
SELECT u.id AS user_id,
    greatest(d.visits, h.active_days + d.later_visits) AS visits,
    greatest(d.last_day, h.last_day) AS last_day,
    d.seconds + coalesce(h.extra_seconds, 0) AS seconds,
    d.posts + coalesce(h.extra_posts, 0) AS posts
FROM users u LEFT JOIN trust_reading_history h ON h.user_id = u.id
CROSS JOIN LATERAL (
    SELECT count(*) AS visits, count(*) FILTER (WHERE h.last_day IS NULL OR day > h.last_day) AS later_visits,
        max(day) AS last_day, coalesce(sum(reading_seconds), 0) AS seconds, coalesce(sum(posts_read), 0) AS posts
    FROM trust_visit_days WHERE user_id = u.id
) d;

-- Use only the immutable archive for the difference, including on upgrades
-- where members have already read more posts on the day of the cutover.
CREATE FUNCTION php_legacy.restore_reading_history() RETURNS void LANGUAGE sql AS $$
    WITH reads AS (
        SELECT r.uid, max((to_timestamp(r.last_read_time) AT TIME ZONE 'UTC')::date) AS last_day,
            sum(r.read_seconds) AS seconds, sum(r.last_read_floor) AS posts
        FROM php_legacy.source_rows src
        CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS r (
            uid bigint, last_read_time bigint, read_seconds integer, last_read_floor integer
        ) WHERE src.table_name = 'bbs_topic_user' GROUP BY r.uid
    )
    INSERT INTO trust_reading_history (user_id, active_days, last_day, extra_seconds, extra_posts)
    SELECT p.uid, greatest(p.active_days, 0),
        greatest(r.last_day, CASE WHEN pg_input_is_valid(p.last_active_date, 'date') THEN p.last_active_date::date END),
        greatest(p.read_time_seconds - coalesce(r.seconds, 0), 0),
        greatest(p.read_posts_count - coalesce(r.posts, 0), 0)
    FROM php_legacy.source_rows src
    CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
        uid bigint, username text, active_days integer, last_active_date text, read_time_seconds bigint, read_posts_count bigint
    )
    JOIN users u ON u.id = p.uid AND u.username = lower(p.username)
    LEFT JOIN reads r ON r.uid = p.uid
    WHERE src.table_name = 'bbs_user'
    ON CONFLICT (user_id) DO NOTHING;
$$;

SELECT php_legacy.restore_reading_history() WHERE EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'history');

-- Only the original PHP import wrote a zero-day TL3 window. Keep any
-- subsequently configured rolling rules and manual level changes intact.
WITH fixed AS (
    UPDATE trust_settings SET settings = settings || jsonb_build_object(
        'CumulativePromotion', true, 'WindowDays', greatest(100, (settings->>'Days')::integer), 'GraceDays', 100,
        'TopicPercent', 25, 'TopicCap', 250, 'PostPercent', 25, 'PostCap', 2000, 'MaxFlags', 5)
    WHERE level = 3 AND settings->>'WindowDays' = '0'
        AND EXISTS (SELECT FROM php_legacy.import_steps WHERE name = 'settings')
    RETURNING level
), restored AS (
    UPDATE users u SET trust_level = 3, trust_promoted_at = now(), trust_reviewed_at = NULL
    FROM php_legacy.source_rows src
    CROSS JOIN LATERAL jsonb_to_record(src.payload::jsonb) AS p (
        uid bigint, username text, trust_level smallint, trust_level_locked integer
    )
    JOIN trust_level_changes c ON c.user_id = p.uid
    JOIN php_legacy.import_steps s ON s.name = 'settings' AND c.changed_at >= s.completed_at
    WHERE EXISTS (SELECT FROM fixed) AND src.table_name = 'bbs_user'
        AND u.id = p.uid AND u.username = lower(p.username) AND p.trust_level = 3 AND p.trust_level_locked = 0
        AND u.trust_level = 2 AND NOT u.trust_locked AND u.account_closed_at IS NULL
        AND c.actor_id IS NULL AND NOT c.locked AND c.previous_level = 3 AND c.level = 2
        AND NOT EXISTS (SELECT FROM trust_level_changes other WHERE other.user_id = u.id AND other.id <> c.id)
    RETURNING u.id
)
INSERT INTO trust_level_changes (user_id, previous_level, level, locked)
SELECT id, 2, 3, false FROM restored;

UPDATE trust_settings SET settings = settings || '{"CumulativePromotion":true}'::jsonb
WHERE level = 2 AND EXISTS (SELECT FROM trust_settings WHERE level = 3 AND settings->>'CumulativePromotion' = 'true');
