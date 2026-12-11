ALTER TABLE site_settings ADD COLUMN ai_agents_settings jsonb NOT NULL DEFAULT
    '{"enabled":false,"direct":false,"warm":false,"limit":3,"warm_hours":6,"model":""}'::jsonb;

CREATE TABLE ai_agent_accounts (
    user_id bigint PRIMARY KEY REFERENCES users (id),
    legacy_uid bigint UNIQUE CHECK (legacy_uid > 0),
    persona text NOT NULL DEFAULT '',
    node_ids bigint[] NOT NULL DEFAULT '{}',
    enabled boolean NOT NULL DEFAULT true
);

CREATE TABLE ai_agent_jobs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    agent_id bigint NOT NULL REFERENCES ai_agent_accounts (user_id),
    operator_id bigint REFERENCES users (id),
    kind text NOT NULL CHECK (kind IN ('manual', 'direct', 'warm')),
    status text NOT NULL CHECK (status IN ('draft', 'queued', 'running', 'review', 'published', 'skipped', 'failed', 'cancelled')),
    request_key text NOT NULL UNIQUE,
    topic_id bigint NOT NULL DEFAULT 0,
    target_position integer NOT NULL DEFAULT 0,
    trigger_post_id bigint NOT NULL DEFAULT 0,
    published_post_id bigint NOT NULL DEFAULT 0,
    published_topic_id bigint NOT NULL DEFAULT 0,
    node_id bigint NOT NULL DEFAULT 0,
    title text NOT NULL DEFAULT '',
    body text NOT NULL DEFAULT '',
    brief text NOT NULL DEFAULT '',
    context_hash bytea,
    note text NOT NULL DEFAULT '',
    revision integer NOT NULL DEFAULT 1,
    attempts integer NOT NULL DEFAULT 0,
    run_at timestamptz NOT NULL DEFAULT now(),
    lease_until timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    CHECK ((kind = 'manual') = (operator_id IS NOT NULL)),
    CHECK ((topic_id > 0 AND node_id = 0) OR (topic_id = 0 AND node_id > 0 AND target_position = 0))
);

CREATE INDEX ai_agent_jobs_due_idx ON ai_agent_jobs (run_at, id) WHERE status = 'queued';
CREATE INDEX ai_agent_jobs_lease_idx ON ai_agent_jobs (lease_until) WHERE status = 'running';
CREATE INDEX ai_agent_jobs_pending_topic_idx ON ai_agent_jobs (topic_id) WHERE topic_id > 0 AND status IN ('draft', 'queued', 'running', 'review');
CREATE INDEX ai_agent_jobs_auto_topic_idx ON ai_agent_jobs (topic_id, status) WHERE kind <> 'manual';
CREATE INDEX ai_agent_jobs_auto_published_idx ON ai_agent_jobs (published_at) WHERE kind <> 'manual' AND status = 'published';
