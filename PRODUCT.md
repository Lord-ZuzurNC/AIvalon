# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

Server-rendered Go app opened in a browser at `127.0.0.1:4140`, also reached from a phone on the same home WiFi (`AIVALON_ADDR`). Mobile layout is a real use case, not an afterthought.

## Users

Primary: Lord and a small circle of friends, not all technical and not all English speakers (French first). They use AIvalon for long, story-driven AI roleplay sessions, often for hours, often at night.

Secondary: people who find the project on GitHub and want to try local AI roleplay without setting up a toolchain.

## Product Purpose

A local, single-user web app for AI roleplay. It replaces rate-limited hosted apps (the original target was OOC): the user talks to an LLM on their own machine through character cards, personas, and lorebooks they control. Success means a friend can install it with one command, import a character, and be roleplaying minutes later, with nothing leaving their computer.

## Positioning

- **Zero-setup install.** One installer script (Linux/Windows) fetches llama.cpp, a default model, and AIvalon; one binary, no Node/Python/runtime, works offline. AIvalon starts and stops its own llama.cpp sidecar.
- **Simplicity over knobs.** Fewer settings and screens than SillyTavern: four top-level sections (Chat, World, Character, Settings), no nested navigation, plain forms. A new option has to earn its place.

## Operating Context

- Long reading/writing sessions in dark rooms; eye comfort over hours matters.
- Character cards and lorebooks come from the SillyTavern-adjacent ecosystem (e.g. Character Tavern PNG downloads) and must import as-is.
- Backend is any OpenAI-compatible endpoint (llama.cpp, Ollama, hosted API); responses stream token by token over SSE and can be stopped mid-generation.
- Used on desktop browsers and on a phone over home WiFi (plain HTTP on a trusted network, accepted risk).

## Capabilities and Constraints

- Chat with one or more characters per session (group roleplay): streamed replies, regenerate, edit, branch, delete, duplicate session, per-session background.
- Character cards (Character Card V2/V3, PNG `tEXt` or JSON, file or URL import), personas, lorebooks (World Info), backend profiles with connection test.
- The Vault: PIN-gated (4/6/8 digits, lockout), contents encrypted at rest (AES-256-GCM).
- Image generation (A1111/Forge) is coded but disabled by default and unvalidated.
- Stack constraints: Go `net/http`, `templ`, htmx + SSE, SQLite, Pico.css classless base overridden in `web/static/aivalon.css`. No JS build step, no CDN or web fonts (must work offline, ships as one binary).
- i18n: flat JSON per language in `web/static/i18n/`; English default, French shipped. Nav, sidebar, and About are translated; Chat/Character/World/Vault/Settings still hardcode English (tracked follow-up). Copy must survive French string lengths.
- Terminology follows the Character Card spec: **Character** = AI-played card, **Persona** = the human player.
- Mature/NSFW roleplay is a legitimate, in-scope use. The UI must not moralize, warn, or hide it.
- Privacy is a fact of the product (local only, nothing leaves the machine), not the lead pitch.

## Brand Commitments

- Name: AIvalon. Incumbent theme in `aivalon.css` is called "Avalon" (dark, literary, gold accent); its visual specifics belong in DESIGN.md, not here.
- License: AGPLv3.
- Bilingual project (README in English and French).

## Evidence on Hand

- Screenshots of every main screen: `docs/screenshots/02`–`10` (settings, import, lists, new chat, chat, Vault).
- Technical design record: `docs/DESIGN.md` (architecture and decisions, not a visual system).
- No testimonials, usage numbers, or press exist. Do not invent any.

## Product Principles

1. Installing and first chat must stay one command and a few clicks; never add a setup step a non-technical friend would stumble on.
2. Fewer, clearer controls beat SillyTavern-style completeness. Four sections, no nested nav.
3. The story is the product: long reading sessions at night on desktop or phone must stay comfortable.
4. Respect the user's content and choices: no moralizing, no lock-in, standard card formats in and out.

## Accessibility & Inclusion

- Comfortable for hours of night reading (dark default, restrained contrast without losing legibility).
- Usable on a phone-sized screen.
- Interface must work in French as well as English (longer strings, no hardcoded per-language text).
