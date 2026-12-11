-- Existing accounts have an unknown signup time. The first-day limits only
-- apply to accounts registered after this migration.
ALTER TABLE users ADD COLUMN registered_at timestamptz;
ALTER TABLE users ALTER COLUMN registered_at SET DEFAULT now();
ALTER TABLE users ADD COLUMN trust_level smallint NOT NULL DEFAULT 0 CHECK (trust_level BETWEEN 0 AND 4);
ALTER TABLE users ADD COLUMN trust_locked boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN trust_promoted_at timestamptz;
ALTER TABLE users ADD COLUMN trust_reviewed_at timestamptz;
CREATE INDEX users_trust_review_idx ON users (trust_reviewed_at NULLS FIRST, id)
    WHERE NOT trust_locked AND trust_level < 4;

ALTER TABLE reply_reactions ADD COLUMN created_at timestamptz;
ALTER TABLE reply_reactions ALTER COLUMN created_at SET DEFAULT now();
UPDATE reply_reactions l SET created_at = event.created_at
FROM (
    SELECT DISTINCT ON (post_id, actor_id) post_id, actor_id, event_type, created_at
    FROM forum_events WHERE event_type IN ('post_liked', 'post_unliked')
    ORDER BY post_id, actor_id, id DESC
) event
WHERE l.kind = 'like' AND l.post_id = event.post_id AND l.user_id = event.actor_id
    AND event.event_type = 'post_liked';
CREATE INDEX reply_reactions_likes_user_idx ON reply_reactions (user_id, created_at) WHERE kind = 'like';
CREATE INDEX topics_author_time_idx ON topics (author_id, created_at DESC);
CREATE INDEX posts_author_time_idx ON posts (author_id, created_at DESC);

CREATE TABLE trust_settings (
    level smallint PRIMARY KEY CHECK (level BETWEEN 0 AND 4),
    settings jsonb NOT NULL
);

CREATE TABLE trust_topic_visits (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    topic_id bigint NOT NULL REFERENCES topics ON DELETE CASCADE,
    first_seen_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, topic_id)
);

CREATE TABLE trust_post_reads (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    post_id bigint NOT NULL REFERENCES posts ON DELETE CASCADE,
    first_read_at timestamptz NOT NULL,
    PRIMARY KEY (user_id, post_id)
);

CREATE TABLE trust_visit_days (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    day date NOT NULL,
    reading_seconds integer NOT NULL DEFAULT 0 CHECK (reading_seconds >= 0),
    posts_read integer NOT NULL DEFAULT 0 CHECK (posts_read >= 0),
    PRIMARY KEY (user_id, day)
);

CREATE TABLE trust_reading_clock (
    user_id bigint PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    sampled_at timestamptz NOT NULL
);

CREATE TABLE trust_level_changes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    actor_id bigint REFERENCES users,
    previous_level smallint NOT NULL CHECK (previous_level BETWEEN 0 AND 4),
    level smallint NOT NULL CHECK (level BETWEEN 0 AND 4),
    locked boolean NOT NULL,
    changed_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX trust_level_changes_automatic_idx ON trust_level_changes (user_id, id DESC) WHERE actor_id IS NULL;
