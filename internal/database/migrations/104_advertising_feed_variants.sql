ALTER TABLE ad_creatives ADD COLUMN feed_titles text[] NOT NULL DEFAULT '{}'
    CHECK (cardinality(feed_titles) <= 10 AND array_position(feed_titles, NULL) IS NULL);

CREATE TABLE ad_creative_images (
    creative_id bigint NOT NULL REFERENCES ad_creatives ON DELETE CASCADE,
    slot integer NOT NULL CHECK (slot BETWEEN 1 AND 10),
    image bytea NOT NULL CHECK (octet_length(image) BETWEEN 1 AND 2097152),
    image_type text NOT NULL CHECK (image_type IN ('image/png', 'image/jpeg', 'image/webp')),
    PRIMARY KEY (creative_id, slot)
);
