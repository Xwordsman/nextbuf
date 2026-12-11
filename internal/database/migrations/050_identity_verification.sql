ALTER TABLE site_settings ADD COLUMN verification_settings jsonb NOT NULL
    DEFAULT '{"enabled":false,"applications_open":true,"min_trust":1,"fee":0}';

CREATE TABLE user_verifications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('personal', 'organization', 'official')),
    title text NOT NULL CHECK (char_length(title) BETWEEN 1 AND 60),
    organization text NOT NULL DEFAULT '' CHECK (char_length(organization) <= 120),
    materials text NOT NULL DEFAULT '' CHECK (char_length(materials) <= 3000),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'withdrawn', 'revoked')),
    fee bigint NOT NULL DEFAULT 0 CHECK (fee >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    reviewed_by bigint REFERENCES users ON DELETE SET NULL,
    reviewed_at timestamptz,
    review_note text NOT NULL DEFAULT '' CHECK (char_length(review_note) <= 500),
    revoked_by bigint REFERENCES users ON DELETE SET NULL,
    revoked_at timestamptz,
    CHECK (kind <> 'organization' OR organization <> '')
);
CREATE UNIQUE INDEX user_verifications_current_idx ON user_verifications (user_id) WHERE status IN ('pending', 'approved');
CREATE INDEX user_verifications_status_idx ON user_verifications (status, id DESC);
CREATE INDEX user_verifications_member_idx ON user_verifications (user_id, id DESC);

CREATE VIEW public_user_verifications AS
    SELECT user_id, kind, title, organization FROM user_verifications WHERE status = 'approved';

ALTER TABLE forum_events ADD COLUMN verification_id bigint;

ALTER TABLE point_entries ADD COLUMN verification_id bigint;
ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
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
);
CREATE UNIQUE INDEX point_entries_verification_idx ON point_entries (verification_id) WHERE verification_id IS NOT NULL;
