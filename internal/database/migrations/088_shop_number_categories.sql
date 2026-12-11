ALTER TABLE shop_products ADD COLUMN number_category text NOT NULL DEFAULT ''
    CHECK (number_category = '' OR (kind = 'number' AND number_category IN
        ('triple', 'quadruple', 'love', 'sequence', 'symmetric', 'brands', 'geek', 'featured')));
