-- +goose Up
-- New defaults for the local profile, unless the user already changed its
-- settings (empty, or still exactly 00018's original seed).
UPDATE backend_profiles
SET model_params = '{"temperature":0.85,"top_p":0.95,"top_k":40,"min_p":0.05,"repeat_penalty":1.05,"context_size":8192}'
WHERE name = 'llama.cpp (local)'
  AND replace(trim(model_params), ' ', '') IN ('', '{}', '{"temperature":1.0,"top_p":0.9}', '{"temperature":1,"top_p":0.9}');

-- +goose Down
-- Keep saved settings.
