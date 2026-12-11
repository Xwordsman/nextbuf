ALTER TABLE private_conversations ADD COLUMN message_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE private_conversation_members ADD COLUMN muted boolean NOT NULL DEFAULT false;

ALTER TABLE private_messages
    DROP CONSTRAINT private_messages_body_check,
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN visibility_revision bigint NOT NULL DEFAULT 0,
    ADD COLUMN notification_suppressed boolean NOT NULL DEFAULT false,
    ADD COLUMN quoted_message_id bigint,
    ADD COLUMN image_data bytea,
    ADD COLUMN image_type text,
    ADD COLUMN image_width integer,
    ADD COLUMN image_height integer,
    ADD CONSTRAINT private_messages_conversation_message_key UNIQUE (conversation_id, id),
    ADD CONSTRAINT private_messages_quote_fk FOREIGN KEY (conversation_id, quoted_message_id)
        REFERENCES private_messages (conversation_id, id),
    ADD CONSTRAINT private_messages_quote_order CHECK (quoted_message_id < id),
    ADD CONSTRAINT private_messages_body_size CHECK (char_length(body) BETWEEN 0 AND 4000 AND (body <> '' OR image_data IS NOT NULL)),
    ADD CONSTRAINT private_messages_image CHECK (
        (image_data IS NULL AND image_type IS NULL AND image_width IS NULL AND image_height IS NULL) OR
        (image_data IS NOT NULL AND image_type IS NOT NULL AND image_width IS NOT NULL AND image_height IS NOT NULL
         AND image_type IN ('image/jpeg', 'image/png', 'image/gif', 'image/webp')
         AND octet_length(image_data) BETWEEN 1 AND 5242880
         AND image_width > 0 AND image_height > 0 AND image_width::bigint * image_height <= 8000000)
    );

DROP INDEX private_messages_inbox_idx;
CREATE INDEX private_messages_inbox_idx ON private_messages (recipient_id, conversation_id, id DESC)
    WHERE hidden_at IS NULL AND deleted_at IS NULL;
DROP INDEX private_messages_notifications_idx;
CREATE INDEX private_messages_notifications_idx ON private_messages (recipient_id, id DESC)
    WHERE notification_read_at IS NULL AND hidden_at IS NULL AND deleted_at IS NULL AND NOT notification_suppressed;
