ALTER TABLE site_settings ADD COLUMN tip_settings jsonb NOT NULL
    DEFAULT '{"enabled":false,"minimum":1,"maximum":500,"presets":[2,5,10,20,50,100],"fee_percent":0}';

CREATE TABLE post_tips (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sender_id bigint REFERENCES users ON DELETE SET NULL,
    recipient_id bigint REFERENCES users ON DELETE SET NULL,
    topic_id bigint NOT NULL,
    post_id bigint NOT NULL,
    position integer NOT NULL CHECK (position >= 1),
    request_key text NOT NULL CHECK (char_length(request_key) BETWEEN 1 AND 64),
    gross bigint NOT NULL CHECK (gross > 0),
    fee bigint NOT NULL CHECK (fee >= 0 AND fee < gross),
    anonymous boolean NOT NULL DEFAULT false,
    note text NOT NULL DEFAULT '' CHECK (char_length(note) <= 300),
    created_at timestamptz NOT NULL DEFAULT now(),
    read_at timestamptz,
    UNIQUE (sender_id, request_key)
);
CREATE INDEX post_tips_recipient_idx ON post_tips (recipient_id, created_at DESC, id DESC);
CREATE INDEX post_tips_unread_idx ON post_tips (recipient_id) WHERE read_at IS NULL;

ALTER TABLE forum_events ADD COLUMN tip_id bigint;
ALTER TABLE point_entries ADD COLUMN tip_id bigint REFERENCES post_tips;
ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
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
);
CREATE UNIQUE INDEX point_entries_tip_idx ON point_entries (tip_id, kind) WHERE tip_id IS NOT NULL;
