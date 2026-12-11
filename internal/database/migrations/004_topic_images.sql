CREATE TABLE topic_images (
    topic_id bigint NOT NULL REFERENCES topics(id) ON DELETE CASCADE,
    position integer NOT NULL CHECK (position > 0),
    url text NOT NULL,
    caption text NOT NULL,
    PRIMARY KEY (topic_id, position)
);
