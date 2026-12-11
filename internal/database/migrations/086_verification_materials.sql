CREATE TABLE verification_evidence (
    verification_id bigint PRIMARY KEY REFERENCES user_verifications ON DELETE CASCADE,
    legal_name text NOT NULL CHECK (char_length(legal_name) BETWEEN 1 AND 120),
    document_number text NOT NULL CHECK (char_length(document_number) BETWEEN 1 AND 64),
    contact text NOT NULL CHECK (char_length(contact) <= 120)
);

CREATE TABLE verification_documents (
    verification_id bigint NOT NULL REFERENCES verification_evidence ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('identity-front', 'identity-back', 'license', 'authorization')),
    media_type text NOT NULL CHECK (media_type IN ('image/jpeg', 'image/png', 'image/webp')),
    content bytea NOT NULL CHECK (octet_length(content) BETWEEN 1 AND 5242880),
    PRIMARY KEY (verification_id, kind)
);

CREATE TABLE verification_notifications (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    verification_id bigint NOT NULL REFERENCES user_verifications ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    status text NOT NULL CHECK (status IN ('granted', 'approved', 'rejected', 'revoked')),
    created_at timestamptz NOT NULL DEFAULT now(),
    read_at timestamptz,
    UNIQUE (verification_id, status)
);
CREATE INDEX verification_notifications_inbox_idx ON verification_notifications (user_id, created_at DESC);
CREATE TRIGGER live_verification_notice AFTER INSERT OR UPDATE OF read_at OR DELETE ON verification_notifications
    FOR EACH ROW EXECUTE FUNCTION nextbuf_live_member('user_id');
