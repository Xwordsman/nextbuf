ALTER TABLE topics
    ADD COLUMN highlight_color text NOT NULL DEFAULT 'accent',
    ADD COLUMN highlight_bold boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT topics_highlight_color_check CHECK (
        highlight_color IN ('accent', 'red', 'orange', 'green', 'blue', 'purple')
        OR highlight_color ~ '^#[0-9a-f]{6}$'
    );
