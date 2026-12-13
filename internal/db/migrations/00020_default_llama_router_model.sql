-- +goose Up
UPDATE backend_profiles
SET model = 'Qwen2.5-3B-Instruct-Q4_K_M'
WHERE model = 'Qwen2.5-3B-Instruct-Q4_K_M.gguf';

-- +goose Down
UPDATE backend_profiles
SET model = 'Qwen2.5-3B-Instruct-Q4_K_M.gguf'
WHERE model = 'Qwen2.5-3B-Instruct-Q4_K_M';
