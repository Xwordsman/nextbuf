ALTER TABLE post_enhancement_members ADD COLUMN tickets integer NOT NULL DEFAULT 1 CHECK (tickets BETWEEN 1 AND 100);

ALTER TABLE post_enhancements DROP CONSTRAINT post_enhancements_status_check;
ALTER TABLE post_enhancements ADD CONSTRAINT post_enhancements_status_check
    CHECK (status IN ('open','settled','cancelled','failed'));

ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK ((epay_order_id IS NULL AND (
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
);
