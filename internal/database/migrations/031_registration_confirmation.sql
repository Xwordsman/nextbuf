ALTER TABLE pending_registrations ADD COLUMN last_requested_at timestamptz NOT NULL DEFAULT '-infinity';

ALTER TABLE users
    ADD COLUMN registration_terms_version text,
    ADD COLUMN registration_terms_accepted_at timestamptz;
