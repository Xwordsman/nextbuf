-- Keep imported accounts and their historical personas intact. Only the new
-- profile fields participate in model requests.
ALTER TABLE ai_agent_accounts
    ADD COLUMN specialties text[] NOT NULL DEFAULT '{}',
    ADD COLUMN reply_style text NOT NULL DEFAULT 'concise' CHECK (reply_style IN ('concise','steps','reference')),
    ADD COLUMN reply_limit integer NOT NULL DEFAULT 120 CHECK (reply_limit BETWEEN 30 AND 600);

ALTER TABLE ai_agent_jobs ADD COLUMN generation jsonb NOT NULL DEFAULT '{}';

-- A generated draft keeps its original trigger and snapshot during approval.
CREATE INDEX ai_agent_jobs_suggestions_idx ON ai_agent_jobs (updated_at)
    WHERE kind <> 'manual' AND status = 'draft';
