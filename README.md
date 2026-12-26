# AIvalon

🇫🇷 [Lire en français](README_fr.md)

![A chat in AIvalon: the character's opening line](docs/screenshots/08-chat-started.png)

AIvalon lets you play interactive stories with AI characters, right on your own computer.
You choose the characters and play your own role, and the AI plays theirs.

> **Beta version (v0.5.2-beta.2): GPU builds of llama.cpp and the Mahou roleplay model.**

> [!WARNING]
> **Running AIvalon built from source? Back up your Vault first.** The current source code supports passphrase vaults only. The first time you open the Vault, it permanently erases an old PIN Vault (created with v0.5.1b or earlier) and everything in it: hidden chats, characters, lorebooks, and their images. Startup alone erases nothing. If a visible chat uses a hidden character or lorebook, nothing is erased and the Vault stays locked. Before opening the Vault, stop AIvalon and copy `aivalon.db` and `web/static/uploads/`, or take your items out of the Vault in v0.5.2-beta.2. The distributed v0.5.2-beta.2 is unchanged.

- Runs on your computer, with no account and no online service required.
- Import ready-made characters or create your own.
- Generate scene images and hide private content behind a passphrase.

## Install

Download the latest version from the [Releases page](https://github.com/Lord-ZuzurNC/AIvalon/releases), or use the commands below.
**Upgrading from v0.5.1b or earlier? Back up first.** Stop AIvalon and copy `aivalon.db` and `web/static/uploads/` before running the installer. On the first Vault unlock, hidden text is encrypted, and older versions cannot read it (see [Your data and network use](#your-data-and-network-use)).
The v0.5.2-beta.2 installer downloads AIvalon, a llama.cpp build for your hardware (GPU or CPU, see below), and the qwen-4b-2507-rp-mahou model (about 2.5 GB). It asks for an install folder and offers to create a shortcut.

**Windows (PowerShell)**

```powershell
Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/Lord-ZuzurNC/AIvalon/releases/download/v0.5.2-beta.2/windows_install.ps1" -OutFile windows_install.ps1
powershell -ExecutionPolicy Bypass -File windows_install.ps1
```

The default folder is `%LOCALAPPDATA%\AIvalon`. The installer also installs the Visual C++ runtime if it is missing. Open a new terminal afterwards so that `aivalon` is on your PATH.

**Linux**

```bash
curl -fLO https://github.com/Lord-ZuzurNC/AIvalon/releases/download/v0.5.2-beta.2/linux_install.sh
bash linux_install.sh
```

The script needs `bash`, `curl`, `tar`, and `sha256sum`. The default folder is `~/.local/share/aivalon`, and the `aivalon` command goes in `~/.local/bin`.

**Upgrade:** run the newer installer and choose the same folder. Your database and uploads are kept.

**GPU support.** The installer picks a [llama.cpp b13710](https://github.com/ggml-org/llama.cpp/releases/tag/b13710) build for your hardware:

- NVIDIA: CUDA 12.8 on Linux, CUDA 12.4 with its cudart runtime on Windows.
- AMD: Vulkan on Linux, ROCm 10 on Windows.
- Intel: SYCL when available.
- Otherwise CPU.

Each build is kept only if `llama-server --list-devices` sees the GPU. If not, the installer falls back to CPU. A download that does not match its SHA-256 stops the installer instead. New installs, CPU or GPU, get [qwen-4b-2507-rp-mahou](https://huggingface.co/mradermacher/qwen-4b-2507-rp-mahou-GGUF) (`Q4_K_M`, 2.50 GB, by Pranavz, quantized by mradermacher). It is trained for roleplay in English, and its French is still to be evaluated. An existing install keeps its Qwen2.5 model. On Linux, these installers also need `timeout` and `sort`.

## First chat

1. Start AIvalon with the shortcut or the `aivalon` command. Your browser opens `http://127.0.0.1:4140` and shows a loading screen while llama.cpp starts.
2. The **llama.cpp (local)** backend profile is ready to use. You can add a persona in **Settings → Your persona**. If you skip it, chats use a built-in "User" persona.
3. Import a character: in **Characters**, click ⤓ and drop a card PNG. For example, the [Veyra card on Character Tavern](https://character-tavern.com/character/baconery/veyra) comes with a lorebook, which appears in **Worlds**.
4. Open **Chats → New chat**. Choose the profile, persona, characters, and lorebook, then click **Start chat**.

<details>
<summary>Screenshots of these steps</summary>

![Settings: adding a persona](docs/screenshots/03-settings-persona.png)
![Importing a character card](docs/screenshots/04-character-import.png)
![Characters list after the import](docs/screenshots/05-characters-list.png)
![Worlds list: the lorebook that came with the card](docs/screenshots/06-worlds-list.png)
![New chat with everything selected](docs/screenshots/07-new-chat-modal.png)

</details>

## What you can do

- **Chat** with one or more characters in the same session. Replies stream in as they are written. You can regenerate, edit, branch, or delete any message, duplicate a session, and set a custom background.
- **Import character cards** (Character Card V2/V3, PNG or JSON) from a file or a URL. URL import also accepts a page link or ID from RisuRealm, Chub, Botbooru, Pygmalion, Character Tavern, TavernCard, AI Character Cards, or GitHub.
- **Use lorebooks** (World Info) for shared lore. A lorebook embedded in a card is extracted automatically.
- **Play as yourself** with a **persona**. The AI plays the **characters**.
- **Generate images** from a scene. Install ComfyUI and a recommended model from **Settings → Image**, or use an existing AUTOMATIC1111/Forge backend.
- **Hide content in the Vault.** A passphrase hides chats, characters, and lorebooks in the app. Their images and text (chats, character cards, lorebook entries) are encrypted with AES-256-GCM under a PBKDF2-derived key. The passphrase never leaves the browser, so a passphrase vault only works at `http://127.0.0.1` or over HTTPS, not over plain-HTTP LAN. If you lose the passphrase, AIvalon cannot recover it. `scripts/vault_decrypt.py` decrypts the images outside the app (see [Your data and network use](#your-data-and-network-use)).
- **Compare models in AIrena**, the built-in roleplay benchmark.
- **Switch the interface language** between English and French with the badge in the sidebar. The model is also asked to reply in that language.

## Commands

| Command | What it does |
| --- | --- |
| `aivalon` | Start AIvalon. If the same version is already running, reuse it. |
| `aivalon -o`, `--open` | Open the running instance in the browser, or start it. |
| `aivalon -c`, `--check` | Show AIvalon and llama-server status. |
| `aivalon -r`, `--restart` | Restart AIvalon. |
| `aivalon -s`, `--stop` | Stop AIvalon. |
| `aivalon -u`, `--uninstall` | Remove the app but keep the database, models, and uploads. Add `--all` to delete the whole install folder, and `-y`/`--yes` to skip confirmation. |
| `aivalon -v`, `--version` | Print the installed version. |
| `aivalon -h`, `--help` | Show help. |

When you start a newer version, it stops the previous one. If an older release has to be stopped manually, AIvalon prints the command to use.

## Your data and network use

- By default, AIvalon listens on `127.0.0.1` only. Your chats, cards, and settings stay in a local SQLite database (`aivalon.db` in the install folder). Uploads go in `web/static/uploads/`, and the ComfyUI install goes in `comfyui/` next to the database.
- No CDN, web font, or telemetry is used. AIvalon goes online only for actions you start:
  - the installers fetch AIvalon and a pinned llama.cpp build from GitHub, a pinned model revision from Hugging Face, and, on Windows, the Visual C++ runtime from Microsoft; each AIvalon, llama.cpp, and model download is checked against a SHA-256 written in the installer before use, and the Visual C++ runtime runs only with a valid Microsoft signature;
  - importing a card from a URL contacts only whitelisted hosts, which you can edit in **Settings**;
  - installing image generation downloads ComfyUI and uv from GitHub, PyTorch from pytorch.org (or AMD's repository for ROCm on Windows), and models from Hugging Face;
  - a backend profile that points to a hosted API sends your messages to that service.
- The Vault encrypts only part of what it hides. In `aivalon.db`, AES-256-GCM covers a hidden chat's title, summary, messages, and alternative replies; a hidden character's description, personality, scenario, greetings, example messages, author's note, and original JSON; and a hidden lorebook's entry keys and content. Names, entry settings, counts, a chat's game state and settings stay plain. Images in `web/static/uploads/vault/` are encrypted. Anything hidden while the Vault is locked stays unencrypted until the next unlock. A chat outside the Vault that uses a hidden character or lorebook opens only while the Vault is unlocked. Persona avatars and other uploads are never encrypted. Anyone who can read the install folder can read the rest, so protect it with your OS account or disk encryption.
- **Old PIN vaults.** v0.5.2-beta.2 still opens a vault created with a PIN (v0.5.1b and earlier), whose key is a single SHA-256 of a salt and the PIN, so anyone with a copy of the database can try every PIN offline. AIvalon built from the current source code erases such a vault and its content on the first Vault access, then asks for a new passphrase; there is no PIN keypad anymore (see the warning at the top). `scripts/vault_decrypt.py` handles passphrase vaults only.
- Encrypting text does not erase older copies. Backups, file-system snapshots, a leftover SQLite journal, or SSD remapping can still hold the plain text from before. AIvalon turns on SQLite `secure_delete` to clear freed pages in the database file itself.
- **Back up before upgrading.** On the first unlock after the upgrade, hidden chats, characters, and lorebooks are encrypted in one step. Stop AIvalon and copy `aivalon.db` and `web/static/uploads/` first. Older AIvalon versions cannot read encrypted text. To go back to one, either take your items out of the Vault first (this decrypts them) or restore that copy. Restoring the copy loses everything changed after it. Deleting the Vault keeps its passphrase while any encrypted text remains. `scripts/vault_decrypt.py` decrypts Vault images only, not text.
- AIvalon has no login and uses plain HTTP. If you set `AIVALON_ADDR` to a LAN address, anyone on that network can open it and read everything outside the Vault.

## Advanced setup

AIvalon does not run models itself. It works with any OpenAI-compatible backend, such as llama.cpp, Ollama, or a hosted API. Skip the installer if you want a GPU build, a bigger model, or your own backend.

1. Download [llama.cpp](https://github.com/ggml-org/llama.cpp/releases) (`cuda` for Nvidia, `vulkan` for any GPU, `cpu` otherwise) and a **GGUF** model:

   | VRAM | Suggested model |
   | --- | --- |
   | ~2 GB | [Qwen2.5-3B-Instruct-GGUF](https://huggingface.co/bartowski/Qwen2.5-3B-Instruct-GGUF) (Q4_K_M), a general-purpose model |
   | ~5 GB | [Huihui-Qwen3-8B-abliterated-v2](https://huggingface.co/huihui-ai/Huihui-Qwen3-8B-abliterated-v2), which follows cards well |
   | ~9–10 GB | [Huihui-gemma-4-12B-it-abliterated](https://huggingface.co/mradermacher/Huihui-gemma-4-12B-it-abliterated-GGUF), which stays more coherent in long scenes |
   | ~16–20 GB | [Dolphin3.0-Mistral-24B](https://huggingface.co/dphn/Dolphin3.0-Mistral-24B), for long creative output |

   "Abliterated" models have their refusal layer removed, so they are less likely to break character. The regular instruct versions work too.

2. Start the server in router mode so AIvalon can list the models:

   ```sh
   llama-server -cmoe -rea off --sleep-idle-seconds 15 -c 8192 --models-dir <models folder>
   ```

   `-cmoe` keeps MoE weights on the CPU, `-rea off` hides reasoning output, `--sleep-idle-seconds 15` frees VRAM when the model is idle, and `-c 8192` sets the context size. Keep AIvalon's context budget below that size.
   To have AIvalon start and stop llama.cpp itself, set `AIVALON_LLAMA_BIN` and `AIVALON_LLAMA_MODELS_DIR` instead. AIvalon then uses `--moe-cache-fit` instead of `-cmoe` on a CUDA or HIP GPU, and `--no-mmproj` to load models for text only, when your llama-server supports these options.

3. Extract `aivalon-linux-x64.tar.gz` or `aivalon-windows-x64.zip`. Keep the `web/` folder next to the binary and run AIvalon from that folder. Windows SmartScreen may warn because the binary is not signed.
4. In **Settings → AI models**, set the **Base URL** (for example `http://127.0.0.1:9931/v1`) and click **Test connection**. Then choose a model. For roleplay, Temperature ≈ 1.0 and Top P ≈ 0.9 are a good starting point.

![Settings: a tested backend profile with a model selected](docs/screenshots/02-settings-backend-profile.png)

## For contributors

**Stack:** Go 1.27.4, `net/http`, server-rendered [templ](https://templ.guide), SQLite (`modernc.org/sqlite`, no cgo) with goose migrations applied at startup, htmx with SSE, and classless Pico.css. There is no JavaScript build step and no Node dependency.

```sh
git clone https://github.com/Lord-ZuzurNC/AIvalon.git
cd AIvalon
go build ./cmd/aivalon
./aivalon        # run from the repository root so web/static/ is found
go test ./...
```

- After editing a `.templ` file, run `templ generate` with templ v0.3.1118 (`go install github.com/a-h/templ/cmd/templ@v0.3.1118`). Commit the generated `*_templ.go` files and never edit them by hand.
- For a schema change, add a new numbered SQL file in `internal/db/migrations/`. Never edit a released migration.
- Add each UI string to both `web/static/i18n/en.json` and `web/static/i18n/fr.json`.
- Read [AGENTS.md](AGENTS.md) for conventions and release steps, [DESIGN.md](DESIGN.md) for the visual system, [PRODUCT.md](PRODUCT.md) for product goals, and [docs/DESIGN.md](docs/DESIGN.md) for architecture.

### AIrena image comparison (source only)

Source builds add AIrena → Compare image models (`/airena/images`); no published release includes it yet. Pick an LLM profile, a ComfyUI image profile, and a series of 8 scenes: General (8 styles from anime to noir) or Adult, an opt-in series for adult anime-style illustration on anime checkpoints only. The LLM gets only each scene's synthetic context and writes the prompt. Rate each image + or − to start the next one. After an error, try again or skip the scene. You can pause and resume. Images are stored unencrypted in `aivalon.db`, outside the Vault. The JSON export leaves images out. Votes train nothing. Details are in [docs/DESIGN.md](docs/DESIGN.md#airena-image-comparison).

### Environment variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `AIVALON_ADDR` | `127.0.0.1:4140` | Listen address. A non-loopback address relaxes the DNS-rebinding guard for private-LAN hosts on the same port. |
| `AIVALON_DB` | `aivalon.db` | SQLite file path. |
| `AIVALON_LLAMA_BIN` | unset | Path to `llama-server`. When it is set together with `AIVALON_LLAMA_MODELS_DIR`, AIvalon starts and stops llama.cpp itself. |
| `AIVALON_LLAMA_MODELS_DIR` | unset | Folder of `.gguf` models for that llama.cpp process. |
| `AIVALON_OPEN_BROWSER` | unset | `1` opens the browser on start. The installer launchers set it. |
| `AIVALON_I18N_DIR` | `web/static/i18n` | Folder of translation files. |
| `AIVALON_TRANSLATE_TIMEOUT_SECONDS` | `200` | Timeout per field when translating imported cards and lorebooks. |
| `AIVALON_DEMO` | `0` | `1` disables image generation. |

## License

AGPLv3, see [LICENSE](LICENSE). You have no obligations when you run AIvalon for yourself. If you run a modified version as a network service for other people, you must publish your changes.
