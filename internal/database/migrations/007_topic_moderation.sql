ALTER TABLE topics
    ADD COLUMN is_locked boolean NOT NULL DEFAULT false,
    ADD COLUMN is_hidden boolean NOT NULL DEFAULT false;

ALTER TABLE posts
    ADD COLUMN is_hidden boolean NOT NULL DEFAULT false,
    ADD COLUMN revision integer NOT NULL DEFAULT 0 CHECK (revision >= 0),
    ADD CONSTRAINT hidden_reply_only CHECK (position > 1 OR NOT is_hidden);

CREATE INDEX topics_hidden_idx ON topics (id DESC) WHERE is_hidden;
