CREATE TABLE community_chat (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision bigint NOT NULL DEFAULT 0
);
INSERT INTO community_chat DEFAULT VALUES;

CREATE TABLE community_chat_messages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sender_id bigint REFERENCES users(id) ON DELETE SET NULL,
    body text NOT NULL CHECK (char_length(body) <= 4000),
    submission_key text NOT NULL,
    quoted_message_id bigint REFERENCES community_chat_messages(id),
    image_data bytea,
    image_type text,
    image_width integer,
    image_height integer,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    deleted_at timestamptz,
    visibility_revision bigint NOT NULL DEFAULT 0,
    UNIQUE (sender_id, submission_key),
    CHECK (body <> '' OR image_data IS NOT NULL),
    CHECK ((image_data IS NULL AND image_type IS NULL AND image_width IS NULL AND image_height IS NULL)
        OR (image_data IS NOT NULL AND octet_length(image_data) BETWEEN 1 AND 5242880
            AND image_type IS NOT NULL AND image_type IN ('image/jpeg', 'image/png', 'image/gif', 'image/webp')
            AND image_width IS NOT NULL AND image_height IS NOT NULL AND image_width > 0 AND image_height > 0
            AND image_width::bigint * image_height <= 8000000))
);
CREATE INDEX community_chat_message_sender_time_idx ON community_chat_messages (sender_id, created_at);
CREATE INDEX community_chat_message_visible_idx ON community_chat_messages (id) WHERE deleted_at IS NULL;

CREATE TABLE community_chat_members (
    user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    last_read_id bigint NOT NULL DEFAULT 0 CHECK (last_read_id >= 0),
    muted boolean NOT NULL DEFAULT false
);

CREATE FUNCTION nextbuf_live_community_chat() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME = 'community_chat_members' THEN
        PERFORM pg_notify('nextbuf_live', 'c:' || NEW.user_id);
    ELSE
        PERFORM pg_notify('nextbuf_live', 'c:');
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER live_community_chat_message AFTER INSERT OR UPDATE OF deleted_at ON community_chat_messages
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_community_chat();
CREATE TRIGGER live_community_chat_member AFTER INSERT OR UPDATE ON community_chat_members
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_community_chat();
