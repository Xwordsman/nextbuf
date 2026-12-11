ALTER TABLE site_settings ADD COLUMN blackhouse_settings jsonb NOT NULL DEFAULT
    '{"enabled":false,"public":false}';
ALTER TABLE site_settings ADD COLUMN online_users_settings jsonb NOT NULL DEFAULT
    '{"enabled":false,"minutes":15,"limit":16}';

ALTER TABLE member_penalties ADD COLUMN public_note text NOT NULL DEFAULT ''
    CHECK (char_length(public_note) <= 200);
CREATE INDEX member_penalties_public_idx ON member_penalties (ends_at) WHERE revoked_at IS NULL;

CREATE TABLE online_members (
    user_id bigint PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    seen_at timestamptz NOT NULL
);
CREATE INDEX online_members_seen_idx ON online_members (seen_at DESC, user_id);
