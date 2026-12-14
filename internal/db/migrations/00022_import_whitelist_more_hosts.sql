-- +goose Up

-- More card hosts. The whitelist matches exact hostnames and every
-- redirect hop, so the file/CDN hosts that actually serve the card
-- (avatars.charhub.io, raw.githubusercontent.com, ...) are listed too,
-- not only the site's main domain. Each host is appended only when
-- it isn't already a line of the list (users may have added it).
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'botbooru.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'botbooru.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'jannyai.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'jannyai.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'datacat.run'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'datacat.run' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'pygmalion.chat'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'pygmalion.chat' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'server.pygmalion.chat'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'server.pygmalion.chat' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'assets.pygmalion.chat'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'assets.pygmalion.chat' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'avatars.charhub.io'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'avatars.charhub.io' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'api.chub.ai'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'api.chub.ai' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'gateway.chub.ai'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'gateway.chub.ai' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'raw.githubusercontent.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'raw.githubusercontent.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'release-assets.githubusercontent.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'release-assets.githubusercontent.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'media.githubusercontent.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'media.githubusercontent.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'gist.githubusercontent.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'gist.githubusercontent.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'ct-cards.storage.character-tavern.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'ct-cards.storage.character-tavern.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'api.aicharactercards.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'api.aicharactercards.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'www.taverncard.com'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'www.taverncard.com' || char(10) || '%';
UPDATE app_settings SET png_import_whitelist = png_import_whitelist || char(10) || 'realm.risuai.net'
WHERE char(10) || png_import_whitelist || char(10) NOT LIKE '%' || char(10) || 'realm.risuai.net' || char(10) || '%';

-- +goose Down

-- No-op: can't tell these hosts apart from ones the user added by hand.
SELECT 1;
