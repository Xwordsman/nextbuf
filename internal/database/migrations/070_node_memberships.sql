CREATE TABLE node_memberships (
    node_id bigint NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    is_owner boolean NOT NULL DEFAULT false,
    joined_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, user_id)
);

CREATE UNIQUE INDEX node_memberships_owner_idx ON node_memberships (node_id) WHERE is_owner;
CREATE INDEX node_memberships_user_idx ON node_memberships (user_id, joined_at DESC, node_id DESC);

CREATE TABLE node_applications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    applicant_id bigint NOT NULL REFERENCES users (id),
    category_id bigint REFERENCES node_categories (id) ON DELETE SET NULL,
    category_name text NOT NULL,
    slug text NOT NULL CHECK (char_length(slug) <= 80 AND slug ~ '^[a-z0-9]+(-[a-z0-9]+)*$'),
    name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    description text NOT NULL CHECK (char_length(description) <= 1000),
    reason text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 1000),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'withdrawn')),
    created_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    reviewer_id bigint REFERENCES users (id),
    review_note text NOT NULL DEFAULT '' CHECK (char_length(review_note) <= 1000),
    node_id bigint REFERENCES nodes (id) ON DELETE SET NULL,
    CHECK ((status = 'pending') = (resolved_at IS NULL)),
    CHECK ((status IN ('approved', 'rejected')) = (reviewer_id IS NOT NULL)),
    CHECK (status <> 'rejected' OR review_note <> '')
);

CREATE UNIQUE INDEX node_applications_pending_slug_idx ON node_applications (slug) WHERE status = 'pending';
CREATE INDEX node_applications_applicant_idx ON node_applications (applicant_id, id DESC);
CREATE INDEX node_applications_status_idx ON node_applications (status, id DESC);
CREATE INDEX node_applications_category_idx ON node_applications (category_id);
CREATE INDEX node_applications_node_idx ON node_applications (node_id) WHERE node_id IS NOT NULL;

ALTER TABLE forum_events
    ADD COLUMN node_application_id bigint,
    ADD COLUMN node_member_id bigint;
