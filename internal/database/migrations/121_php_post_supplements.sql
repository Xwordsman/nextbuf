CREATE TABLE php_legacy.topic_appendices (
    id bigint PRIMARY KEY,
    post_id bigint NOT NULL REFERENCES posts ON DELETE CASCADE,
    body text NOT NULL,
    created_at timestamptz NOT NULL
);
CREATE INDEX php_topic_appendices_post_idx ON php_legacy.topic_appendices (post_id, created_at, id);

CREATE TABLE php_legacy.verification_map (
    source_table text NOT NULL,
    source_id bigint NOT NULL,
    verification_id bigint NOT NULL UNIQUE REFERENCES user_verifications ON DELETE CASCADE,
    PRIMARY KEY (source_table, source_id)
);
