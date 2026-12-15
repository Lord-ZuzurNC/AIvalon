-- +goose Up
ALTER TABLE lorebooks ADD COLUMN scan_depth INTEGER NOT NULL DEFAULT 4;

-- +goose Down
ALTER TABLE lorebooks DROP COLUMN scan_depth;
