-- +goose Up
UPDATE app_settings
SET system_prompt_template = REPLACE(REPLACE(system_prompt_template,
    '{{persona_name}}', '{{user}}'),
    '{{persona_description}}', '{{user_description}}');

-- +goose Down
UPDATE app_settings
SET system_prompt_template = REPLACE(REPLACE(system_prompt_template,
    '{{user}}', '{{persona_name}}'),
    '{{user_description}}', '{{persona_description}}');
