-- Only consent collected with the updated account scope includes the username.
ALTER TABLE oauth_codes ADD COLUMN account_identity boolean NOT NULL DEFAULT false;
ALTER TABLE oauth_tokens ADD COLUMN account_identity boolean NOT NULL DEFAULT false;
ALTER TABLE oauth_grants ADD COLUMN account_identity boolean NOT NULL DEFAULT false;
