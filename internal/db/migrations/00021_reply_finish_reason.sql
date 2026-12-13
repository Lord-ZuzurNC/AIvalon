-- +goose Up
ALTER TABLE messages ADD COLUMN finish_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE message_alternatives ADD COLUMN finish_reason TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE message_alternatives DROP COLUMN finish_reason;
ALTER TABLE messages DROP COLUMN finish_reason;
