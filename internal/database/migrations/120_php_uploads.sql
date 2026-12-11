CREATE TABLE php_legacy.upload_files (
    path text PRIMARY KEY,
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    sha256 text NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
    upload_key text UNIQUE REFERENCES uploads (key) ON DELETE SET NULL
);
