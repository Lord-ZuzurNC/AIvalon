-- +goose Up
ALTER TABLE messages ADD COLUMN alternative_idx INTEGER NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0;

CREATE TABLE message_alternatives (
    message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
    idx INTEGER NOT NULL,
    content TEXT NOT NULL,
    stopped INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (message_id, idx)
);

-- +goose Down
DROP TABLE message_alternatives;
ALTER TABLE messages DROP COLUMN stopped;
ALTER TABLE messages DROP COLUMN alternative_idx;
