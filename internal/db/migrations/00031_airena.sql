-- +goose Up
CREATE TABLE airena_runs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    scenario_id TEXT NOT NULL,
    scenario_title TEXT NOT NULL,
    language TEXT NOT NULL,
    profile_name TEXT NOT NULL,
    model TEXT NOT NULL,
    context_size INTEGER NOT NULL,
    started_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at DATETIME,
    status TEXT NOT NULL DEFAULT 'running' CHECK(status IN ('running','done','failed','cancelled')),
    error TEXT NOT NULL DEFAULT '',
    scores TEXT NOT NULL DEFAULT '{}',
    judge TEXT NOT NULL DEFAULT ''
);
CREATE TABLE airena_replies (
    id INTEGER PRIMARY KEY,
    run_id INTEGER NOT NULL REFERENCES airena_runs(id) ON DELETE CASCADE,
    turn INTEGER NOT NULL,
    text TEXT NOT NULL,
    ttft_ms INTEGER NOT NULL,
    total_ms INTEGER NOT NULL,
    tokens INTEGER NOT NULL,
    finish_reason TEXT NOT NULL,
    guard_hit BOOLEAN NOT NULL,
    checks TEXT NOT NULL,
    UNIQUE(run_id, turn)
);

-- +goose Down
DROP TABLE airena_replies;
DROP TABLE airena_runs;
