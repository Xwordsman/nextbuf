CREATE TABLE topic_drafts (
    author_id bigint PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    submission text NOT NULL UNIQUE,
    revision integer NOT NULL DEFAULT 1,
    payload jsonb NOT NULL,
    scheduled_at timestamptz,
    retry_at timestamptz,
    failure text NOT NULL DEFAULT ''
);

CREATE INDEX topic_drafts_due_idx ON topic_drafts (scheduled_at) WHERE scheduled_at IS NOT NULL;

ALTER TABLE uploads ADD COLUMN topic_draft text REFERENCES topic_drafts (submission) ON DELETE SET NULL;
CREATE INDEX uploads_topic_draft_idx ON uploads (topic_draft) WHERE topic_draft IS NOT NULL;
