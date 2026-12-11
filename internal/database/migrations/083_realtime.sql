-- Keep existing topics outside future creation snapshots without rewriting the table.
ALTER TABLE topics ADD COLUMN creation_xid xid8;
ALTER TABLE topics ALTER COLUMN creation_xid SET DEFAULT pg_current_xact_id();
CREATE INDEX topics_creation_xid_idx ON topics (creation_xid) WHERE creation_xid IS NOT NULL;

CREATE OR REPLACE FUNCTION nextbuf_live_content() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    node_slug text;
    on_home boolean;
BEGIN
    IF TG_TABLE_NAME = 'topics' THEN
        IF NOT NEW.is_hidden AND NEW.deleted_at IS NULL THEN
            SELECT slug, show_on_home INTO node_slug, on_home FROM nodes WHERE id = NEW.node_id AND is_public;
            IF FOUND THEN
                PERFORM pg_notify('nextbuf_live', 'f:' || node_slug);
                IF on_home THEN PERFORM pg_notify('nextbuf_live', 'h:'); END IF;
                PERFORM pg_notify('nextbuf_live', 'g:' || tag)
                FROM unnest(NEW.tags) AS labels(tag) WHERE octet_length(tag) BETWEEN 1 AND 1024;
            END IF;
        END IF;
    ELSIF NEW.position > 1 AND EXISTS (
        SELECT 1 FROM topics t JOIN nodes n ON n.id = t.node_id
        WHERE t.id = NEW.topic_id AND n.is_public AND NOT t.is_hidden AND t.deleted_at IS NULL
    ) THEN
        PERFORM pg_notify('nextbuf_live', 't:' || NEW.topic_id);
        IF TG_OP = 'UPDATE' THEN
            PERFORM pg_notify('nextbuf_live', 'u:' || recipient_id)
            FROM reply_notifications WHERE post_id = NEW.id;
            PERFORM pg_notify('nextbuf_live', 'u:' || recipient_id)
            FROM member_like_notifications WHERE post_id = NEW.id;
        END IF;
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER live_topics AFTER INSERT ON topics FOR EACH ROW EXECUTE FUNCTION nextbuf_live_content();
CREATE TRIGGER live_replies AFTER INSERT ON posts FOR EACH ROW
    WHEN (NEW.position > 1 AND NOT NEW.is_hidden AND NEW.deleted_at IS NULL) EXECUTE FUNCTION nextbuf_live_content();
CREATE TRIGGER live_reply_visibility AFTER UPDATE OF is_hidden, deleted_at ON posts FOR EACH ROW
    WHEN (OLD.is_hidden IS DISTINCT FROM NEW.is_hidden OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at)
    EXECUTE FUNCTION nextbuf_live_content();

CREATE OR REPLACE FUNCTION nextbuf_live_member() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    member text;
BEGIN
    member := to_jsonb(CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END)->>TG_ARGV[0];
    PERFORM pg_notify('nextbuf_live', 'u:' || member);
    IF TG_TABLE_NAME IN ('topic_notification_preferences', 'user_node_blocks') THEN
        PERFORM pg_notify('nextbuf_live', 'p:' || member);
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER live_reply_notice AFTER INSERT OR UPDATE OF read_at, mentioned_at OR DELETE ON reply_notifications
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('recipient_id');
CREATE TRIGGER live_like_notice AFTER INSERT OR UPDATE OF read_at OR DELETE ON member_like_notifications
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('recipient_id');
CREATE TRIGGER live_follow_notice AFTER INSERT OR UPDATE OF read_at OR DELETE ON user_follow_notifications
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('followed_id');
CREATE TRIGGER live_security_notice AFTER INSERT OR UPDATE OF read_at OR DELETE ON member_security_notifications
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_badge_notice AFTER INSERT OR UPDATE OF read_at, revoked_at OR DELETE ON badge_grants
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_tip_notice AFTER INSERT OR UPDATE OF read_at OR DELETE ON post_tips
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('recipient_id');
CREATE TRIGGER live_trust_notice AFTER INSERT OR UPDATE OF read_at OR DELETE ON trust_level_changes
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_activity_notice AFTER UPDATE OF prize, packet_notification_at, read_at ON post_enhancement_members FOR EACH ROW
    WHEN (OLD.prize IS DISTINCT FROM NEW.prize OR OLD.packet_notification_at IS DISTINCT FROM NEW.packet_notification_at
          OR OLD.read_at IS DISTINCT FROM NEW.read_at) EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_activity_notice_insert AFTER INSERT ON post_enhancement_members FOR EACH ROW
    WHEN (NEW.prize IS NOT NULL OR NEW.packet_notification_at IS NOT NULL) EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_node_notice_read AFTER INSERT ON node_notice_reads FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_topic_preferences AFTER INSERT OR UPDATE OF level OR DELETE ON topic_notification_preferences
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_node_preferences AFTER INSERT OR UPDATE OF level OR DELETE ON node_notification_preferences
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_node_blocks AFTER INSERT OR DELETE ON user_node_blocks
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_blocks AFTER INSERT OR DELETE ON user_blocks
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
CREATE TRIGGER live_member_preferences AFTER UPDATE OF member_preferences ON users FOR EACH ROW
    WHEN (OLD.member_preferences IS DISTINCT FROM NEW.member_preferences) EXECUTE FUNCTION nextbuf_live_member('id');

CREATE FUNCTION nextbuf_live_messages() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.hidden_at IS NOT DISTINCT FROM OLD.hidden_at AND NEW.deleted_at IS NOT DISTINCT FROM OLD.deleted_at THEN
        IF NEW.notification_read_at IS DISTINCT FROM OLD.notification_read_at THEN
            PERFORM pg_notify('nextbuf_live', 'u:' || NEW.recipient_id);
        END IF;
    ELSIF TG_OP = 'DELETE' THEN
        PERFORM pg_notify('nextbuf_live', 'm:' || OLD.recipient_id);
        PERFORM pg_notify('nextbuf_live', 'm:' || OLD.sender_id);
    ELSE
        PERFORM pg_notify('nextbuf_live', 'm:' || NEW.recipient_id);
        PERFORM pg_notify('nextbuf_live', 'm:' || NEW.sender_id);
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER live_messages AFTER INSERT OR UPDATE OF hidden_at, deleted_at, notification_read_at OR DELETE ON private_messages
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_messages();
CREATE TRIGGER live_conversation_member AFTER UPDATE OF last_read_id, archived, muted ON private_conversation_members FOR EACH ROW
    WHEN (OLD.last_read_id IS DISTINCT FROM NEW.last_read_id OR OLD.archived IS DISTINCT FROM NEW.archived OR OLD.muted IS DISTINCT FROM NEW.muted)
    EXECUTE FUNCTION nextbuf_live_member('user_id');

CREATE OR REPLACE FUNCTION nextbuf_live_node_notice() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind = 'node_application' THEN
        PERFORM pg_notify('nextbuf_live', 'u:' || applicant_id) FROM node_applications WHERE id = NEW.application_id;
    ELSIF NEW.kind = 'node_moderation' THEN
        PERFORM pg_notify('nextbuf_live', 'u:' || id) FROM users WHERE is_admin;
    ELSIF NEW.kind IN ('node_new_topic', 'node_hot_topic') THEN
        PERFORM pg_notify('nextbuf_live', 'n:' || NEW.id);
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER live_node_notice AFTER INSERT ON node_notices FOR EACH ROW EXECUTE FUNCTION nextbuf_live_node_notice();
