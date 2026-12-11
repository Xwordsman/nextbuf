ALTER TABLE site_settings ADD COLUMN invite_settings jsonb NOT NULL
    DEFAULT '{"mode":"off","min_trust":1,"days":30,"active_limit":10,"cost":10,"inviter_reward":20,"new_member_reward":10}';

CREATE TABLE user_invites (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code text NOT NULL UNIQUE CHECK (char_length(code) BETWEEN 1 AND 64),
    inviter_id bigint REFERENCES users ON DELETE SET NULL,
    issued_by bigint REFERENCES users ON DELETE SET NULL,
    source text NOT NULL CHECK (source IN ('member', 'system', 'import')),
    request_key text UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    revoked_at timestamptz,
    used_at timestamptz,
    used_by bigint UNIQUE REFERENCES users ON DELETE SET NULL,
    cost bigint NOT NULL DEFAULT 0 CHECK (cost >= 0),
    inviter_reward bigint NOT NULL DEFAULT 0 CHECK (inviter_reward >= 0),
    new_member_reward bigint NOT NULL DEFAULT 0 CHECK (new_member_reward >= 0),
    CHECK (revoked_at IS NULL OR used_at IS NULL),
    CHECK (used_by IS NULL OR used_at IS NOT NULL)
);
CREATE INDEX user_invites_inviter_history_idx ON user_invites (inviter_id, id DESC);

ALTER TABLE pending_registrations ADD COLUMN invite_id bigint REFERENCES user_invites;

ALTER TABLE point_entries ADD COLUMN invite_id bigint REFERENCES user_invites;
ALTER TABLE point_entries DROP CONSTRAINT point_entries_source_check;
ALTER TABLE point_entries ADD CONSTRAINT point_entries_source_check CHECK (
    (invite_id IS NULL AND (
        (kind IN ('topic', 'reply', 'topic_author', 'like') AND checkin_day IS NULL)
        OR (kind IN ('checkin', 'registration', 'admin_adjustment') AND topic_id IS NULL AND post_id IS NULL
            AND counterparty_id IS NULL AND revoked_at IS NULL AND (checkin_day IS NOT NULL) = (kind = 'checkin')
            AND (kind = 'admin_adjustment' OR amount > 0))
    )) OR (invite_id IS NOT NULL AND checkin_day IS NULL AND topic_id IS NULL AND post_id IS NULL
        AND counterparty_id IS NULL AND revoked_at IS NULL
        AND ((kind = 'invite_purchase' AND amount < 0)
            OR (kind IN ('invite_reward', 'invite_registration') AND amount > 0)))
);
CREATE UNIQUE INDEX point_entries_invite_idx ON point_entries (invite_id, kind) WHERE invite_id IS NOT NULL;
