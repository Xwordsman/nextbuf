ALTER TABLE site_settings ADD COLUMN checkin_settings jsonb NOT NULL
    DEFAULT '{"enabled": false, "automatic": false, "reward": 5}';

CREATE TABLE daily_checkins (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    checkin_day date NOT NULL,
    checked_in_at timestamptz NOT NULL,
    source text NOT NULL CHECK (source IN ('manual', 'automatic', 'import')),
    reward bigint NOT NULL CHECK (reward >= 0),
    streak integer NOT NULL CHECK (streak > 0),
    PRIMARY KEY (user_id, checkin_day)
);

CREATE INDEX daily_checkins_leaderboard_idx ON daily_checkins (checkin_day, user_id);

ALTER TABLE point_entries
    ADD COLUMN id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    ADD COLUMN checkin_day date,
    ALTER COLUMN topic_id DROP NOT NULL,
    ALTER COLUMN post_id DROP NOT NULL,
    DROP CONSTRAINT point_entries_kind_check;

ALTER TABLE point_entries
    ADD FOREIGN KEY (user_id, checkin_day) REFERENCES daily_checkins ON DELETE CASCADE,
    ADD CONSTRAINT point_entries_source_check CHECK (
        (kind IN ('topic', 'reply', 'topic_author', 'like') AND checkin_day IS NULL)
        OR (kind IN ('checkin', 'registration', 'admin_adjustment') AND topic_id IS NULL AND post_id IS NULL
            AND counterparty_id IS NULL AND revoked_at IS NULL AND (checkin_day IS NOT NULL) = (kind = 'checkin')
            AND (kind = 'admin_adjustment' OR amount > 0))
    );

CREATE UNIQUE INDEX point_entries_checkin_idx ON point_entries (user_id, checkin_day) WHERE checkin_day IS NOT NULL;
CREATE INDEX point_entries_history_idx ON point_entries (user_id, created_at DESC, id DESC);

INSERT INTO point_entries (user_id, kind, amount, created_at)
SELECT user_id, 'admin_adjustment', point_delta, created_at FROM admin_user_edits WHERE point_delta <> 0;
