ALTER TABLE site_settings ADD COLUMN post_enhance_settings jsonb NOT NULL DEFAULT
    '{"poll":false,"max_options":15,"bounty":false,"bounty_min":5,"bounty_max":500,"lottery":false,"lottery_cost":10,"lottery_join_max":20,"redpacket":false,"packet_min":5,"packet_max":5000,"packet_count_max":100}';

-- Keep financial records and prize assignments after a topic is destroyed.
CREATE TABLE post_enhancements (
    topic_id bigint PRIMARY KEY,
    owner_id bigint REFERENCES users ON DELETE SET NULL,
    kind text NOT NULL CHECK (kind IN ('poll','bounty','lottery','redpacket')),
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','settled','cancelled')),
    config jsonb NOT NULL,
    deadline timestamptz,
    remaining bigint NOT NULL DEFAULT 0 CHECK (remaining >= 0),
    remaining_count integer NOT NULL DEFAULT 0 CHECK (remaining_count >= 0),
    accepted_position integer CHECK (accepted_position > 1),
    refund bigint NOT NULL DEFAULT 0 CHECK (refund >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    closed_at timestamptz,
    CHECK ((status = 'open') = (closed_at IS NULL))
);
CREATE INDEX post_enhancements_draw_idx ON post_enhancements (deadline, topic_id)
    WHERE kind = 'lottery' AND status = 'open';

CREATE TABLE post_enhancement_members (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    topic_id bigint NOT NULL REFERENCES post_enhancements,
    user_id bigint REFERENCES users ON DELETE SET NULL,
    choices integer[],
    post_id bigint,
    amount bigint NOT NULL DEFAULT 0 CHECK (amount >= 0),
    prize integer CHECK (prize >= 1),
    prize_slot integer CHECK (prize_slot >= 1),
    read_at timestamptz,
    refunded_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (topic_id, user_id),
    UNIQUE (topic_id, prize, prize_slot),
    CHECK ((prize IS NULL) = (prize_slot IS NULL))
);
CREATE INDEX post_enhancement_members_winners_idx ON post_enhancement_members (user_id, topic_id DESC) WHERE prize IS NOT NULL;
CREATE INDEX post_enhancement_members_unread_idx ON post_enhancement_members (user_id) WHERE prize IS NOT NULL AND read_at IS NULL;

ALTER TABLE point_entries ADD COLUMN enhancement_topic_id bigint REFERENCES post_enhancements;
ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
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
            OR (kind IN ('enhance_bounty_award','enhance_packet_claim','enhance_refund','enhance_lottery_refund') AND amount > 0)))
);
CREATE UNIQUE INDEX point_entries_enhancement_idx ON point_entries (enhancement_topic_id, user_id, kind)
    WHERE enhancement_topic_id IS NOT NULL;
