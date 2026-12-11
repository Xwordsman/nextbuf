ALTER TABLE ad_creatives
    DROP CONSTRAINT ad_creatives_check,
    ADD CONSTRAINT ad_creatives_image_check CHECK (
        (image IS NULL AND image_type = '') OR (image IS NOT NULL AND octet_length(image) <= 2097152
            AND image_type IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp'))
    );

ALTER TABLE ad_creative_images
    DROP CONSTRAINT ad_creative_images_image_type_check,
    ADD CONSTRAINT ad_creative_images_image_type_check CHECK (
        image_type IN ('image/png', 'image/jpeg', 'image/gif', 'image/webp')
    );
