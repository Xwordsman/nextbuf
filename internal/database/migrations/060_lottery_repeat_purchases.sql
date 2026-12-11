ALTER TABLE point_entries ADD COLUMN lottery_purchase_key text;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_lottery_purchase_key_check CHECK (
    lottery_purchase_key IS NULL OR (kind = 'enhance_lottery_join' AND enhancement_topic_id IS NOT NULL
        AND lottery_purchase_key ~ '^[A-Z2-7]{26,64}$')
);

DROP INDEX point_entries_enhancement_idx;
CREATE UNIQUE INDEX point_entries_enhancement_idx ON point_entries (enhancement_topic_id, user_id, kind)
    WHERE enhancement_topic_id IS NOT NULL AND lottery_purchase_key IS NULL;
CREATE UNIQUE INDEX point_entries_lottery_purchase_idx ON point_entries (enhancement_topic_id, user_id, lottery_purchase_key)
    WHERE lottery_purchase_key IS NOT NULL;
