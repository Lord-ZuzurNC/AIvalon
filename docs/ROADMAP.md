# Roadmap: models, memory, Merlin's AIrena

Four tracks, done in order. Each step is small enough to ship on its own (one release, or part of one), keeps the app working, and has a clear check.

Status: ✅ done · 🔨 in progress · ⬜ planned

## 1. Model settings ✅ (v0.4-beta-1)

| Step | What | Check |
|---|---|---|
| 1.1 ✅ | Top K, Min P, Repeat penalty, Max output tokens in the AI model form; defaults pre-filled for new models (0.85 / 0.95 / 40 / 0.05 / 1.05). | Values reach the request body; empty fields aren't sent. |
| 1.2 ✅ | Context size per model (tokens), never sent to the API. History trimming uses it (≈3 chars per token, room kept for the reply); the global character budget only applies to models without one. | Long chat on an 8K and a 16K model: the trim notice appears at the right point. |
| 1.3 ✅ | Local llama.cpp: per-model context written to a `--models-preset` file at start, when the installed llama.cpp supports it. Applies after `aivalon -r`. | `aivalon -c` and llama-server.log show the right context per model. |
| 1.4 ✅ | New installs get the defaults on the local llama.cpp profile. | Fresh database shows them in the form. |

## 2. Model catalogue ✅ (2.1–2.4; 2.5 later)

| Step | What | Check |
|---|---|---|
| 2.1 ✅ (v0.4-beta-2) | `web/static/models/catalogue.json`: the schema (id, name, author, architecture, parameters, repository, file-name patterns, recommended quantization / VRAM / context, capabilities, recommended settings, tags, benchmark status) and 3–5 entries checked by hand on their Hugging Face pages. Loaded and validated at start; a bad file logs and is ignored. | Unit test on the loader; app starts with a broken file. |
| 2.2 ✅ (v0.4-beta-2) | Match local models to entries by file name (pattern + quantization suffix). Show a small card on the AI model form: VRAM, quantization, context, tags, link to the repository. | A known GGUF shows its card; an unknown one shows nothing. |
| 2.3 ✅ (v0.4-beta-2) | "Use recommended settings" button: fills the form fields from the entry (still editable, nothing saved until Save). | Button fills, Cancel discards. |
| 2.4 ✅ (v0.4-beta-4) | Catalogue page (Settings → Models catalogue): browse entries, filter by VRAM and tags, mark the ones already installed. No downloading. | Filters work; installed ones marked. |
| 2.5 (later) | Optional download of a catalogue model into the models folder (user confirms, size shown, resumable). | Only after 2.1–2.4 are used for a while. |

## 3. Memory ✅ (3.1–3.6; 3.7 later)

Today: when the history doesn't fit, the oldest messages are dropped and the model forgets them. Lore entries trigger on keywords, but only from your last message.

| Step | What | Check |
|---|---|---|
| 3.1 ✅ (v0.4-beta-1) | Lore scan depth: keywords are looked for in the last N messages (default 4, setting per world), not only the last one. Entries sorted by insertion order, capped at a share of the context (default 25%). | Test: a keyword two messages back still pulls its entry; the cap drops the lowest-priority entries. |
| 3.2 ✅ (v0.4-beta-1) | Story summary, storage and display: `sessions.summary` + "Summary" box in Story → Summary, editable by hand, sent in the system prompt through a new `{{summary}}` placeholder (added to the default prompt; existing prompts get it appended by a migration). | Editing the summary changes the next reply's prompt. |
| 3.3 ✅ (v0.4-beta-1) | Automatic summary: when the trim would drop messages, the model first summarises them into the summary (after the reply finishes, never blocking it; one at a time per chat). The summary's own size is capped; when it grows past the cap it is condensed. | Long chat: the trim notice says "summarised" instead of "forgotten"; summary stays under its cap. |
| 3.4 ✅ (v0.4-beta-1) | Summary controls: "Regenerate summary" and "Pause automatic summary" per chat; branch chats copy the summary up to the branch point. | Branch keeps the right summary. |
| 3.5 ✅ (v0.4-beta-3) | Game State, storage and display: per-chat key/value lists (Quests, Inventory, Relationships, Notes) in a new Story tab, edited by hand, sent through `{{game_state}}`. | Edits show up in the next prompt. |
| 3.6 ✅ (v0.4-beta-3) | Game State suggestions: after a reply, the model proposes changes (a quest finished, an item gained) as a small "Accept / Dismiss" list. Nothing changes without the player. | Wrong suggestions can be dismissed; accepted ones are saved. |
| 3.7 (later) | Search-based memory (RAG): only if 3.1–3.6 aren't enough. Needs an embedding model running beside the chat model. | Decided after using 3.3 on long campaigns. |

## 4. Merlin's AIrena (benchmark) ✅ (v0.4-beta-4)

Built after 1 and 3, so it grades the app as people use it.

| Step | What | Check |
|---|---|---|
| 4.1 ✅ (v0.4-beta-4) | Scenario format (JSON): character card, world, persona, scripted player turns, and per-turn checks. 5–6 starter scenarios in EN and FR (memory test with planted facts, multi-character scene, strict-lore scene, player-autonomy trap, long-context scene). | Scenarios load and validate. |
| 4.2 ✅ (v0.4-beta-4) | Runner: plays a scenario against one model at a given context size, records replies, timings (time to first token, tokens/s) and finish reasons. Runs in the background, cancellable, one model at a time. | A run on the local model completes and is saved. |
| 4.3 ✅ (v0.4-beta-4) | Automatic scores (no judge): speed, player autonomy (persona-guard hits), memory (planted facts recalled), lore rules (forbidden/required facts), language consistency (language detector), speaker consistency (multi-character). | Each scorer unit-tested on fixed replies. |
| 4.4 ✅ (v0.4-beta-4) | AIrena page: pick models (all detected on all backends), context sizes (4K / 8K / 16K / 32K), language; run; results table and per-criterion bars using the 100-point weighting. | Runs from the UI; results persist across restarts. |
| 4.5 ✅ (v0.4-beta-4) | Optional judge: a chosen model (local or remote API) grades narrative coherence, character fidelity and creativity against a fixed rubric. Judge-based scores shown separately and labelled with the judge's name. | Same replies graded twice give close scores. |
| 4.6 ✅ (v0.4-beta-4) | Reference results: your runs exported to `web/static/models/airena-results.json`, shipped with releases and shown beside the user's own results; catalogue entries show their score. | Shipped results appear without running anything. |
| 4.7 ✅ (v0.4-beta-5) | Machine specs (OS, CPU, RAM, GPU, VRAM) recorded with every result; user results appended to `airena-user-results.json` next to the database; "Your results" and "Our results" tables; reference file filled with 48 runs at 8K and 16K. | Specs detected; a finished run lands in the file. |

## Order of releases (suggested)

1. Track 1 (all steps).
2. 3.1 + 3.2 (quick memory wins, no automation).
3. 3.3 + 3.4 (automatic summary).
4. 2.1–2.3 (catalogue basics).
5. 3.5 + 3.6 (Game State). ✅ v0.4-beta-3
6. 2.4, then 4.1–4.4. ✅ v0.4-beta-4
7. 4.5 + 4.6. ✅ v0.4-beta-4
