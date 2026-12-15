-- +goose Up
ALTER TABLE sessions ADD COLUMN summary_until_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN summary_auto INTEGER NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE sessions DROP COLUMN summary_auto;
ALTER TABLE sessions DROP COLUMN summary_until_id;
