ALTER TABLE users
    ADD COLUMN allow_followers boolean NOT NULL DEFAULT true,
    ADD COLUMN private_message_audience text NOT NULL DEFAULT 'everyone'
        CHECK (private_message_audience IN ('everyone', 'following', 'nobody')),
    ADD COLUMN mention_audience text NOT NULL DEFAULT 'everyone'
        CHECK (mention_audience IN ('everyone', 'following', 'nobody')),
    ADD COLUMN index_profile boolean NOT NULL DEFAULT false,
    ADD COLUMN public_likes boolean NOT NULL DEFAULT false;

CREATE TABLE user_node_blocks (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id bigint NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, node_id)
);

ALTER TABLE reply_notifications ADD COLUMN mentioned_at timestamptz;

CREATE INDEX reply_reactions_likes_idx ON reply_reactions (user_id, post_id DESC) WHERE kind = 'like';
