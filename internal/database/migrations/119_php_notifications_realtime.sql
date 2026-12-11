CREATE TRIGGER live_legacy_notice_read AFTER UPDATE OF read_at ON legacy_member_notifications
    FOR EACH ROW WHEN (OLD.read_at IS DISTINCT FROM NEW.read_at) EXECUTE FUNCTION nextbuf_live_member('recipient_id');
