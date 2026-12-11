CREATE TABLE public_page_revision (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    revision uuid NOT NULL DEFAULT gen_random_uuid()
);
INSERT INTO public_page_revision DEFAULT VALUES;

-- Queue one revision change per transaction. The revision row is locked at
-- commit, after the transaction has acquired all of its ordinary write locks.
CREATE TABLE public_page_changes (transaction_id xid8 PRIMARY KEY);

CREATE FUNCTION queue_public_page_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO public_page_changes VALUES (pg_current_xact_id()) ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;

CREATE FUNCTION apply_public_page_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE public_page_revision SET revision = gen_random_uuid() WHERE singleton;
    DELETE FROM public_page_changes WHERE transaction_id = NEW.transaction_id;
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER public_page_change AFTER INSERT ON public_page_changes
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION apply_public_page_change();

CREATE TRIGGER public_page_site AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON site_settings
    FOR EACH STATEMENT EXECUTE FUNCTION queue_public_page_change();
CREATE TRIGGER public_page_node AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON nodes
    FOR EACH STATEMENT EXECUTE FUNCTION queue_public_page_change();
CREATE TRIGGER public_page_node_alias AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON node_slugs
    FOR EACH STATEMENT EXECUTE FUNCTION queue_public_page_change();
CREATE TRIGGER public_page_topic AFTER INSERT OR DELETE OR TRUNCATE OR UPDATE OF
    node_id, author_id, title, is_hidden, deleted_at, is_locked, is_pinned, is_node_pinned,
    is_featured, is_highlighted, highlight_color, highlight_bold, home_announced_at, feed_rank_at, tags
    ON topics FOR EACH STATEMENT EXECUTE FUNCTION queue_public_page_change();
CREATE TRIGGER public_page_post AFTER INSERT OR DELETE OR TRUNCATE OR UPDATE OF
    author_id, body, body_markdown, public_body, is_hidden, deleted_at, destroyed_at
    ON posts FOR EACH STATEMENT EXECUTE FUNCTION queue_public_page_change();
CREATE TRIGGER public_page_author AFTER INSERT OR DELETE OR TRUNCATE OR UPDATE OF
    username, display_name, avatar_key, silenced_until, suspended_until, account_closed_at
    ON users FOR EACH STATEMENT EXECUTE FUNCTION queue_public_page_change();
