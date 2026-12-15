-- +goose Up
ALTER TABLE sessions ADD COLUMN summary TEXT NOT NULL DEFAULT '';
UPDATE app_settings
SET system_prompt_template = system_prompt_template || char(10, 10) || '{{summary}}'
WHERE instr(lower(system_prompt_template), '{{summary}}') = 0;

-- +goose Down
UPDATE app_settings
SET system_prompt_template = substr(system_prompt_template, 1, length(system_prompt_template) - 13)
WHERE substr(system_prompt_template, -13) = char(10, 10) || '{{summary}}';
ALTER TABLE sessions DROP COLUMN summary;
