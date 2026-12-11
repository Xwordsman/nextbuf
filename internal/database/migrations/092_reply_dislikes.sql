ALTER TABLE reply_reactions DROP CONSTRAINT reply_reactions_kind_check;
ALTER TABLE reply_reactions ADD CONSTRAINT reply_reactions_kind_check
    CHECK (kind IN ('like', 'dislike', 'bookmark'));

CREATE UNIQUE INDEX reply_reactions_one_vote_idx
    ON reply_reactions (post_id, user_id) WHERE kind IN ('like', 'dislike');
