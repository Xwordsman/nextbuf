CREATE TABLE user_follows (
    follower_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    followed_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (follower_id, followed_id),
    CHECK (follower_id <> followed_id)
);

CREATE INDEX user_follows_following_idx ON user_follows (follower_id, created_at DESC, followed_id DESC);
CREATE INDEX user_follows_followers_idx ON user_follows (followed_id, created_at DESC, follower_id DESC);

ALTER TABLE forum_events ADD COLUMN target_user_id bigint;
