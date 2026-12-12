-- Earlier versions created managed accounts with the level hidden.
UPDATE users u SET show_profile_level = true
FROM ai_agent_accounts a
WHERE a.user_id = u.id AND u.is_bot AND u.account_closed_at IS NULL AND NOT u.show_profile_level;

CREATE INDEX users_agent_trust_review_idx ON users (trust_reviewed_at NULLS FIRST, id)
    WHERE is_bot AND NOT trust_locked AND trust_level < 2 AND account_closed_at IS NULL;
