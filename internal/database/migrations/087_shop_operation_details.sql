ALTER TABLE shop_operations ADD COLUMN quantity integer NOT NULL DEFAULT 1 CHECK (quantity BETWEEN 1 AND 100);
ALTER TABLE shop_operations ADD COLUMN requested_color text NOT NULL DEFAULT ''
    CHECK (requested_color = '' OR (action = 'use' AND requested_color ~ '^#[0-9a-f]{6}$'));
