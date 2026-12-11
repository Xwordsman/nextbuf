ALTER TABLE site_settings ADD COLUMN point_settings jsonb NOT NULL DEFAULT '{
    "enabled": false, "name": "铜币", "initial": 0, "topic": {"mode": "free"}, "reply": {"mode": "free"},
    "daily_total": 50, "pair_limit": 5, "topic_limit": 3, "min_letters": 12
}';

UPDATE site_settings SET
    point_settings = point_settings || jsonb_build_object(
        'initial', COALESCE((registration_settings->>'initial_coins')::integer, 0),
        'enabled', COALESCE((registration_settings->>'initial_coins')::integer, 0) > 0
    ),
    registration_settings = registration_settings - 'initial_coins';

ALTER TABLE users
    ALTER COLUMN copper_balance TYPE bigint,
    ADD COLUMN point_debt bigint NOT NULL DEFAULT 0 CHECK (point_debt >= 0);

CREATE TABLE point_entries (
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    counterparty_id bigint REFERENCES users(id) ON DELETE SET NULL,
    topic_id bigint NOT NULL REFERENCES topics(id) ON DELETE CASCADE,
    post_id bigint NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('topic', 'reply', 'topic_author', 'like')),
    amount bigint NOT NULL CHECK (amount <> 0),
    created_at timestamptz NOT NULL,
    revoked_at timestamptz
);

CREATE INDEX point_entries_user_day_idx ON point_entries (user_id, created_at) WHERE amount > 0;
CREATE INDEX point_entries_pair_day_idx ON point_entries (
    LEAST(user_id, counterparty_id), GREATEST(user_id, counterparty_id), created_at
) WHERE amount > 0 AND counterparty_id IS NOT NULL;
CREATE INDEX point_entries_topic_idx ON point_entries (topic_id, post_id) WHERE amount > 0 AND revoked_at IS NULL;

CREATE TABLE point_first_likes (
    post_id bigint NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (post_id, user_id)
);

INSERT INTO point_first_likes (post_id, user_id)
SELECT post_id, user_id FROM reply_reactions WHERE kind = 'like'
UNION
SELECT p.id, u.id FROM forum_events e JOIN posts p ON p.id = e.post_id JOIN users u ON u.id = e.actor_id
WHERE e.event_type IN ('post_liked', 'post_unliked');
