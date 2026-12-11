-- The previous timestamps represented an hourly scan. Start the daily review
-- from a clean checkpoint without changing earned levels or grace periods.
UPDATE users SET trust_reviewed_at = NULL WHERE NOT trust_locked AND trust_level IN (2, 3);
DROP INDEX users_trust_review_idx;
CREATE INDEX users_trust_review_idx ON users (trust_reviewed_at NULLS FIRST, id)
    WHERE NOT trust_locked AND trust_level IN (2, 3);

CREATE TABLE member_penalties (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('silence', 'suspend')),
    actor_id bigint NOT NULL REFERENCES users,
    created_at timestamptz NOT NULL DEFAULT now(),
    ends_at timestamptz NOT NULL CHECK (ends_at > created_at),
    revoked_at timestamptz,
    revoked_by bigint REFERENCES users,
    CHECK ((revoked_at IS NULL) = (revoked_by IS NULL))
);
CREATE INDEX member_penalties_review_idx ON member_penalties (user_id, created_at DESC);
ALTER TABLE users ADD COLUMN silenced_until timestamptz, ADD COLUMN suspended_until timestamptz;

ALTER TABLE post_reports ADD COLUMN kind text NOT NULL DEFAULT 'other'
    CHECK (kind IN ('spam', 'inappropriate', 'off_topic', 'other'));
-- Legacy reports had no category. Preserve their actual resolution and leave
-- their category as other so they are not attributed to spam or abuse.
ALTER TABLE post_reports DROP CONSTRAINT post_reports_resolution_check;
ALTER TABLE post_reports ADD CHECK (resolution IN ('dismissed', 'confirmed', 'hidden'));
ALTER TABLE post_reports ALTER COLUMN kind DROP DEFAULT;
CREATE INDEX post_reports_reporter_time_idx ON post_reports (reporter_id, created_at DESC);
CREATE INDEX forum_events_likes_actor_time_idx ON forum_events (actor_id, created_at DESC)
    WHERE event_type = 'post_liked';
CREATE INDEX forum_events_edits_actor_time_idx ON forum_events (actor_id, created_at DESC)
    WHERE event_type IN ('topic_edited', 'post_edited');

UPDATE trust_settings SET settings = settings || jsonb_build_object(
    'DailyLikes', (ARRAY[50, 50, 75, 100, 150])[level + 1],
    'DailyReports', (ARRAY[20, 20, 30, 40, 60])[level + 1],
    'DailyEdits', (ARRAY[30, 30, 45, 60, 90])[level + 1],
    'EditMinutes', CASE WHEN level < 2 THEN 1440 ELSE 43200 END);
