CREATE TABLE php_legacy.import_steps (
    name text PRIMARY KEY,
    completed_at timestamptz NOT NULL DEFAULT statement_timestamp()
);

CREATE TABLE php_legacy.post_map (
    source_table text NOT NULL REFERENCES php_legacy.source_tables (name),
    source_id bigint NOT NULL,
    topic_id bigint NOT NULL,
    post_id bigint NOT NULL UNIQUE,
    source_floor integer,
    PRIMARY KEY (source_table, source_id)
);
