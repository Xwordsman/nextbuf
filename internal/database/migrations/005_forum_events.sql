CREATE TABLE forum_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_type text NOT NULL,
    node_id bigint NOT NULL,
    topic_id bigint NOT NULL,
    post_id bigint NOT NULL,
    actor_id bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
