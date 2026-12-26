-- +goose Up
CREATE TABLE image_bench_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    series TEXT NOT NULL CHECK(series IN ('sfw','nsfw')),
    llm_profile_id INTEGER NOT NULL,
    model_profile_id INTEGER NOT NULL,
    llm_name TEXT NOT NULL,
    model_name TEXT NOT NULL,
    error TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE image_bench_items (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id INTEGER NOT NULL REFERENCES image_bench_runs(id) ON DELETE CASCADE,
    case_index INTEGER NOT NULL,
    style TEXT NOT NULL,
    context TEXT NOT NULL,
    prompt TEXT NOT NULL,
    model TEXT NOT NULL,
    llm TEXT NOT NULL,
    seed INTEGER NOT NULL,
    image BLOB NOT NULL,
    vote INTEGER NOT NULL DEFAULT 0 CHECK(vote IN (0,1,-1)),
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(run_id, case_index)
);

-- +goose Down
DROP TABLE image_bench_items;
DROP TABLE image_bench_runs;
