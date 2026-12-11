ALTER TABLE posts ADD COLUMN reply_to_position integer;
ALTER TABLE posts ADD CONSTRAINT posts_reply_target_earlier CHECK (reply_to_position < position);
ALTER TABLE posts ADD CONSTRAINT posts_reply_target_fk
    FOREIGN KEY (topic_id, reply_to_position) REFERENCES posts (topic_id, position);

ALTER TABLE reply_notifications DROP CONSTRAINT reply_notifications_pkey;
ALTER TABLE reply_notifications ADD PRIMARY KEY (post_id, recipient_id);

CREATE TABLE reply_reactions (
    post_id bigint NOT NULL REFERENCES posts (id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('like', 'bookmark')),
    PRIMARY KEY (post_id, kind, user_id)
);

CREATE INDEX reply_bookmarks_user_idx ON reply_reactions (user_id, post_id DESC) WHERE kind = 'bookmark';

CREATE TABLE user_blocks (
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    blocked_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, blocked_id),
    CHECK (user_id <> blocked_id)
);
