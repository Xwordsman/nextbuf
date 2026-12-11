ALTER TABLE posts
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN hidden_before_trash boolean,
    ADD COLUMN destroyed_at timestamptz,
    DROP CONSTRAINT posts_body_check,
    ADD CONSTRAINT posts_body_check CHECK (
        (destroyed_at IS NULL AND char_length(body) > 0)
        OR (destroyed_at IS NOT NULL AND body = '')
    ),
    ADD CONSTRAINT posts_trash_state_check CHECK (
        (deleted_at IS NULL AND hidden_before_trash IS NULL)
        OR (position > 1 AND is_hidden AND deleted_at IS NOT NULL
            AND hidden_before_trash IS NOT NULL AND destroyed_at IS NULL)
    ),
    ADD CONSTRAINT posts_destroyed_state_check CHECK (
        destroyed_at IS NULL OR (position > 1 AND is_hidden AND reply_to_position IS NULL)
    );

CREATE INDEX posts_admin_replies_idx ON posts (id DESC)
    WHERE position > 1 AND destroyed_at IS NULL;
