CREATE SCHEMA php_legacy;
REVOKE ALL ON SCHEMA php_legacy FROM PUBLIC;

CREATE TABLE php_legacy.snapshot (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    sha256 text NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
    imported_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE php_legacy.source_tables (
    name text PRIMARY KEY,
    row_count bigint NOT NULL CHECK (row_count >= 0),
    sha256 text NOT NULL CHECK (sha256 ~ '^[a-f0-9]{64}$'),
    definition text NOT NULL
);

CREATE TABLE php_legacy.source_rows (
    table_name text NOT NULL REFERENCES php_legacy.source_tables (name),
    row_number bigint NOT NULL CHECK (row_number > 0),
    payload text NOT NULL,
    PRIMARY KEY (table_name, row_number)
);
