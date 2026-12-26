# Changelog

Newest release first.

## Unreleased

> **Warning: AIvalon built from source permanently erases an old PIN Vault and everything in it the first time the Vault is accessed.** Back up first: stop AIvalon and copy `aivalon.db` and `web/static/uploads/`, or take your items out of the Vault in v0.5.2-beta.2. The distributed v0.5.2-beta.2 is unchanged.

- **Passphrase vaults only.** A Vault created with a PIN (v0.5.1b and earlier) is erased on the first Vault access (opening or unlocking the Vault), not at startup, with its hidden chats, characters, lorebooks, encrypted text, and images. The Vault then asks for a new passphrase. If a visible chat uses a hidden character or lorebook, nothing is deleted and the Vault stays locked until that chat no longer depends on it. A vault in an unrecognized format is never opened or changed.
- The Vault dialog has one passphrase field; the PIN keypad is gone.
- `scripts/vault_decrypt.py` handles passphrase vaults only and refuses any other vault format. It now applies the same salt rules as the server: 600,000 to 6,000,000 PBKDF2 iterations and an even-length hex salt of at least 16 bytes. Its tests (`python3 -m unittest discover -s scripts/tests -p 'test_*.py'`) use temporary data only.
- **Group scenes in ComfyUI.** On SDXL and SD 1.5, up to three characters are each refined in their own area of the image after the first pass, so their looks and actions mix less. Each character adds a short extra pass; the extra time has not been measured. Flux and manual prompts use a single prompt, and a fourth character joins the shared prompt.
- **Broken images are caught before the chat.** A ComfyUI image that is empty, mostly transparent, a single flat color, the wrong size, over 16,777,216 pixels (4096 × 4096) in total, or split by a hard seam is discarded instead of saved. With a random seed, AIvalon tries once more with a new seed; with a fixed seed, the generation fails. The check does not judge anatomy or content.
- **No prompt in saved images.** The embedded ComfyUI starts with `--disable-metadata`, so the PNGs it saves no longer store the scene prompt or workflow.
- **Anime model for adult scenes.** For consensual adult illustration, the anime catalogue includes [Animagine XL 3.1](https://huggingface.co/cagliostrolab/animagine-xl-3.1), whose model card documents content rating tags. Results are not guaranteed.
- **Scene description.** The chat model gets a more precise English instruction (framing, light, gaze, distinct positions). Intimate scenes are described only between consenting adults. When the model refuses or replies with no usable scene twice, its reply is no longer offered as a prompt: the dialog says so and leaves an empty field to write the scene yourself. Models can still refuse.
- **AIrena image comparison** (source builds only, not in a published release). AIrena → Compare image models (`/airena/images`) runs a series of 8 fixed scenes with an LLM profile and a ComfyUI image profile: the LLM writes each scene prompt and ComfyUI draws it. The General series covers anime, photo, oil, cyberpunk, sci-fi, fantasy, watercolor, and noir. The Adult series is opt-in: you confirm you are an adult, and it only runs on anime checkpoints, as non-photorealistic adult illustration (anime, charcoal, oil, cyberpunk, sci-fi, fantasy, watercolor, noir). Each scene's synthetic context, never your chats or cards, goes to the chosen LLM profile. Rate each image + or −, and the next one starts. After an error, try again or skip the scene. Pause anytime and resume the series later. Export JSON holds contexts, prompts, models, seeds, and votes, without images. Images are stored unencrypted in SQLite (`aivalon.db`), outside the Vault, until you delete the series. Votes train or tune nothing.

## v0.5.2-beta.2

Installers that pick a GPU build, and a new default roleplay model.

- **llama.cpp for your GPU.** The installers pin [llama.cpp b13710](https://github.com/ggml-org/llama.cpp/releases/tag/b13710) and choose a build: CUDA 12.8 (Linux) or CUDA 12.4 with cudart (Windows) for NVIDIA, Vulkan (Linux) or ROCm 10 (Windows) for AMD, SYCL for Intel when available, CPU otherwise. A build is kept only if `llama-server --list-devices` sees its GPU; otherwise the installer falls back to CPU. A SHA-256 mismatch still stops the install. On Linux the installer also needs `timeout` and `sort`.
- **New default model.** New installs, CPU or GPU, get [qwen-4b-2507-rp-mahou](https://huggingface.co/mradermacher/qwen-4b-2507-rp-mahou-GGUF) (`Q4_K_M`, 2.50 GB, by Pranavz, quantized by mradermacher), trained for roleplay in English. Its French is still to be evaluated. Existing installs keep their Qwen2.5 model.
- **llama-server options.** When the installed llama-server supports them, AIvalon starts it with `--moe-cache-fit` instead of `-cmoe` on a CUDA or HIP GPU, and with `--no-mmproj` so models load for text only.

## v0.5.2-beta.1

Vault passphrases, encrypted hidden text, and verified installs. Tags now follow SemVer (`v0.5.2-beta.1`). **Back up `aivalon.db` and `web/static/uploads/` before upgrading.**

- **Verified installs.** The installers download llama.cpp build b13676 and a pinned revision of the Qwen2.5-3B model instead of the newest ones, and check AIvalon, llama.cpp, and the model against SHA-256 hashes written in the installer before using them. A file that does not match is deleted and the previous install is left as it was. Your database and uploads are kept. On Windows, the Visual C++ runtime runs only if it carries a valid Microsoft signature.
- **AIrena tables are wider and sortable.** Click a column header to sort (scores high to low, names A to Z; click again to reverse). The table scrolls sideways instead of squeezing, and speed fits on one line ("5.9 tokens/s · 10.8 s", time to first token on hover).
- **New vaults use a passphrase.** Creating the Vault now asks for a passphrase (12 characters or more) instead of a PIN. The browser stretches it with PBKDF2-SHA256 (600,000 iterations) before deriving the AES-256-GCM key, so each guess against a copied database costs 600,000 hash rounds instead of one. The passphrase never leaves the browser: passphrase vaults need `http://127.0.0.1` or HTTPS (no plain-HTTP LAN fallback), and the server checks that the key it receives matches the vault before setting up, unlocking, unhiding, or deleting anything. Vaults created with a PIN keep their PIN and their encrypted images unchanged. `scripts/vault_decrypt.py` handles both kinds.
- **Hidden text is encrypted.** With the Vault key (AES-256-GCM), `aivalon.db` now encrypts a vaulted chat's title, summary, messages, and alternative replies; a vaulted character's description, personality, scenario, greetings, example messages, author's note, and original JSON; and a vaulted lorebook's entry keys and content. Names, entry settings, game state, and chat settings stay plain. Items hidden while the Vault is locked are encrypted on the next unlock, all at once or not at all, before the Vault opens. A key that cannot read text already encrypted is refused. Taking an item out of the Vault decrypts it. A chat outside the Vault that uses a hidden character or lorebook needs the Vault unlocked. Deleting the Vault keeps its passphrase or PIN while any encrypted text remains, including in characters and lorebook entries. Older copies of the database (backups, snapshots) keep the old plain text. **Back up `aivalon.db` and `web/static/uploads/` before upgrading:** older versions cannot read encrypted text, so to downgrade, take items out of the Vault first or restore the backup. `scripts/vault_decrypt.py` still decrypts images only.
- **PIN vaults.** Vaults created with a PIN (v0.5.1b and earlier) keep it: their key is a single SHA-256 of a salt and the PIN, and only new vaults use PBKDF2, so every PIN can be tried offline from a copy of the database. To move to a passphrase, take everything out, delete the empty Vault, and create it again.
- **Safer local server.** Pages cannot be framed by other sites, chat streams refuse requests from other sites and other local ports, and a URL import cannot be redirected onto this computer's own services. Locking the Vault also invalidates the unlock token on the server, and an existing Vault secret can no longer be replaced through setup.
- **Collapsed sidebar:** icons are centred, and the current page shows as a bold gold icon instead of a box that spilled over the edge. Same on phones. Touch targets and card labels are larger on phones.
- Lorebook keywords match non-Latin and accented text.

## v0.5.1b

Image generation with ComfyUI. Tags now read v<major>.<minor>.<patch>b (b for beta).

- **Generate images from your chat.** Install ComfyUI and a recommended model from Settings → Image. Review and edit the scene before generating, see the progress, and cancel if needed. Existing A1111 and Forge backends can use the same flow.
- Uninstalling AIvalon keeps your downloaded image models by default. Use `--all` to remove them along with the rest of the install folder.
- **Windows installer on a fresh PC.** The local AI model failed to start on Windows without the Microsoft Visual C++ runtime; the installer now installs it when missing (Windows asks for permission once).
- Stopping image generation leaves nothing behind: cancelling, an idle engine or quitting AIvalon also stops ComfyUI on Windows.

## v0.4-beta-6

Fixes from a full design, translation and accessibility pass.

### Fixes
- **The Vault works from a phone.** On plain HTTP over home WiFi the browser has no Web Crypto, so PIN forms did nothing; the PIN is now hashed in the page either way.
- Escape on a full-page confirmation goes back instead of leaving a blank page.
- A failed start of the local AI model shows a translated page instead of raw English text.
- Settings forms return to the tab you were on and say "Saved"; a bad context size shows a translated error. Resetting the system prompt asks first.
- AIrena: deleting a result uses the usual confirmation dialog, elapsed time reads `mm:ss`, and detail grades use the same scale as the table.

### Look and feel
- Theme colours moved to `web/static/tokens.css`. Animations stop when your system asks for reduced motion. Menu shadows are lighter in the light theme, the PIN tray only glows on entered digits, and font sizes and spacing follow the design scale.

### Translation
- Sentences are no longer stitched from pieces, so French reads naturally (trim notice, image presets, Vault labels). Remaining hard-coded English text and error messages are translated.

### Accessibility
- Every dialog has a name and is a real modal; tabs work with the arrow keys; icon-only buttons, chat counts, status dots and score bars have spoken labels; touch targets are at least 44 px on phones; wide tables scroll in their own region. The new-chat character picker works without JavaScript.

## v0.4-beta-5

Machine specs with AIrena results, your results file, and our reference results.

### Merlin's AIrena
- **Machine specs with every result.** AIvalon reads your OS, CPU, RAM, GPU and VRAM (Linux and Windows) and records them with each result.
- **Your results are saved to a file.** Every finished run is added to `airena-user-results.json` next to your database; judging a run updates its entry. "Download your results" exports all your runs with your machine's specs.
- **Two tables:** "Your results", measured on your machine, and "Our results": 48 reference runs (4 models × 6 scenes at 8K and 16K) measured on an RTX 4070 Ti 12 GB, i7-13700KF, 64 GB RAM. The model catalogue cards show the best reference score.
- The results file format is now version 2 (one entry per run, with its machine); version 1 files are no longer read.

## v0.4-beta-4

Merlin's AIrena, and a model catalogue page.

### Merlin's AIrena
- **Compare your models on role-play.** A new page in the sidebar plays the same scripted scenes on the models you pick (all models of all your AI backends), at 4K to 32K context, in English and French: 6 starter scenes test memory, several characters at once, strict world rules, letting you decide for your character, and long stories. Runs queue and play one at a time; you can cancel them.
- **Automatic scores, out of 50:** respect of your character's choices (15), memory (10), lore and rules (10), several characters (5), staying in the story's language (5) and speed (5, with words per second and time to first word). Each run can be opened to read every reply and see which checks passed.
- **Optional judge, out of 45:** pick a model to grade coherence (20), character fidelity (15) and creativity (10), with a short reason for each. Its scores are shown separately with its name. A remote API model is recommended; a small local judge gives rough scores. "SFW/NSFW freedom" (5) is not measured.
- **Export and compare.** Export your results with a note about your machine. Reference results shipped with AIvalon appear beside yours and on the model catalogue (none ship yet).
- For the local llama.cpp, a context size larger than what a model is loaded with is skipped, with a hint on how to raise it.

### Model catalogue
- **Settings → AI models → Browse the model catalogue** lists the known models with every quantization, its size and estimated VRAM. Filter by your VRAM, tags or installed models (found from your GGUF files and saved AI models; nothing is downloaded).

Database migrations run automatically on start (now at version 31).

## v0.4-beta-3

Game State: quests, inventory, relationships and notes for each chat.

- **Story → Game state** keeps quests, inventory, relationships and notes for each chat. The narrator sees your saved entries with every reply. Branches start with the latest game state, even when you branch from an earlier message. Database migrations run automatically on start (now at version 30).
- **Suggest now** asks the model to propose changes from the last four messages. Accept or dismiss them individually or all at once. Nothing changes until you accept. "Suggest updates after each reply" does it automatically; it is off by default because it adds one model call per reply. Small local models make rougher suggestions, so check them before accepting.

## v0.4-beta-2

Model catalogue, first part.

- **Known models get a card.** On the AI model form, a model AIvalon knows (Rocinante X 12B, Stheno v3.4 8B, Qwen2.5 3B Instruct, Cydonia 24B v4.1) shows a small card under its name: the quantization read from the file name and its size, an estimate of the VRAM it needs, the recommended context, the chat template, tags and a link to its Hugging Face page. Unknown models show nothing.
- **Use recommended settings.** A button on the card fills the generation settings and context size. You can still change them, and nothing is saved until you press Save. The model pages give no sampler settings, so for now these are AIvalon's defaults.
- **Fix:** the Settings page no longer raises a script error when it opens.

## v0.4-beta-1

Light theme, more model settings, and story memory. First step towards Merlin's AIrena (see docs/ROADMAP.md).

### Look
- **Light theme.** The sun/moon button beside EN switches between the dark isle and a light parchment version. The browser remembers the choice.
- **Readable on light backgrounds.** Messages over a chat background use a darker glass, and the writing tips under the message box have a soft shadow.
- **Language menu fixes.** Its note stays inside the menu, and in a chat it opens above the conversation instead of behind it.

### Models
- **More generation settings** for each AI model: Top K, Min P, Repeat penalty and Max output tokens, beside Temperature and Top P. New models start with 0.85 / 0.95 / 40 / 0.05 / 1.05.
- **Context size per model.** It decides how much of the chat fits in each reply (the old character budget now only applies to models without one). For the local llama.cpp, each model loads with its own context size after `aivalon -r`.

### Memory
- **Lore looks further back.** World entries trigger on keywords from the last few messages, the AI's included (4 by default, "Messages to scan" on each world), and lore takes at most a quarter of the room.
- **Story so far.** Story → Summary has a summary sent to the AI with every reply (`{{summary}}` in the system prompt, added to yours automatically).
- **Automatic summary.** When older messages no longer fit, the AI adds a short summary of them to "Story so far" in the background, after your reply. It is condensed when it grows long, and never overwrites your own edits. "Update automatically" turns it off per chat; "Rebuild summary" starts it over. A branch keeps the summary only when it doesn't cover anything after the branch point.

### Commands
- **`aivalon -u` / `--uninstall`** removes the app and keeps your database, models and uploaded images; re-running the installer brings everything back. `--all` deletes the whole install folder. It lists what it will delete and asks for "yes" (`-y` skips the question), and only stops the AIvalon running from its own folder.

Database migrations run automatically on start (now at version 29). Small local models write rougher summaries; you can edit them by hand at any time.

## v0.3-beta-11

A more immersive chat screen, background layouts, and models with strict chat templates.

- **The chat uses the whole screen.** It fills everything right of the sidebar, so the background art does too. Lines still wrap at about 120 characters; bubbles take up to 75% of the width.
- **See-through messages.** Over a background image, messages and bubbles are much lighter, with a stronger blur behind them so the text stays readable.
- **Background layout.** Story → Appearance → Image layout: Fill (crop edges, the default), Fit (whole image), Stretch or Tile. Saved per chat.
- **Smaller buttons** across the app, and a smaller ⋮ menu. "New chat from here" is now **New chat branch**, "Copy" is **Copy text**.
- **Models with strict chat templates work** (Mistral-based ones like Rocinante): messages sent to the model always alternate between you and the AI, merging back-to-back ones and adding a "[Start of the scene]" turn before an opening greeting.

Database migrations run automatically on start (now at version 25).

## v0.3-beta-10

Start and stop commands, a guard against the AI writing as you, and card-style placeholders.

- **Launching a new version replaces the old one.** Running `aivalon` (or the shortcut) while the same version is already running just opens it in the browser; a different version stops the old one, its llama-server included, and starts.
- **`aivalon` commands.** `-c`/`--check` shows AIvalon's PID, address, version and uptime, plus llama-server's PID, port and model workers; `-s`/`--stop`, `-r`/`--restart`, `-o`/`--open`, `-v`/`--version`, `-h`/`--help`.
- **The AI can't keep writing as you.** When a reply starts a line with your persona's name as a speaker label (`Z: "…"`, `**Z:**`, `You:`), generation stops there and the reply keeps only what came before. If nothing is left, it regenerates (at most twice). Lines addressing you ("Lily turns to Z: …") are not affected.
- **Placeholders match character cards.** The system prompt uses `{{user}}`, `{{user_description}}` and `{{char}}` like cards do (`{{persona_name}}` and `{{persona_description}}` still work and saved prompts are renamed). Cards also accept `{{character}}`, any letter case, and the old `<USER>`/`<BOT>`.
- **Back from a vault chat** goes to the vault's chat list without asking for the PIN again.
- **Cards with several characters inside** ("Lily and Ember") no longer show "Lily and Ember: Lily:": a reply that names its own speaker hides the card's name.
- **Lighter message box.** No band behind it: the page shows through, and messages scrolling under it are blurred, fading out at the edges.

Database migrations run automatically on start (now at version 24). Upgrading from v0.3-beta-9: the old version can't be stopped by the new one on Windows; stop it first (`taskkill /IM aivalon.exe /F`). On Linux the installer's new version stops it for you.

## v0.3-beta-9

Easier card imports from the sites people actually share cards on, and multiple greetings.

### Import

- **Pick a source, paste an ID.** The "From URL" tab has a source list (RisuRealm, Chub, Botbooru, Pygmalion, Character Tavern, TavernCard, AI Character Cards, GitHub, or a direct link). Paste the card's ID or its page link; a short hint under the field says where to find it. Lorebooks can come from Chub, Botbooru, AI Character Cards and GitHub.
- **JSON from allowed sites.** Allowed sites can now send JSON as well as card PNGs, so lorebooks and JSON cards import from them. A link that returns a web page says so instead of failing silently.
- **More allowed sites.** Botbooru, JannyAI, Datacat, Pygmalion and RisuRealm, plus the file servers the existing sites really download from (chub's avatars.charhub.io, raw.githubusercontent.com, Character Tavern's and AI Character Cards' download hosts…). Existing installs get them added on start.
- **Pygmalion characters come with their picture,** fetched from the avatar the export points to.
- **Bigger cards.** Imports can be up to 100 MB (some RisuRealm cards embed many images). The saved picture leaves the embedded data out, so a 44 MB card becomes a 2 MB portrait.
- **Lorebook names** from Botbooru-style exports are kept.

### Greetings

- **Characters can have several greetings.** Add them under First message in the character editor; imported cards keep theirs (and they are translated with the rest of the card).
- **Choose how the chat opens.** A new chat starts on greeting 1, with a small ‹ Greeting 1/3 › picker above it to switch until you send your first message. Works in the vault too.

Database migrations run automatically on start (now at version 23). Cards imported before this release don't have their extra greetings; re-import them to get those.

## v0.3-beta-8

Fixes from a first install as a regular Linux user, plus a round of chat and library changes.

### Install and setup

- **Install from GitHub Releases.** The English and French guides include direct installer commands for this prerelease.
- **Upgrade by rerunning the installer.** Both installers track the installed version and preserve the database and uploaded files.
- **Start with `aivalon` or the shortcut.** The launchers open the browser as soon as AIvalon starts listening. Linux also shows a startup notification when available.
- **The default local model works in router mode.** Existing profiles using the bundled model’s filename are migrated to its model ID.
- **The About page shows the current release.** A test checks that its version matches both installer tags.

### Chat

- **Continue.** Next to ‹ 1/1 › ↻, Continue finishes a reply that was cut off (by the token limit or Stop) from where it stopped, or lets the story move on without you writing anything.
- **The AI no longer plays your character.** The system prompt now says plainly that your persona's words, actions, thoughts and decisions are yours to write. Custom prompts get the rule too.
- **Story opens over the chat** instead of pushing it aside, and closes when you click outside it or press Escape. World and Characters in its Summary can be folded.
- **Backgrounds apply as you pick them,** with no Apply button. Character images now work as backgrounds in vault chats.
- **Writing aids insert for you.** Clicking *action* or "dialogue" under the message box adds the pair of marks with the cursor between them, or wraps the selected text.
- **Lighter look.** The message box area and bubbles are translucent like the rest of the page. "… is writing" has no background and stays visible above the message box when the "local models can take a moment" note appears.
- **Vault chats stay in the vault** (/vault/chat/…), with a Back link; normal chats have one too.

### Library and vault

- **Lorebooks open in a dialog,** built like the character one; entries can be added, edited and toggled without leaving it.
- **Cards keep their size** when there are only one or two of them, on Characters and Worlds. The introduction sentence on Worlds is gone.
- **The vault looks like the rest of the app:** the same chat list, cards and ⋮ menus.
- **Opening the vault is a dialog** from the sidebar; a wrong PIN shows its error there.
- **Importing a PNG that isn't a character card** shows the error in the import dialog instead of a separate black page.

Upgrading adds two small database migrations (version 21); they run on their own at startup.

## v0.3-beta-7

A seventh chat design pass (13 critique findings), about rerolling and stopping replies.

- **Another reply, where you finish reading.** The latest reply always ends with ‹ 1/1 › ↻. ↻ (or › on the last version) asks for a new reply; ‹ › switch between the versions you have. Regenerate is still in the ⋮ menu, and Alt+R now works on macOS and French keyboards too.
- **Calmer stops.** Stopping before the first word says "Reply stopped before it began." with Retry, instead of a warning about the AI model, and that stays true after a reload. A stopped latest reply shows "Stopped · Regenerate".
- **Switching versions keeps your place.** Keyboard focus stays on the arrow you used, and screen readers hear "Reply 2 of 3". A short note explains that the version shown is the one kept when you reply.
- **Group and game-master replies** stream with their "Narrator:" label already in place, so nothing jumps when they're saved. French puts a space before the colon on names inside replies, and label sizes match on phones.
- **Small touches.** Stop has a visible label on phones, the New chat dialog title uses the story serif, the English hint says "↑ edit your last message", and the reply switcher lines up with the text.

## v0.3-beta-6

A sixth chat design pass (16 critique findings), focused on not losing the story.

- **Alternative replies.** Regenerate (or Alt+R) no longer deletes the previous reply. The latest reply shows ‹ 1/2 › to switch between versions; editing changes the version shown, deleting removes them all.
- **Stopped replies are kept properly.** Pressing Stop turns the partial reply into a normal message straight away, with its name, ⋮ menu and a "Stopped" note.
- **Speaker names in group and game-master replies.** Lines like `Veyra: "…"` show the name in bold, for your characters and for ones the model invents.
- **While a reply is writing,** pressing Enter says "Wait for the reply, or press Stop." The Stop button is now a labelled lilac button, distinct from Send, and the neutral waiting text reads "The story continues…".
- **Phone fixes.** The ⋮ menu of the last message opens below the header and fits on screen; names inside a reply match the speaker label; the duplicate back button is gone.
- **Errors from chat actions** (edit, delete, regenerate, new chat from here) return to the chat with a notice instead of a bare text page.
- **Small touches.** The composer hint shows *action* and "dialogue" in their real colours, French puts a space before the colon after names, the Story button has an outline, one focus ring on the message box, Story's empty states point to where to fix them, and character names in the picker no longer get hyphenated.

Upgrading adds a small database migration (version 19); it runs on its own at startup.

## v0.3-beta-5

A fifth chat design pass (16 critique findings), plus streaming fixes found by testing a reply end to end.

- **Replies are styled while they stream.** *Actions* and "dialogue" get their colours as the words arrive, instead of showing raw asterisks until the reply is finished.
- **Fixed: "Narrator" on one-character chats.** A reply streamed in under the character's name, then turned into "Narrator" once saved. It now keeps the character's name; group chats still say Narrator.
- **Readable menus.** The highlighted item in ⋮ menus (messages, chat list, language) was dark on dark and looked disabled. It's now parchment on lilac.
- **Coloured narration switch.** Story → Appearance has a new "Coloured narration" option, on by default. Turn it off to read *actions* as plain italic text instead of blue.
- **Editing.** The cursor starts at the end of the text, and Cancel asks before throwing away changes (phones have no Escape key).
- **Failed replies** name the AI model that didn't answer and always keep the technical details. On phones, Retry scrolls into view above the message box.
- **Calmer chrome.** No more glows on buttons, a thin line under the chat header, no gap above it on phones, and the desktop "← Chats" link is gone (the sidebar already shows it).
- **Bubbles.** No curved speaker line around the corners, and your own name is no longer repeated on your bubbles. On phones, bubbles are wider.
- **Small touches.** Picker cards line up, speaker names get their own line on phones, the Story button shows when its panel is open, Home/End jump to the first/last message menu, and the chat-list ⋮ has a full-size tap area.

## v0.3-beta-4

A fourth chat design pass (18 critique findings), including a fix for a v0.3-beta-3 bug on phones.

- **Fixed: Send on phones.** Tapping Send could do nothing: the formatting hint under the message box disappeared as the box lost focus, and the button moved away from your finger. The box now keeps its height and Send always works.
- **Safer "Save & regenerate".** It's offered only on your latest message, so editing an older line can no longer silently delete the rest of the story.
- **Safer editing.** Escape asks before throwing away changes, the edit box grows with the text, and screen readers announce which message you're editing.
- **Failed replies.** The reason ("The storyteller didn't answer…") is still shown after a reload, and "Check the AI model" takes you straight to that model's row in Settings, with Test connection.
- **Deleting a chat** uses the same dialog inside the page as deleting a message.
- **Phones.** The back arrow and menu button sit at the left of the chat header, the ⋮ in bubbles moves to the corner so text uses the full width, the side menu no longer starts off-screen, and every small control has a 44px tap area.
- **New chat.** "Start chat" stays visible while you scroll the form, and long character names show in full (up to three lines).
- **Small touches.** A visible explanation under "New chat from here", one heading style in the Appearance tab, "Utilisateur" as the default persona name in French, and no glow on focused menu buttons.

## v0.3-beta-3

A third chat design pass (20 critique findings), plus a fix for a v0.3-beta-2 bug.

- **Fixed: invisible character names** in the New chat picker (they were dark on dark).
- **Editing on phones.** The message box hides while you edit, the edit form scrolls into view, and the speaker name stays visible.
- **Deleting a message** opens a dialog inside the chat that quotes the message, instead of a separate page.
- **Failed replies.** After a reload, "No reply yet." keeps the "Check the AI model" link. Retry is a proper button.
- **Keyboard and screen readers.** Focus returns to the message box after sending, and each message's ⋮ menu is announced with the speaker and position.
- **Story panel.** A book icon instead of ⓘ, a "Summary" first tab, calmer headings, and on phones a full-width sheet that keeps its height between tabs.
- **Phones.** A short formatting hint while typing, a side menu with labels and a dimmed background, larger chat-list text, and 44px tap targets everywhere.
- **Group chats** show "Writing…" while waiting, instead of always "Narrator".
- **New chat form.** Characters come first, with one-line help under Persona and World.
- **Reading.** Message lines are capped at about 68 characters on wide screens. The header initial sits in a circle.
- **Design system.** The stylesheet now uses only the sizes, colours and corner radii documented in `DESIGN.md`.

## v0.3-beta-2

A second chat design pass, from a new UX critique (35 findings, all addressed).

- **Safer Regenerate.** Regenerate is offered only on the latest AI reply, so it can no longer wipe the rest of a story from an older message. Earlier messages keep "New chat from here".
- **Edit AI replies.** Narrator and character replies can be edited (Save / Cancel), to fix a word without regenerating.
- **Chat list.** Each chat shows the character's face, its last line and how long ago you played, newest first.
- **Story panel.** Three tabs instead of six: Story (AI model, persona, world, characters by name), Characters and Appearance, plus Gallery when an image backend exists. The ⓘ button is labelled "Story" on wide screens.
- **Phones.** The text column uses the full width of the screen; the side menu opens from a button in the chat header. Bubbles use up to 85% of the width.
- **Calmer reading.** Dialogue is softer and less bold, narration blue passes contrast everywhere, your own messages have a visible lilac line, the title is smaller, and the menu is no longer all gold.
- **Clearer errors.** A failed reply is a quiet notice in plain words ("The storyteller didn't answer…") with Retry and a link to check the AI model. After a reload you see "No reply yet." with Retry.
- **Message box.** "What do you do?" placeholder, a dismissible hint for `*action*`, `"dialogue"` and Shift+Enter, ↑ to edit your last line, Alt+R to regenerate. While waiting it says "Veyra is writing…", and after 10 s notes that local models can take a moment.
- **Words.** "Chat" (FR "discussion") everywhere, no more "lorebook" or "session" in the chat screens, "Delete this message?" / "Delete" for messages, consistent "facultatif" in French.
- **Accessibility.** A "Skip to message box" link, 44px menu targets, and the language switcher now says it also sets the story language.
- **Installers renamed** to `scripts/linux_install.sh` and `scripts/windows_install.ps1`.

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
