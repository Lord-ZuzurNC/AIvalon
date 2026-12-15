-- +goose Up
ALTER TABLE sessions ADD COLUMN game_state TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN game_state_suggest BOOLEAN NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN game_state_suggestions TEXT NOT NULL DEFAULT '';
UPDATE app_settings
SET system_prompt_template = system_prompt_template || char(10, 10) || '{{game_state}}'
WHERE instr(lower(system_prompt_template), '{{game_state}}') = 0;

-- +goose Down
UPDATE app_settings
SET system_prompt_template = substr(system_prompt_template, 1, length(system_prompt_template) - 16)
WHERE substr(system_prompt_template, -16) = char(10, 10) || '{{game_state}}';
ALTER TABLE sessions DROP COLUMN game_state_suggestions;
ALTER TABLE sessions DROP COLUMN game_state_suggest;
ALTER TABLE sessions DROP COLUMN game_state;
