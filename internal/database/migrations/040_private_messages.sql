ALTER TABLE users ADD COLUMN accept_new_private_conversations boolean NOT NULL DEFAULT true;

CREATE TABLE private_conversations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    member_low bigint NOT NULL REFERENCES users,
    member_high bigint NOT NULL REFERENCES users,
    last_message_id bigint,
    UNIQUE (member_low, member_high),
    UNIQUE (id, member_low, member_high),
    CHECK (member_low < member_high)
);

CREATE TABLE private_conversation_members (
    user_id bigint NOT NULL REFERENCES users,
    conversation_id bigint NOT NULL REFERENCES private_conversations ON DELETE CASCADE,
    last_read_id bigint NOT NULL DEFAULT 0,
    archived boolean NOT NULL DEFAULT false,
    PRIMARY KEY (user_id, conversation_id)
);

CREATE TABLE private_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    conversation_id bigint NOT NULL,
    sender_id bigint NOT NULL REFERENCES users,
    recipient_id bigint NOT NULL REFERENCES users,
    member_low bigint GENERATED ALWAYS AS (least(sender_id, recipient_id)) STORED,
    member_high bigint GENERATED ALWAYS AS (greatest(sender_id, recipient_id)) STORED,
    body text NOT NULL CHECK (char_length(body) BETWEEN 1 AND 4000),
    submission_key text NOT NULL CHECK (submission_key ~ '^[A-Z2-7]{26,64}$'),
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    notification_read_at timestamptz,
    hidden_at timestamptz,
    UNIQUE (sender_id, submission_key),
    UNIQUE (id, recipient_id),
    FOREIGN KEY (conversation_id, member_low, member_high)
        REFERENCES private_conversations (id, member_low, member_high) ON DELETE CASCADE
);

CREATE INDEX private_messages_conversation_idx ON private_messages (conversation_id, id DESC);
CREATE INDEX private_messages_inbox_idx ON private_messages (recipient_id, conversation_id, id DESC) WHERE hidden_at IS NULL;
CREATE INDEX private_messages_notifications_idx ON private_messages (recipient_id, id DESC) WHERE notification_read_at IS NULL AND hidden_at IS NULL;
CREATE INDEX private_messages_send_limit_idx ON private_messages (sender_id, created_at DESC);

CREATE TABLE private_message_reports (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id bigint NOT NULL UNIQUE,
    reporter_id bigint NOT NULL,
    reason text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 500),
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    resolution text CHECK (resolution IN ('dismissed', 'confirmed', 'hidden')),
    FOREIGN KEY (message_id, reporter_id) REFERENCES private_messages (id, recipient_id)
);

CREATE INDEX private_message_reports_pending_idx ON private_message_reports (id DESC) WHERE resolution IS NULL;

CREATE TABLE private_message_report_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    report_id bigint NOT NULL REFERENCES private_message_reports,
    actor_id bigint NOT NULL REFERENCES users,
    action text NOT NULL CHECK (action IN ('opened', 'context', 'dismissed', 'confirmed', 'hidden', 'restored')),
    reason text NOT NULL DEFAULT '',
    context_message_ids bigint[] NOT NULL DEFAULT '{}',
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    CHECK (CASE WHEN action IN ('opened', 'context') THEN reason = '' ELSE char_length(reason) BETWEEN 1 AND 500 END)
);

CREATE INDEX private_message_report_audit_idx ON private_message_report_audit (report_id, id DESC);
