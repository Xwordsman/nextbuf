CREATE TABLE post_reports (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    post_id bigint NOT NULL REFERENCES posts (id) ON DELETE CASCADE,
    reporter_id bigint NOT NULL REFERENCES users (id),
    reason text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 500),
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    resolved_by bigint REFERENCES users (id),
    resolution text CHECK (resolution IN ('dismissed', 'hidden')),
    UNIQUE (post_id, reporter_id),
    CHECK ((resolved_at IS NULL) = (resolved_by IS NULL) AND
           (resolved_at IS NULL) = (resolution IS NULL))
);

CREATE INDEX post_reports_queue_idx ON post_reports ((resolved_at IS NOT NULL), id DESC);
