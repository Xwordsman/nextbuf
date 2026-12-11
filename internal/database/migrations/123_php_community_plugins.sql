ALTER TABLE shop_products DROP CONSTRAINT shop_products_check2;
ALTER TABLE shop_products ADD CONSTRAINT shop_products_number_category_check
    CHECK (number_category = '' OR (kind = 'number' AND number_category IN
        ('triple', 'quadruple', 'love', 'sequence', 'symmetric', 'brands', 'geek', 'featured',
         'prestige', 'year', 'fortune')));

ALTER TABLE post_enhancement_members ADD COLUMN legacy_packet_best boolean;
