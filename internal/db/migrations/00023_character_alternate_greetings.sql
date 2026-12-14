-- +goose Up
ALTER TABLE character_cards ADD COLUMN alternate_greetings TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE character_cards DROP COLUMN alternate_greetings;
