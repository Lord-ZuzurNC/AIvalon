-- +goose Up

ALTER TABLE sessions ADD COLUMN background_fit TEXT NOT NULL DEFAULT 'fill';

-- +goose Down

ALTER TABLE sessions DROP COLUMN background_fit;
