ALTER TABLE daily_checkins ADD COLUMN notification_at timestamptz;
ALTER TABLE daily_checkins ADD COLUMN notification_read_at timestamptz;
CREATE INDEX daily_checkins_notifications_idx ON daily_checkins (user_id, notification_at DESC) WHERE notification_at IS NOT NULL;

ALTER TABLE site_settings ADD COLUMN oauth_application_settings jsonb NOT NULL DEFAULT '{}';
ALTER TABLE user_invites ADD COLUMN registration_reward_override bigint CHECK (registration_reward_override >= 0);
CREATE TABLE invite_batches (
    request_key text PRIMARY KEY,
    issued_by bigint REFERENCES users (id) ON DELETE SET NULL,
    code_count integer NOT NULL CHECK (code_count BETWEEN 1 AND 100),
    valid_days integer NOT NULL CHECK (valid_days BETWEEN 0 AND 3650),
    registration_reward bigint NOT NULL CHECK (registration_reward >= 0)
);
ALTER TABLE user_invites ADD COLUMN batch_key text REFERENCES invite_batches (request_key);
ALTER TABLE site_settings ADD COLUMN user_card_settings jsonb NOT NULL DEFAULT '{}';

ALTER TABLE member_penalties DROP CONSTRAINT member_penalties_kind_check;
ALTER TABLE member_penalties ADD CONSTRAINT member_penalties_kind_check CHECK (kind IN ('silence', 'suspend', 'login'));
ALTER TABLE member_penalties ADD COLUMN revoked_note text NOT NULL DEFAULT '' CHECK (char_length(revoked_note) <= 200);
ALTER TABLE member_penalties ADD COLUMN request_key text UNIQUE;

ALTER TABLE epay_orders ADD COLUMN fee_recipient_id bigint REFERENCES users ON DELETE SET NULL;
ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
    CASE
        WHEN gift_id IS NOT NULL THEN epay_order_id IS NULL AND shop_operation_id IS NULL
            AND enhancement_topic_id IS NULL AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
            AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
            AND ((kind = 'gift_sent' AND amount < 0) OR (kind = 'gift_received' AND amount > 0))
        WHEN epay_order_id IS NOT NULL THEN shop_operation_id IS NULL AND enhancement_topic_id IS NULL
            AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL AND checkin_day IS NULL
            AND topic_id IS NULL AND post_id IS NULL AND revoked_at IS NULL AND counterparty_id IS NOT NULL
            AND ((kind = 'epay_payment' AND amount < 0) OR (kind IN ('epay_income', 'epay_fee') AND amount > 0))
        WHEN shop_operation_id IS NOT NULL THEN amount < 0 AND kind = 'shop_purchase'
            AND enhancement_topic_id IS NULL AND tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
            AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
        WHEN enhancement_topic_id IS NOT NULL THEN tip_id IS NULL AND verification_id IS NULL AND invite_id IS NULL
            AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
            AND ((kind IN ('enhance_bounty_fund','enhance_lottery_create','enhance_lottery_join','enhance_packet_fund') AND amount < 0)
                OR (kind IN ('enhance_bounty_award','enhance_packet_claim','enhance_refund','enhance_lottery_refund','enhance_lottery_payout') AND amount > 0))
        WHEN tip_id IS NOT NULL THEN verification_id IS NULL AND invite_id IS NULL AND checkin_day IS NULL
            AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
            AND ((kind = 'tip_sent' AND amount < 0) OR (kind = 'tip_received' AND amount > 0))
        WHEN verification_id IS NOT NULL THEN invite_id IS NULL AND checkin_day IS NULL
            AND topic_id IS NULL AND post_id IS NULL AND counterparty_id IS NULL AND revoked_at IS NULL
            AND kind = 'verification_fee' AND amount < 0
        WHEN invite_id IS NOT NULL THEN checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL
            AND counterparty_id IS NULL AND revoked_at IS NULL
            AND ((kind = 'invite_purchase' AND amount < 0) OR (kind IN ('invite_reward', 'invite_registration') AND amount > 0))
        ELSE (kind IN ('topic', 'reply', 'topic_author', 'like') AND checkin_day IS NULL)
            OR (kind IN ('checkin', 'registration', 'admin_adjustment') AND topic_id IS NULL AND post_id IS NULL
                AND counterparty_id IS NULL AND revoked_at IS NULL AND (checkin_day IS NOT NULL) = (kind = 'checkin')
                AND (kind = 'admin_adjustment' OR amount > 0))
    END
);
