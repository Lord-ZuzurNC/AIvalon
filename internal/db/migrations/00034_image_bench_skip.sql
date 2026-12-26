-- +goose Up
-- A skipped case keeps its place in the series without an image and can never be rated.
ALTER TABLE image_bench_items ADD COLUMN skipped INTEGER NOT NULL DEFAULT 0 CHECK(skipped IN (0,1) AND (skipped = 0 OR vote = 0));
ALTER TABLE image_bench_items ADD COLUMN skip_reason TEXT NOT NULL DEFAULT '';
-- Image settings (checkpoint, sampler, steps, size) as JSON, for comparing runs.
ALTER TABLE image_bench_items ADD COLUMN settings TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE image_bench_items DROP COLUMN settings;
ALTER TABLE image_bench_items DROP COLUMN skip_reason;
ALTER TABLE image_bench_items DROP COLUMN skipped;
