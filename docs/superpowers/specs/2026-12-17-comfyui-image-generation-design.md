# Image generation with ComfyUI — design

Status: approved 2026-12-17. Target release: v0.5.1b.

## Intent

Make image generation a working, recommended part of AIvalon instead of the
current "coded but disabled and unvalidated" A1111/Forge path. A player in a
chat asks for a picture of the current scene and gets one that matches the
scene: the place, and each character as their card describes them, where they
stand, what they do and wear. On a single consumer GPU, this must never crash
or slow the chat with an out-of-memory error.

ComfyUI is the engine because it is the most capable and the most
customisable: a generation is a graph AIvalon can build per request, so the
scene can be split into layers (background plus one region per character).

## Goals

1. One click in Settings installs everything image generation needs (ComfyUI,
   its Python, PyTorch for the detected GPU, and the recommended model for the
   machine), on Linux x64 and Windows x64.
2. A chat's "Generate image" turns the current scene into a structured
   description (background, characters with appearance, clothing, action and
   position) that the player can review and edit, then into one image.
3. Characters are placed in separate regions of the image (left / centre /
   right), so attributes do not bleed between them.
4. The chat model and the image model take turns on the GPU: the chat model is
   unloaded before the image model loads, and the image model is freed before
   the chat model comes back.
5. A recommendation per machine tier, like the chat model catalogue.

## Non-goals (this design)

- img2img, inpainting, upscaling, video.
- Character consistency across images (IPAdapter, per-character LoRA).
- ComfyUI custom nodes of any kind.
- macOS, ARM, multi-GPU.
- Removing the A1111/Forge path: existing Forge users keep it, and get the
  same flow (decided by the user, see section 4).

## Anti-goals (failure even if it "works")

- The next chat message fails or crawls because image generation left VRAM
  occupied, or the image fails because the chat model still holds VRAM.
- A user who never wants images pays for it in installer size or disk space.
- A vaulted session's images or prompts readable on disk outside the Vault.
- ComfyUI reachable from the network.
- A UI that silently waits a minute with no sign of progress.

## Constraints

- One AIvalon executable plus `web/`, no JavaScript build step, offline after
  setup. ComfyUI is downloaded on demand, never bundled.
- Default bind stays 127.0.0.1; ComfyUI also binds 127.0.0.1 only.
- Setup downloads use `github.com/astral-sh/uv`,
  `github.com/astral-sh/python-build-standalone` (uv's managed Python),
  `api.github.com/repos/Comfy-Org/ComfyUI`, `download.pytorch.org`,
  `stable.repo.amd.com` (AMD on Windows), PyPI (`pypi.org` and
  `files.pythonhosted.org`) for Python requirements, and `huggingface.co`,
  including the sources' download redirects.
- Feature stays inside the existing sections: install and models in
  Settings (new "Image" tab next to "Image presets"), generation in Chat.
- UI strings in en.json and fr.json; NSFW content in scope, copy neutral.
- `AIVALON_DEMO=1` keeps image generation disabled.

## Approaches considered

Installation (picked by the user: **A**):

- **A. uv, from Settings.** AIvalon downloads the standalone `uv` binary,
  which installs a managed Python, PyTorch for the detected GPU, a pinned
  ComfyUI release and the recommended model. Same path on both OSes; nothing
  installed until the user wants images. Cost: more code in AIvalon; AMD on
  Windows depends on AMD's preview PyTorch index.
- B. Official packages in the installers (Windows portable 7z, venv on Linux).
  Two paths, NVIDIA-only portable, 8+ GB installer for everyone. Rejected.
- C. ComfyUI Desktop. Its own window and self-updates, poorly drivable
  headless, version can change under us. Rejected.

Layers (my call, open to change): **one image, one area per character** with
ComfyUI core area conditioning, rather than generating characters separately
and compositing them, which tends to look cut out and doubles generation
time.

Scene description (my call): the **session's own chat model** writes it, while
it is still loaded, instead of a separate small model, which would add a third
model swap. This generalises the existing "Suggest prompt" button.

## Design

### 1. Install manager (Settings → Image)

Everything lives in one folder next to the database: `<data>/comfyui/`
(`<data>` = directory of `AIVALON_DB`), so "Remove image generation" is a
single folder delete.

Uninstall (my call): `aivalon uninstall` treats `comfyui/` like `llama.cpp/`
(engine removed) and `comfyui/models/` like the llama models and the database
(kept unless `--all`). The uninstall plan and its tests gain these two
entries; when `AIVALON_DB` is outside the install folder, the uninstall says
where `comfyui/` is instead of touching it.

```
comfyui/
  uv/              uv binary (pinned version, sha256 checked)
  python/          UV_PYTHON_INSTALL_DIR
  cache/           UV_CACHE_DIR (deleted after a successful install)
  venv/            Python 3.13 virtual env
  ComfyUI/         pinned release, from the tag's source zipball
  models/checkpoints/
  output/  temp/  user/
  state.json       install state, versions, GPU backend, installed models
  comfyui.log
```

uv runs with `UV_PYTHON_INSTALL_DIR`, `UV_CACHE_DIR`, `UV_NO_CONFIG=1`,
`UV_MANAGED_PYTHON=1` so nothing lands in the user's home directories.

Steps, each shown in the page as it runs, each re-runnable (a failed install
resumes from the first unfinished step):

1. Check free disk space against the plan's total and say how much is needed.
2. Download `uv` (`uv-x86_64-unknown-linux-gnu.tar.gz` /
   `uv-x86_64-pc-windows-msvc.zip`), verify its `.sha256`.
3. `uv python install 3.13`, `uv venv --python 3.13 venv`.
4. Download and unpack the pinned ComfyUI tag (zipball, no git needed).
5. Install PyTorch for the GPU backend into the venv:
   - NVIDIA: `--extra-index-url https://download.pytorch.org/whl/cu130`
   - AMD Linux: `--index-url https://download.pytorch.org/whl/rocm7.2`
   - AMD Windows: AMD's index (`stable.repo.amd.com/rocm/whl-next/`), marked
     "preview" in the UI
   - Intel: `--index-url https://download.pytorch.org/whl/xpu`
   - CPU: `--index-url https://download.pytorch.org/whl/cpu`
6. `uv pip install -r ComfyUI/requirements.txt`.
7. Download the chosen model into `models/checkpoints/`, resumable, with the
   catalogue's sha256.
8. Smoke test: start ComfyUI, wait for `GET /system_stats`, record the
   device it reports, stop it.

The GPU backend is pre-selected from `machine.Detect()` (vendor from the GPU
name) and can be changed in a select before installing. The page also offers
adding or removing models later, and a "Remove image generation" button.

Install runs as a background job (one at a time) with its progress polled by
htmx, the same pattern as AIrena runs, so leaving the page does not cancel it.

### 2. ComfyUI sidecar

A supervisor like the llama.cpp one (`cmd/aivalon/llama.go`), but started on
demand, not at launch:

- Command: `venv/python ComfyUI/main.py --listen 127.0.0.1 --port <random free port>
  --disable-auto-launch --output-directory output --temp-directory temp
  --user-directory user --disable-all-custom-nodes` plus `--cpu` for the CPU
  backend. Logs to `comfyui.log`.
- Health: `GET /system_stats` answers 200.
- Started by the first image request; stopped after 10 minutes without a
  request and on AIvalon exit (process group, same as llama-server).
- Port: a free port picked at random on each launch (not a fixed 9932).
- Exposure (accepted by the user): ComfyUI has no auth and no DNS-rebinding
  guard, so while it runs any local process, or a malicious web page via DNS
  rebinding, could use it. The random port and the 10-minute idle stop limit
  that window; stopping after every image was rejected (10–20 s per image).

### 3. Image catalogue and machine tiers

New file `web/static/models/image-catalogue.json` (separate from the chat
catalogue, whose fields are chat-specific). Each entry: id, name, family
(`sd15`, `sdxl`, `flux`), file name, download URL, size, sha256, license,
style tags (realistic / anime / general), minimum VRAM, native resolution,
default steps, CFG, sampler, scheduler, negative prompt.

The chat model is unloaded during generation, so the tier depends only on the
GPU, not on the chat model's size.

| Tier | Machine | Family | Default resolution |
|---|---|---|---|
| CPU | no usable GPU | SD 1.5 finetune (~2 GB) | 512×512, few steps, minutes per image |
| Small | 4–7 GB VRAM | SD 1.5 finetune | 512×768 |
| Medium | 8–15 GB VRAM | SDXL family | 832×1216 / 1216×832 |
| Large | 16 GB+ VRAM | SDXL family default; Flux.1 schnell fp8 (Apache 2.0) offered | 1024×1024 |

Model picks per tier (one realistic, one anime/illustration where licenses
allow) are listed in the catalogue with their license shown in the UI. Flux.1
dev is not offered (non-commercial license, gated download).

Choosing the checkpoint (my call): **one image profile per installed
checkpoint**, with `model` = the checkpoint file name, named after the model
("Juggernaut XL (local)"). Installing a model seeds its profile; removing a
model deletes its profile, and presets pointing at it fall back to the
dialog's picker (the existing `ON DELETE` behaviour). This keeps today's rule:
a preset tied to a profile always wins, otherwise the dialog's picker.

Settings precedence (my call): each preset field that is set wins; an unset
field (0 / empty) takes the checkpoint's catalogue value. With no preset, the
catalogue values are used instead of today's A1111 defaults. Sampler names are
mapped from A1111 names to ComfyUI sampler/scheduler pairs; unknown names fall
back to the catalogue's.

### 4. Generation flow

From the chat's "Generate image" button:

1. **Describe the scene.** The session's chat model gets a one-shot request
   (like today's `SuggestImagePrompt`) and returns JSON:

   ```json
   {
     "background": "rain-soaked market street at dusk, lanterns",
     "shot": "wide",
     "characters": [
       {"name": "Mira", "appearance": "young woman, short silver hair",
        "clothing": "worn leather coat", "action": "pointing at a stall",
        "position": "left"}
     ]
   }
   ```

   Appearance comes from the character cards (names never reach the image
   prompt; the model describes looks instead, as the current instruction
   already requires). Invalid JSON is retried once, then the dialog falls back
   to one free-text prompt.
2. **Review.** The dialog shows the background and one row per character
   (appearance, clothing, action, position select). The player can edit,
   remove a character, or regenerate the description. Generation starts only
   on their click.
3. **Free the GPU from the chat model.** If the session uses the bundled
   llama.cpp sidecar: `POST /models/unload {"model": …}?wait=1`. Any other
   chat backend (remote API, a server the user runs) is left alone; for a
   local one the dialog warns that VRAM may be short.
4. **Generate.** Start ComfyUI if needed, build the workflow (section 5),
   `POST /prompt`, follow progress on `/ws?clientId=` (or poll
   `/history/{id}`), then fetch the PNG with `/view`.
5. **Free the GPU from the image model.** `POST /free {"unload_models": true,
   "free_memory": true}` always, even on failure or cancel. ComfyUI does not
   reliably release VRAM on its own.
6. **Bring the chat model back.** `POST /models/load {"model": …}` in the
   background so the next reply does not pay the reload; the router would
   reload it on demand anyway.
7. **Save.** As today: an `image` message, file saved (encrypted for a
   vaulted session), the scene description kept as the message text. Then
   delete the file from ComfyUI's `output/` and the prompt from its history
   (`POST /history {"delete": [id]}`) so nothing stays outside AIvalon.

Progress steps shown in the dialog, with a Cancel button
(`POST /interrupt {"prompt_id": …}`): Describing the scene · Freeing the chat
model · Starting the image engine · Loading the image model · Generating
(n/N steps) · Saving.

One GPU lock for the whole app (my call). Every call that uses the bundled
llama.cpp sidecar takes it shared: chat replies, automatic summaries, Game
State suggestions, import language detection and translation, AIrena runs and
judging. An image job takes it exclusively:

- Generate is refused (button disabled with a note) while a reply is
  streaming or an AIrena run is active; it never cancels them.
- While an image job holds the lock, a chat send is refused with "An image is
  being generated"; background work (summaries, Game State) waits for the
  lock instead of failing.
- Calls to backends AIvalon does not manage (remote APIs) skip the lock.

A1111/Forge profiles get the same flow (decided by the user): scene
description and review, the GPU lock, unload/reload of the bundled chat model,
a background job with progress and Cancel. The orchestration sits above a
small provider interface (`Generate`, `Free`, `Interrupt`); for A1111 the
scene is flattened into one prompt (background, then each character), `Free`
is the existing `unload-checkpoint`, `Interrupt` is `POST /sdapi/v1/interrupt`,
and progress is polled from `GET /sdapi/v1/progress`.

### 5. Workflow builder (regions)

Built in Go from the scene, core nodes only:

- `CheckpointLoaderSimple` → model, CLIP, VAE.
- Background prompt (background + shot + style suffix) encoded once, applied
  to the whole canvas.
- One `CLIPTextEncode` per character (appearance, clothing, action), each
  passed through `ConditioningSetAreaPercentage` with its region:
  1 character → centre 60 % wide; 2 → left / right halves; 3 → thirds.
  Overlap of ~10 % between neighbours to avoid seams.
- All joined with `ConditioningCombine` into the KSampler's positive input;
  negative prompt from the catalogue entry or preset.
- `EmptyLatentImage` (size from preset or catalogue) → `KSampler` →
  `VAEDecode` → `SaveImage`.
- More than 3 characters: the first 3 get regions, the rest are described in
  the background prompt.
- Flux: area conditioning quality is unverified; until a spike shows it
  works, the Flux path sends one combined natural-language prompt instead of
  regions.

### 6. Code layout

- `internal/imageclient/`: provider switch on the profile; new `comfyui.go`
  (submit, progress, fetch, free, interrupt, history delete) next to the
  existing A1111 code.
- `internal/comfy/` (new): install manager, state.json, sidecar supervisor,
  workflow builder, image catalogue loader.
- `internal/web/`: Settings "Image" tab, install job routes, generation job
  and progress fragment; `SuggestImagePrompt` evolves into the scene step.
- Migration (new number): `backend_profiles.provider` (`a1111` default,
  `comfyui`); a seeded "ComfyUI (local)" image profile when installed.
- llama router client: `unload` / `load` helpers next to the sidecar code.

### 7. Testing

- Unit: workflow builder output for 0–4 characters and Flux; scene JSON
  parsing and fallback; tier selection from specs; install step runner with a
  fake command runner (resume after failure); image catalogue validation.
- Integration with `httptest` fakes: a fake ComfyUI (`/prompt`, `/history`,
  `/view`, `/free`, `/interrupt`) and a fake llama router recording the order
  unload → prompt → free → load, including on failure and cancel; the same
  order with a fake A1111 server.
- Vault: generated image from a vaulted session leaves no file in ComfyUI's
  output and is encrypted in uploads.
- Manual, on real machines: NVIDIA Linux (12 GB), Windows VM (CPU tier,
  nightly dockurr run), install from scratch and resume after a killed
  download.

## Risks

- PyTorch + ComfyUI download is ~3–5 GB before any model; first install on a
  slow line takes long. Mitigated by resumable steps and a clear size estimate.
- AMD on Windows relies on AMD's preview index; marked preview.
- ComfyUI moves fast (weekly releases); pinning a tag and bumping it
  deliberately keeps the API stable.
- Area conditioning can still bleed attributes; the review step lets the
  player fix descriptions, and regions are tunable constants.
- A chat backend AIvalon does not manage cannot be unloaded; only warned.

## Left to the builder

Exact pinned versions (uv, ComfyUI tag, torch), the model list with hashes,
progress transport (WebSocket from Go vs polling `/history`), region
percentages and strengths after testing, timeouts.
