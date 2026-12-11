ALTER TABLE posts ADD COLUMN submission_key text;

CREATE UNIQUE INDEX posts_reply_submission_idx ON posts (topic_id, author_id, submission_key)
    WHERE submission_key IS NOT NULL;
