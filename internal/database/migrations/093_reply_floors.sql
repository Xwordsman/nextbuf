ALTER TABLE posts ADD COLUMN floor_number integer, ADD COLUMN floor_root_position integer;

WITH RECURSIVE floors AS (
    SELECT topic_id, position, row_number() OVER (PARTITION BY topic_id ORDER BY position)::integer AS number
    FROM posts WHERE position > 1 AND COALESCE(reply_to_position, 1) = 1
), branch AS (
    SELECT topic_id, position, position AS root_position, number FROM floors
    UNION ALL
    SELECT child.topic_id, child.position, parent.root_position, NULL::integer
    FROM branch parent JOIN posts child
        ON child.topic_id = parent.topic_id AND child.reply_to_position = parent.position
)
UPDATE posts p SET floor_number = branch.number,
    floor_root_position = NULLIF(branch.root_position, p.position)
FROM branch WHERE (p.topic_id, p.position) = (branch.topic_id, branch.position);

ALTER TABLE posts ADD CONSTRAINT posts_floor_shape CHECK (
    (position = 1 AND floor_number IS NULL AND floor_root_position IS NULL)
    OR (position > 1 AND CASE WHEN floor_root_position IS NULL
        THEN floor_number IS NOT NULL AND floor_number > 0 AND COALESCE(reply_to_position, 1) = 1
        ELSE floor_number IS NULL AND floor_root_position > 1 AND floor_root_position < position
            AND (destroyed_at IS NOT NULL OR (reply_to_position IS NOT NULL AND reply_to_position >= floor_root_position))
    END)
);
CREATE UNIQUE INDEX posts_floor_number_idx ON posts (topic_id, floor_number) WHERE floor_number IS NOT NULL;
CREATE INDEX posts_floor_branch_idx ON posts (topic_id, floor_root_position, position) WHERE floor_root_position IS NOT NULL;

-- The topic row is also locked by the reply service before assigning a post position.
-- Set floor metadata here so imports and other SQL writers get the same numbering.
CREATE FUNCTION assign_post_floor() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.position = 1 THEN
        RETURN NEW;
    END IF;
    PERFORM 1 FROM topics WHERE id = NEW.topic_id FOR UPDATE;
    IF COALESCE(NEW.reply_to_position, 1) = 1 THEN
        SELECT COALESCE(max(floor_number), 0) + 1 INTO NEW.floor_number
        FROM posts WHERE topic_id = NEW.topic_id AND floor_number IS NOT NULL;
    ELSE
        SELECT COALESCE(floor_root_position, position) INTO NEW.floor_root_position
        FROM posts WHERE topic_id = NEW.topic_id AND position = NEW.reply_to_position;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER posts_assign_floor BEFORE INSERT ON posts FOR EACH ROW EXECUTE FUNCTION assign_post_floor();
