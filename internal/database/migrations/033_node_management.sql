ALTER TABLE nodes
    ADD COLUMN sort_order integer NOT NULL DEFAULT 10 CHECK (sort_order >= 0),
    ADD COLUMN show_on_home boolean NOT NULL DEFAULT true;

CREATE TABLE node_slugs (
    slug text PRIMARY KEY,
    node_id bigint NOT NULL REFERENCES nodes (id) ON DELETE CASCADE
);

CREATE INDEX node_slugs_node_idx ON node_slugs (node_id);
INSERT INTO node_slugs (slug, node_id) SELECT slug, id FROM nodes;

CREATE FUNCTION remember_node_slug() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO node_slugs (slug, node_id) VALUES (NEW.slug, NEW.id)
    ON CONFLICT (slug) DO UPDATE SET node_id = EXCLUDED.node_id
    WHERE node_slugs.node_id = EXCLUDED.node_id;

    IF NOT FOUND THEN
        RAISE unique_violation USING CONSTRAINT = 'node_slugs_pkey', MESSAGE = 'node slug already in use';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER node_slug_history AFTER INSERT OR UPDATE OF slug ON nodes
    FOR EACH ROW EXECUTE FUNCTION remember_node_slug();
