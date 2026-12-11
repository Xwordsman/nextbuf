ALTER TABLE point_gifts
    ADD COLUMN fee bigint NOT NULL DEFAULT 0 CHECK (fee BETWEEN 0 AND amount),
    ADD COLUMN note text NOT NULL DEFAULT '' CHECK (char_length(note) <= 300);
