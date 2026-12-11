CREATE TABLE point_gifts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sender_id bigint REFERENCES users ON DELETE SET NULL,
    recipient_id bigint REFERENCES users ON DELETE SET NULL,
    amount bigint NOT NULL CHECK (amount BETWEEN 1 AND 1000000),
    request_key text NOT NULL CHECK (request_key ~ '^[A-Z2-7]{26}$'),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (sender_id <> recipient_id),
    UNIQUE (sender_id, request_key)
);
CREATE INDEX point_gifts_recipient_idx ON point_gifts (recipient_id);

ALTER TABLE point_entries ADD COLUMN gift_id bigint REFERENCES point_gifts;
ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
    (gift_id IS NULL AND (
        (epay_order_id IS NULL AND (
            (shop_operation_id IS NULL AND (
            (enhancement_topic_id IS NULL AND (
                (tip_id IS NULL AND (
                    (verification_id IS NULL AND (
                        (invite_id IS NULL AND (
                            (kind IN ('topic', 'reply', 'topic_author', 'like') AND checkin_day IS NULL)
                            OR (kind IN ('checkin', 'registration', 'admin_adjustment') AND topic_id IS NULL AND post_id IS NULL
                                AND counterparty_id IS NULL AND revoked_at IS NULL AND (checkin_day IS NOT NULL) = (kind = 'checkin')
                                AND (kind = 'admin_adjustment' OR amount > 0))
                        )) OR (invite_id IS NOT NULL AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL
                            AND counterparty_id IS NULL AND revoked_at IS NULL
                            AND ((kind = 'invite_purchase' AND amount < 0)
                                OR (kind IN ('invite_reward', 'invite_registration') AND amount > 0)))
                    )) OR (verification_id IS NOT NULL AND invite_id IS NULL AND checkin_day IS NULL
                        AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
                        AND kind = 'verification_fee' AND amount < 0)
                )) OR (tip_id IS NOT NULL AND verification_id IS NULL AND invite_id IS NULL AND checkin_day IS NULL
                    AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
                    AND ((kind = 'tip_sent' AND amount < 0) OR (kind = 'tip_received' AND amount > 0)))
            )) OR (enhancement_topic_id IS NOT NULL AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
                AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
                AND ((kind IN ('enhance_bounty_fund','enhance_lottery_create','enhance_lottery_join','enhance_packet_fund') AND amount < 0)
                    OR (kind IN ('enhance_bounty_award','enhance_packet_claim','enhance_refund','enhance_lottery_refund','enhance_lottery_payout') AND amount > 0)))
            )
            ) OR (shop_operation_id IS NOT NULL AND amount < 0 AND kind = 'shop_purchase'
                AND enhancement_topic_id IS NULL AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
                AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL)    )) OR (epay_order_id IS NOT NULL AND shop_operation_id IS NULL AND enhancement_topic_id IS NULL
                AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL AND checkin_day IS NULL
                AND topic_id IS NULL AND post_id IS NULL AND revoked_at IS NULL AND counterparty_id IS NOT NULL
                AND ((kind = 'epay_payment' AND amount < 0) OR (kind = 'epay_income' AND amount > 0)))
    )) OR (gift_id IS NOT NULL AND epay_order_id IS NULL AND shop_operation_id IS NULL
        AND enhancement_topic_id IS NULL AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
        AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
        AND ((kind = 'gift_sent' AND amount < 0) OR (kind = 'gift_received' AND amount > 0)))
);
CREATE UNIQUE INDEX point_entries_gift_idx ON point_entries (gift_id, kind) WHERE gift_id IS NOT NULL;
