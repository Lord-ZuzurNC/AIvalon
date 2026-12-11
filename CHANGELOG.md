# Changelog

Newest release first.

## v0.3-beta-1

A design pass on the chat screen, driven by a full UX critique (32 findings, all addressed).

- **Replies you can see and control.** A reply now streams into a proper message, with the character's name (or "Narrator" in group chats) and a "…" until the first words arrive, instead of raw `World:` text. A **Stop** button replaces Send while a reply is being written. It cancels the request to the backend, and whatever was already written is kept. If the backend can't be reached, the chat says so in plain language ("Couldn't reach the AI model…") with **Retry** and **Settings** links, and no longer retries silently forever. Reloading a chat no longer restarts a reply on its own.
- **Safer editing.** Deleting a message or a whole chat now asks for confirmation. Inline edit has **Cancel** (and Escape), and a plain **Save** next to "Save & regenerate". Copy works over plain HTTP from a phone on your home WiFi and confirms with "Copied".
- **A real message box.** It grows as you type, Shift+Enter adds a line (on touch screens Enter adds a line and the button sends), your draft is kept per chat, and the box stays at the bottom of the screen while you scroll up to reread.
- **Reading.** Character lines get the gold speaker line, like the narrator's. Quoted dialogue keeps its quote marks ("…", “…”, « … ») in bold yellow. Narration is no longer italic, which is easier on the eyes over long sessions. The chat cover shows the character's portrait or initial, and no longer changes colour on every reload.
- **Calmer controls.** One ⓘ button in the header opens the session panel. The list/bubbles choice moved into that panel, and "Generate image" is now a quiet grey control instead of a second gold button.
- **Session panel.** On wide screens it sits beside the conversation instead of covering it. On narrower screens it opens as a sheet over a dimmed page. It works fully from the keyboard: focus moves in, Escape closes it, and its tabs follow the arrow keys.
- **Phones.** Every chat control has a tap target of at least 44px, ⋮ menus open upward near the bottom of the screen, the header stays one compact line, and the page no longer runs past the screen.
- **Accessibility.** The message box has a label, placeholder text is easier to read (5:1 contrast), and screen readers announce new replies.
- **Plainer words.** "Backend profile" is now "AI model", the new-chat form says "World" like the menu, and "Branch" is now "New chat from here", with a tooltip. French plurals are fixed ("1 personnage associé"). The new-chat form puts characters first and tucks the AI model and image preset under "More options".
- **Design docs.** `PRODUCT.md` and `DESIGN.md` at the repository root now record who AIvalon is for and its visual system ("The Isle at Dusk").

## v0.2-beta-1

- **One-shot AIO installer** for Linux (`scripts/install.sh`) and Windows (`scripts/install.ps1`). It asks for an install directory, then downloads and unpacks everything with no manual extraction step: the newest llama.cpp CPU build from llama.cpp's GitHub releases, a bundled low-end default model (Qwen2.5-3B-Instruct, `Q4_K_M` GGUF, ~2 GB), and the AIvalon release binary with its `web/` folder. It writes a launcher (`run-aivalon.sh` / `run-aivalon.ps1`) and offers to create a shortcut at the end (a desktop shortcut on Windows, an application-menu entry on Linux). Re-running it skips the parts that are already installed. On Linux an interrupted model download resumes where it stopped.
- **Built-in llama.cpp sidecar supervisor.** Set `AIVALON_LLAMA_BIN` and `AIVALON_LLAMA_MODELS_DIR` (the installer's launcher sets both) and AIvalon starts `llama-server` itself, in router mode on the models folder, on the port of the "llama.cpp (local)" profile. It logs to `llama-server.log` next to the database and polls `/health` until the server answers `{"status":"ok"}` (60 s timeout). When AIvalon exits it shuts the server down: SIGTERM, a 5 s grace period, then SIGKILL. On Linux this goes to the whole process group, so per-model child processes are stopped too, and if AIvalon crashes the kernel still sends SIGTERM to `llama-server`. If a healthy server is already listening on that port, AIvalon uses it and doesn't start a second one. If the port is taken by something else, or only one of the two variables is set, AIvalon exits with a clear error. Leave both variables unset and AIvalon works exactly as before, with you running your own backend. *Windows caveat:* the Windows side is untested. Only `llama-server` itself gets killed there, so per-model child processes can be left running.
- **Preconfigured default backend profile "llama.cpp (local)"**, added by a database migration. It points at `http://127.0.0.1:9931/v1` with model `Qwen2.5-3B-Instruct-Q4_K_M.gguf`, temperature 1.0 and top P 0.9, which matches what the installer sets up. It is an ordinary profile that you can edit or delete like any other.
- **Loading screen** while the local backend warms up: a plain page with the AIvalon title and an animated "Loading" status (translated, French included) that reloads every second and turns into the app once llama.cpp is healthy. If the backend fails to start, the page shows the reason.

## v.01-beta-1

First release. A local, single-user web app for AI roleplay against any OpenAI-compatible LLM backend, with no inference engine built in.

- **Character cards** (Character Card V2/V3, the SillyTavern-compatible format): import from PNG or JSON, from a file or a URL, or write one by hand. Multiple reference images per card, and any of them can be made the avatar.
- **Personas**: your own profile as the human player, separate from the characters the AI plays.
- **Lorebooks** (World Info): per-entry trigger strategy, insertion order, probability. You can import them on their own, and one embedded in a character card is extracted automatically.
- **Chat**: multiple characters per session, token-by-token streaming (SSE), regenerate/edit/branch/delete per message, session duplication, custom background per session.
- **Backend profiles** for any OpenAI-compatible `chat/completions` endpoint (llama.cpp, Ollama, a hosted API), with a connection test that detects and lists available models.
- **The Vault**: a PIN-gated space (4, 6 or 8 digits, lockout after repeated wrong guesses) for characters, lorebooks and sessions. Everything hidden in it is encrypted at rest (AES-256-GCM).
- **Image generation** against an AUTOMATIC1111/Forge backend, with named presets. The code is complete but it is **disabled by default** in release builds because it hasn't been validated yet.
- **Settings**: backend profiles, personas, system prompt template, context budget, and the hostname whitelist for importing cards from a URL.
- UI language switcher (English and French). Only part of the UI is translated so far.

Known limitations: changing the Vault PIN doesn't re-encrypt files that are already hidden, and personas can't be hidden in the Vault.
