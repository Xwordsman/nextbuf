ALTER TABLE site_settings ADD COLUMN profile_cover bytea
    CHECK (octet_length(profile_cover) BETWEEN 1 AND 2097152);

ALTER TABLE users ADD COLUMN profile_cover bytea
    CHECK (octet_length(profile_cover) BETWEEN 1 AND 2097152);
