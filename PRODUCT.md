# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

Server-rendered Go app opened in a browser at `127.0.0.1:4140`, also reached from a phone on the same home WiFi (`AIVALON_ADDR`). Mobile layout is a real use case, not an afterthought.

## Users

Primary: Lord and a small circle of friends, not all technical and not all English speakers (French first). They use AIvalon for long, story-driven AI roleplay sessions, often for hours, often at night.

Secondary: people who find the project on GitHub and want to try local AI roleplay without setting up a toolchain.

## Product Purpose

A local, single-user web app for AI roleplay. It replaces rate-limited hosted apps (the original target was OOC): the user talks to an LLM on their own machine through character cards, personas, and lorebooks they control. Success means a friend can install it with one command, import a character, and be roleplaying minutes later with a local model.

## Positioning

- **Zero-setup install.** One installer script (Linux/Windows) fetches llama.cpp, a default model, and AIvalon; one binary, no Node/Python/runtime, works offline. AIvalon starts and stops its own llama.cpp sidecar.
- **Simplicity over knobs.** Fewer settings and screens than SillyTavern: four core sections (Chat, World, Character, Settings) plus two top-level tools (the Vault and Merlin's AIrena), no nested navigation, plain forms. A new option has to earn its place.

## Operating Context

- Long reading/writing sessions in dark rooms; eye comfort over hours matters.
- Character cards and lorebooks come from the SillyTavern-adjacent ecosystem (e.g. Character Tavern PNG downloads) and must import as-is.
- Backend is any OpenAI-compatible endpoint (llama.cpp, Ollama, hosted API); responses stream token by token over SSE and can be stopped mid-generation.
- Used on desktop browsers and on a phone over home WiFi (plain HTTP on a trusted network, accepted risk).

## Capabilities and Constraints

- Chat with one or more characters per session (group roleplay): streamed replies, regenerate, edit, branch, delete, duplicate session, per-session background.
- Story memory: an editable summary with optional automatic updates, and per-chat Game State for quests, inventory, relationships, and notes. Model-suggested state changes require player approval.
- Character cards (Character Card V2/V3, PNG `tEXt` or JSON, file or URL import), personas, lorebooks (World Info), backend profiles with connection test.
- Model catalogue with filters and recommended settings, and Merlin's AIrena for benchmarking models on scripted roleplay scenes.
- The Vault: passphrase-gated (legacy vaults: 4/6/8-digit PIN; lockout for both) hiding of chats, characters, and lorebooks in the UI. Images under `web/static/uploads/vault/`, a vaulted chat's title, summary, messages, and alternatives, a vaulted card's text columns and raw JSON, and a vaulted lorebook's entry keys and content are encrypted at rest with AES-256-GCM. The key comes from PBKDF2-SHA256 in the browser for passphrase vaults, which require loopback or HTTPS. Legacy PIN vaults (v0.5.1b and earlier) keep their PIN; their key is a single SHA-256 of a salt and the PIN (PBKDF2 is for new vaults only), so every PIN can be tried offline from the database. Plaintext still waiting is sealed on the next unlock or setup, in one transaction, before the token is granted. Reset keeps the secret while any ciphertext remains. Names, entry settings, game state, and session settings stay plain, and older copies (backups, journals, snapshots) are not erased. The published v0.5.1b installers still ship the PIN-only, image-only Vault. Disk access and LAN exposure are not protected globally.
- Generate images from an editable scene description in chat. Install local ComfyUI on demand from Settings → Image, or use an existing A1111/Forge backend.
- Stack constraints: Go `net/http`, `templ`, htmx + SSE, SQLite, and classless Pico.css with theme tokens in `web/static/tokens.css` and app styles in `web/static/aivalon.css`. No JS build step, CDN, or web fonts. The release includes one AIvalon binary and a companion `web/` directory.
- i18n: flat JSON per language in `web/static/i18n/`. English is the default, with French strings for the main screens. Copy must survive French string lengths.
- Terminology follows the Character Card spec: **Character** = AI-played card, **Persona** = the human player.
- Mature/NSFW roleplay is a legitimate, in-scope use. The UI must not moralize, warn, or hide it.
- Privacy is a fact of the product, not the lead pitch: with a local backend nothing leaves the machine; a hosted backend the user configures receives the requests it handles.

## Brand Commitments

- Name: AIvalon. The default "Avalon" theme (dark, literary, gold accent) is defined in `web/static/tokens.css`. See `DESIGN.md` for the visual system.
- License: AGPLv3.
- Bilingual project (README in English and French).

## Evidence on Hand

- Screenshots in `docs/screenshots/` cover settings, import, lists, new chat, chat, and the Vault.
- Technical design record: `docs/DESIGN.md` (architecture and decisions, not a visual system).
- No testimonials, usage numbers, or press exist. Do not invent any.

## Product Principles

1. Installing and first chat must stay one command and a few clicks; never add a setup step a non-technical friend would stumble on.
2. Fewer, clearer controls beat SillyTavern-style completeness. Four core sections plus the Vault and AIrena, no nested nav; anything new goes inside an existing section.
3. The story is the product: long reading sessions at night on desktop or phone must stay comfortable.
4. Respect the user's content and choices: no moralizing, no lock-in, standard card formats in and out.

## Accessibility & Inclusion

- Comfortable for hours of night reading (dark default, restrained contrast without losing legibility).
- Usable on a phone-sized screen.
- Interface must work in French as well as English (longer strings, no hardcoded per-language text).
