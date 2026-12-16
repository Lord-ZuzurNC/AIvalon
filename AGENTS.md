# AIvalon

Local, single-user web app for AI roleplay with character cards, personas, and lorebooks.

## Stack

- Go 1.27.4, `net/http`, and server-rendered `templ`.
- SQLite via `modernc.org/sqlite`, with goose migrations applied at startup.
- htmx and SSE, classless Pico.css, `web/static/tokens.css`, and `web/static/aivalon.css`.

## Setup commands

Run these from the repository root, where the server can find `web/static/`.

```sh
go build ./cmd/aivalon
./aivalon
```

Open `http://127.0.0.1:4140`. Use `./aivalon -c` to check AIvalon and llama-server status, `./aivalon -r` to restart, `./aivalon -s` to stop, and `./aivalon -h` for all commands. `go test ./...` runs the test suite. After template edits, run `templ generate` with templ v0.3.1118.

App environment variables are `AIVALON_ADDR`, `AIVALON_DB`, `AIVALON_DEMO`, `AIVALON_I18N_DIR`, `AIVALON_LLAMA_BIN`, `AIVALON_LLAMA_MODELS_DIR`, `AIVALON_OPEN_BROWSER`, and `AIVALON_TRANSLATE_TIMEOUT_SECONDS`.

## Code style

- Format Go with `gofmt`. Commit generated `*_templ.go` files after running `templ generate`. Never hand-edit them.
- Append numbered SQL files in `internal/db/migrations/`. Never edit a released migration.
- Add UI strings to both `web/static/i18n/en.json` and `web/static/i18n/fr.json`. Check that layouts accommodate longer French copy.

## Testing

Go tests live in `*_test.go` files alongside the code, including in `cmd/aivalon/` and `internal/`. Run a single package with `go test ./internal/web`.

## Security

- Keep the default bind on `127.0.0.1`. Preserve the `requireLocalHost` DNS-rebinding guard and `WithSecurityHeaders`.
- Preserve the Vault's AES-256-GCM encryption and PIN lockout, and the URL-import hostname whitelist.
- Keep secrets out of the repository. Serve assets locally without CDNs or web fonts.

## PR & commit conventions

Keep PRs focused and report what changed and which checks ran. Release commits use `Release vX: ...`.

For a release, update `AppVersion` in `internal/web/about.go`, the tags in `scripts/linux_install.sh` and `scripts/windows_install.ps1`, the install commands in `README.md` and `README_fr.md`, and `CHANGELOG.md`. `TestAppVersionMatchesInstallerTags` checks both installer tags against `AppVersion`.

## UI & Design System

Read `./DESIGN.md` for UI work and `./PRODUCT.md` for the intended users and product goals. `docs/DESIGN.md` records technical architecture. The root `DESIGN.md` defines the visual system.

## Project structure

- `cmd/aivalon/` contains the CLI, server setup, routes, and llama.cpp sidecar lifecycle.
- `internal/web/` contains HTTP handlers, templ views, streaming, imports, and Vault logic. `internal/db/` contains queries and migrations.
- `internal/llmclient/` and `internal/imageclient/` call model backends. `internal/prompt/` assembles narrator prompts and handles reply guards.
- `internal/i18n/` loads translations. `internal/langdetect/` detects the language of imported text.
- `internal/airena/` runs benchmarks. `internal/catalogue/` describes known models. `internal/machine/` detects hardware specs for results.
- `web/static/` contains CSS, JavaScript, translations, images, model data, and AIrena scenarios.

## Custom instructions

- Keep one AIvalon executable with its companion `web/` directory, no JavaScript build step, and offline operation with a local backend.
- Preserve the sidebar: four core sections (Chat, World, Character, Settings) plus the Vault and AIrena, no nested nav. New features go inside an existing section.
- Treat NSFW roleplay as in scope. Keep UI copy neutral about user content.
- **Character** means an AI-played card. **Persona** means the human player.
