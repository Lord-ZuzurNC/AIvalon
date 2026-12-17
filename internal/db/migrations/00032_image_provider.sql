-- +goose Up
ALTER TABLE backend_profiles ADD COLUMN provider TEXT NOT NULL DEFAULT 'a1111';

-- +goose Down
ALTER TABLE backend_profiles DROP COLUMN provider;
