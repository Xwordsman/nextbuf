CREATE TABLE legacy_point_entries (
    id bigint PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    kind text NOT NULL,
    amount bigint NOT NULL,
    balance_after bigint NOT NULL,
    note text NOT NULL,
    created_at timestamptz NOT NULL
);
CREATE INDEX legacy_point_entries_history_idx ON legacy_point_entries (user_id, created_at DESC, id DESC);
