ALTER TABLE node_memberships ALTER COLUMN joined_at SET DEFAULT clock_timestamp();

CREATE TABLE node_announcements (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id bigint NOT NULL REFERENCES nodes ON DELETE CASCADE,
    author_id bigint NOT NULL REFERENCES users,
    submission_key text NOT NULL,
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 120),
    body text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 4000),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    withdrawn_at timestamptz,
    UNIQUE (node_id, author_id, submission_key)
);
CREATE INDEX node_announcements_public_idx ON node_announcements (node_id, id DESC) WHERE withdrawn_at IS NULL;

CREATE TABLE node_notices (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind text NOT NULL,
    node_id bigint REFERENCES nodes ON DELETE CASCADE,
    announcement_id bigint UNIQUE REFERENCES node_announcements ON DELETE CASCADE,
    topic_id bigint REFERENCES topics ON DELETE CASCADE,
    application_id bigint REFERENCES node_applications ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (CASE kind
        WHEN 'node_announcement' THEN node_id IS NOT NULL AND announcement_id IS NOT NULL AND topic_id IS NULL AND application_id IS NULL
        WHEN 'node_new_topic' THEN node_id IS NOT NULL AND topic_id IS NOT NULL AND announcement_id IS NULL AND application_id IS NULL
        WHEN 'node_hot_topic' THEN node_id IS NOT NULL AND topic_id IS NOT NULL AND announcement_id IS NULL AND application_id IS NULL
        WHEN 'node_application' THEN node_id IS NULL AND application_id IS NOT NULL AND announcement_id IS NULL AND topic_id IS NULL
        WHEN 'node_moderation' THEN node_id IS NULL AND application_id IS NOT NULL AND announcement_id IS NULL AND topic_id IS NULL
        ELSE false END),
    UNIQUE (topic_id, kind),
    UNIQUE (application_id, kind)
);
CREATE INDEX node_notices_node_idx ON node_notices (node_id, created_at DESC) WHERE node_id IS NOT NULL;
CREATE INDEX node_notices_moderation_idx ON node_notices (id DESC) WHERE kind = 'node_moderation';

INSERT INTO node_notices (kind, application_id, created_at)
SELECT 'node_moderation', id, created_at FROM node_applications WHERE status = 'pending';

CREATE TABLE node_notice_reads (
    notice_id bigint NOT NULL REFERENCES node_notices ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    PRIMARY KEY (notice_id, user_id)
);
CREATE INDEX node_notice_reads_user_idx ON node_notice_reads (user_id, notice_id);

ALTER TABLE forum_events ADD COLUMN node_announcement_id bigint;
