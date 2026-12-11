CREATE TABLE users (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username text NOT NULL UNIQUE,
    display_name text NOT NULL CHECK (char_length(display_name) > 0)
);

CREATE TABLE nodes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    name text NOT NULL CHECK (char_length(name) > 0),
    description text NOT NULL DEFAULT '',
    is_public boolean NOT NULL DEFAULT true
);

CREATE TABLE topics (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    node_id bigint NOT NULL REFERENCES nodes (id),
    author_id bigint NOT NULL REFERENCES users (id),
    slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    title text NOT NULL CHECK (char_length(title) > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    last_activity_at timestamptz NOT NULL DEFAULT now(),
    reply_count integer NOT NULL DEFAULT 0 CHECK (reply_count >= 0)
);

CREATE INDEX topics_activity_idx ON topics (last_activity_at DESC, id DESC);
CREATE INDEX topics_node_activity_idx ON topics (node_id, last_activity_at DESC, id DESC);

CREATE TABLE posts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    topic_id bigint NOT NULL REFERENCES topics (id),
    author_id bigint NOT NULL REFERENCES users (id),
    position integer NOT NULL CHECK (position > 0),
    body text NOT NULL CHECK (char_length(body) > 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (topic_id, position)
);
