# Image generation with ComfyUI — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** AIvalon installs ComfyUI on demand and turns a chat scene into one image with a region per character, swapping the chat and image models on the GPU; Forge profiles get the same flow.

**Architecture:** New `internal/gpulock` (one app-wide lock), `internal/imagegen` (scene, workflow builder, image catalogue, provider interface, generation job) and `internal/comfy` (uv-based installer, on-demand sidecar). `internal/imageclient` gains a ComfyUI client and A1111 progress/interrupt. Web handlers in `internal/web` drive it with htmx polling, like AIrena.

**Tech Stack:** Go 1.27.4 `net/http`, templ v0.3.1118, htmx, SQLite + goose, uv, ComfyUI HTTP API, llama.cpp router API.

**Spec:** `docs/superpowers/specs/2026-12-17-comfyui-image-generation-design.md`

## Global Constraints

- Target release `v0.5.1b` (new tag form `vMAJOR.MINOR.PATCHb`); not released by this plan.
- One executable + `web/`, no JS build step, offline after setup; ComfyUI downloaded on demand, never bundled.
- ComfyUI binds `127.0.0.1` only, on a random free port per launch; stopped after 10 minutes without a request and on AIvalon exit.
- Downloads only from `github.com/astral-sh/uv`, `api.github.com/repos/Comfy-Org/ComfyUI`, `download.pytorch.org`, `stable.repo.amd.com`, `huggingface.co`.
- uv runs with `UV_PYTHON_INSTALL_DIR`, `UV_CACHE_DIR`, `UV_NO_CONFIG=1`, `UV_MANAGED_PYTHON=1`; Python 3.13.
- No ComfyUI custom nodes; launch with `--disable-all-custom-nodes`.
- All install files under `<dir of AIVALON_DB>/comfyui/`.
- UI strings in both `web/static/i18n/en.json` and `fr.json`; copy neutral about content.
- `AIVALON_DEMO=1` keeps image generation disabled.
- Never hand-edit `*_templ.go`; new numbered migration only (next: `00032`).
- Character names never reach an image prompt.

## Review Focus

1. ComfyUI (or Forge) dies or errors mid-generation → the job ends with a translated error, `/free` is still attempted, the chat model is reloaded, the GPU lock is released, no half-written message stays in the chat. (Test in Task 8.)
2. The chat model returns invalid JSON twice for the scene → the dialog falls back to one free-text prompt instead of failing. (Test in Task 5.)
3. Install interrupted (network drop, AIvalon killed) → re-running resumes at the first unfinished step; a `.part` model file never counts as installed. (Test in Task 10.)
4. Not enough disk space → the install refuses before downloading anything and says how much is needed. (Test in Task 10.)
5. Vaulted session whose save fails → ComfyUI's output file and history entry are still deleted. (Test in Task 9.)

---

### Task 1: App-wide GPU lock

**Files:**
- Create: `internal/gpulock/gpulock.go`, `internal/gpulock/gpulock_test.go`
- Modify: `internal/db/backend_profiles.go` (helper), `internal/web/handlers_chat.go`, `internal/web/summary.go`, `internal/web/game_state.go`, `internal/web/import_language.go`, `internal/airena/manager.go`, `internal/airena/judge.go`
- Test: `internal/web/handlers_chat_test.go`

**Interfaces:**
- Produces:
  - `gpulock.Shared(ctx context.Context) (release func(), err error)`: blocks while an exclusive holder exists; returns `ctx.Err()` on cancel.
  - `gpulock.TryShared() (release func(), ok bool)`: non-blocking; false while exclusive is held.
  - `gpulock.TryExclusive() (release func(), ok bool)`: false while any shared or exclusive holder exists.
  - `gpulock.ExclusiveHeld() bool`, `gpulock.SharedHeld() bool`.
  - `db.IsBundledLlama(p db.BackendProfile) bool`: `p.Name == "llama.cpp (local)"` (same constant as `llamaProfileName` in `cmd/aivalon/llama.go`; move the constant to `db` and use it from both).

- [ ] **Step 1: Write failing tests** `TestExclusiveRefusedWhileShared`, `TestSharedBlocksUntilExclusiveReleased` (second goroutine's `Shared` returns only after `release()`), `TestSharedHonoursContextCancel`, `TestTryExclusiveThenTryShared` (false while exclusive).
- [ ] **Step 2: Run** `go test ./internal/gpulock` → FAIL (package missing).
- [ ] **Step 3: Implement** with a `sync.Mutex` + `sync.Cond`-free design (a mutex, counters and a channel closed on exclusive release) so `Shared` can select on `ctx.Done()`.
- [ ] **Step 4: Run** `go test ./internal/gpulock` → PASS.
- [ ] **Step 5: Wire call sites.** When `db.IsBundledLlama(profile)`: chat send uses `TryShared` and, if refused, renders the translated error `chat.image_in_progress` ("An image is being generated. Your message can be sent once it is done."); summaries, Game State, import language and AIrena runs/judging use `Shared(ctx)` (wait). Remote profiles skip the lock.
- [ ] **Step 6: Test** `TestSendRefusedWhileImageJobHoldsGPU`: hold `TryExclusive`, POST a chat message to a session on the bundled profile → response contains the `chat.image_in_progress` text, no message row created.
- [ ] **Step 7: Run** `go test ./internal/gpulock ./internal/web ./internal/airena` → PASS. Commit `gpulock: one app-wide lock for the bundled chat model`.

### Task 2: llama.cpp router unload/load

**Files:**
- Create: `internal/llmclient/router.go`, `internal/llmclient/router_test.go`

**Interfaces:**
- Produces: `llmclient.UnloadModel(ctx context.Context, baseURL, model string) error` → `POST {root}/models/unload?wait=1` body `{"model": model}`; `llmclient.LoadModel(ctx context.Context, baseURL, model string) error` → `POST {root}/models/load` body `{"model": model}`. `{root}` = `baseURL` with a trailing `/v1` removed. Success = HTTP 200 with `{"success": true}`; otherwise an error with the status and a 4 KiB-bounded body.

- [ ] **Step 1: Failing tests** with `httptest`: `TestUnloadModelPostsWaitAndModel` (path `/models/unload`, query `wait=1`, body model), `TestLoadModelStripsV1` (base `http://h/v1` → `/models/load`), `TestUnloadModelErrorOnFalse` (`{"success":false}` → error).
- [ ] **Step 2: Run** `go test ./internal/llmclient -run Model` → FAIL.
- [ ] **Step 3: Implement**, 15 s timeout each.
- [ ] **Step 4: Run** → PASS. Commit `llmclient: router unload and load`.

### Task 3: Image catalogue and machine tiers

**Files:**
- Create: `web/static/models/image-catalogue.json`, `internal/imagegen/catalogue.go`, `internal/imagegen/catalogue_test.go`

**Interfaces:**
- Produces:
  - `type Tier string` with `TierCPU = "cpu"`, `TierSmall = "small"`, `TierMedium = "medium"`, `TierLarge = "large"`.
  - `type ImageModel struct { ID, Name, Family, File, URL, SHA256, License string; SizeGB, MinVRAMGB float64; Styles []string; Width, Height, Steps int; CFG float64; Sampler, Scheduler, NegativePrompt string; Tiers []Tier; Default bool }` (JSON snake_case tags; `Family` ∈ `sd15`, `sdxl`, `flux`).
  - `LoadImageCatalogue(path string) ([]ImageModel, error)`: validates required fields, family, URL host on `huggingface.co`, unique IDs.
  - `type GPUBackend string`: `nvidia`, `amd`, `intel`, `cpu`; `DetectBackend(s machine.Specs) GPUBackend` from the GPU name (NVIDIA/GeForce/RTX → nvidia; AMD/Radeon → amd; Intel Arc → intel; else cpu). Lives here so `internal/comfy` can import `imagegen` without a cycle.
  - `TierFor(s machine.Specs, backend GPUBackend) Tier`: CPU backend or VRAM < 4 → cpu; < 8 → small; < 16 → medium; else large.
  - `ModelsFor(models []ImageModel, t Tier) []ImageModel`: default first.
- Catalogue content: per tier one realistic and one anime/illustration model where the license allows; Flux.1 schnell fp8 (`flux1-schnell-fp8.safetensors`, Apache 2.0) offered on large only; no Flux.1 dev. Resolutions: cpu 512×512, small 512×768, medium 832×1216, large 1024×1024. Each entry's sha256 and size taken from the Hugging Face file page.

- [ ] **Step 1: Failing tests** `TestDetectBackend` (table), `TestTierFor` (table: CPU backend → cpu; 6 GB → small; 12 GB → medium; 16 GB → large), `TestShippedImageCatalogueValid` (loads the real file, every tier has ≥ 1 default), `TestCatalogueRejectsForeignHost`.
- [ ] **Step 2: Run** `go test ./internal/imagegen` → FAIL.
- [ ] **Step 3: Implement** and write the JSON.
- [ ] **Step 4: Run** → PASS. Commit `imagegen: image model catalogue and machine tiers`.

### Task 4: Workflow builder with regions

**Files:**
- Create: `internal/imagegen/scene.go` (types only here), `internal/imagegen/workflow.go`, `internal/imagegen/workflow_test.go`

**Interfaces:**
- Produces:
  - `type Character struct { Name, Appearance, Clothing, Action, Position string }` (`Position` ∈ `left`, `center`, `right`).
  - `type Scene struct { Background, Shot string; Characters []Character }`.
  - `type Settings struct { Checkpoint, Family, NegativePrompt, StyleSuffix, Sampler, Scheduler string; Steps, Width, Height int; CFG float64; Seed int64 }`.
  - `BuildWorkflow(sc Scene, st Settings) map[string]any`: ComfyUI API-format graph.
  - `Regions(n int) []Region` with `type Region struct{ X, Width float64 }` (fractions of width, full height).
- Region values: 1 → `{0.2, 0.6}`; 2 → `{0, 0.55}`, `{0.45, 0.55}`; 3 → `{0, 0.4}`, `{0.3, 0.4}`, `{0.6, 0.4}`. Characters are ordered left → center → right by `Position` before assigning regions; characters past the third are appended to the background prompt as descriptions.
- Graph: `CheckpointLoaderSimple` → background `CLIPTextEncode` (background, shot, style suffix) full canvas; one `CLIPTextEncode` per character (appearance, clothing, action — never the name) → `ConditioningSetAreaPercentage` → chained `ConditioningCombine` → `KSampler.positive`; negative `CLIPTextEncode`; `EmptyLatentImage` → `KSampler` → `VAEDecode` → `SaveImage` (filename prefix `aivalon`). Family `flux`: no area nodes, one combined prompt.
- `random seed`: `Seed == -1` → a random non-negative seed chosen in Go and written into the graph (so the saved message can show it).

- [ ] **Step 1: Failing tests** `TestRegionsByCount` (exact values above), `TestBuildWorkflowTwoCharacters` (two `ConditioningSetAreaPercentage` nodes with x 0 and 0.45, both reach `KSampler.positive` via `ConditioningCombine`), `TestBuildWorkflowNeverUsesNames` (no node input contains `Mira`), `TestBuildWorkflowFourCharactersFoldsFourth`, `TestBuildWorkflowFluxNoAreas`, `TestBuildWorkflowResolvesRandomSeed`.
- [ ] **Step 2: Run** `go test ./internal/imagegen -run Workflow\|Regions` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Commit `imagegen: ComfyUI workflow with one region per character`.

### Task 5: Scene description from the chat model

**Files:**
- Modify: `internal/imagegen/scene.go`; `internal/web/handlers_image.go` (replace `buildImagePromptInstruction`)
- Test: `internal/imagegen/scene_test.go`, `internal/web/handlers_image_test.go`

**Interfaces:**
- Consumes: `Scene`, `Character` (Task 4).
- Produces:
  - `imagegen.ParseScene(text string) (Scene, error)`: accepts the JSON object alone or wrapped in a ```json fence; normalises unknown positions to `center`; drops characters with empty appearance.
  - `imagegen.FlattenScene(sc Scene) string`: one comma-separated prompt (background, shot, then each character's appearance, clothing, action, position) for A1111 and Flux.
  - `web.buildSceneInstruction(persona db.Persona, characters []db.CharacterCard, messages []db.ChatMessage) []llmclient.Message`: same grounding as today (characters block, last 6 non-image messages); asks for exactly the JSON shape `{"background","shot","characters":[{"name","appearance","clothing","action","position"}]}`, looks not names, positions `left|center|right`.
  - `(h ChatHandlers) DescribeScene(w, r)` on `POST /chat/{id}/images/scene`: calls the session's LLM (under `gpulock.Shared` when bundled), parses, retries once on parse failure, then renders the review form; on the second failure renders the review form in free-text mode with the raw reply as the prompt.

- [ ] **Step 1: Failing tests** `TestParseSceneFenced`, `TestParseSceneBadPositionBecomesCenter`, `TestFlattenSceneOrder`, and in web `TestDescribeSceneFallsBackAfterTwoBadReplies` (fake LLM returning prose twice → form has the free-text textarea filled with that prose).
- [ ] **Step 2: Run** `go test ./internal/imagegen ./internal/web -run Scene` → FAIL.
- [ ] **Step 3: Implement**; remove `SuggestImagePrompt` and its route, keeping its tests' intent moved to the new handler.
- [ ] **Step 4: Run** → PASS. Commit `image: structured scene description with review fallback`.

### Task 6: Provider clients (ComfyUI, A1111 additions)

**Files:**
- Create: `internal/imageclient/comfyui.go`, `internal/imageclient/comfyui_test.go`
- Modify: `internal/imageclient/client.go` (A1111 `Interrupt`, `Progress`)

**Interfaces:**
- Produces:
  - `imageclient.ComfyClient{BaseURL string}` with
    `Submit(ctx, graph map[string]any) (promptID string, err error)` (`POST /prompt` with a random `client_id`; 400 → error carrying `node_errors`),
    `Wait(ctx, promptID string, progress func(done, total int)) (Output, error)` (polls `GET /history/{id}` every 500 ms; calls `progress(0, 0)` meaning indeterminate, since step counts are only on `/ws`, which this plan leaves out),
    `Fetch(ctx, o Output) ([]byte, error)` (`GET /view?filename=&subfolder=&type=output`),
    `Free(ctx) error` (`POST /free {"unload_models":true,"free_memory":true}`),
    `Interrupt(ctx, promptID string) error` (`POST /interrupt {"prompt_id": id}`),
    `DeleteHistory(ctx, promptID string) error` (`POST /history {"delete":[id]}`),
    `Healthy(ctx) bool` (`GET /system_stats` 200).
  - `type Output struct{ Filename, Subfolder string }`.
  - `imageclient.InterruptA1111(ctx, profile) error` (`POST /sdapi/v1/interrupt`), `imageclient.ProgressA1111(ctx, profile) (done, total int, err error)` (`GET /sdapi/v1/progress`, fields `state.sampling_step`, `state.sampling_steps`).
- Progress transport decision (builder's call in the spec): polling `/history` only; the dialog shows the step label and an indeterminate bar for ComfyUI, n/N for A1111.

- [ ] **Step 1: Failing tests** against an `httptest` fake ComfyUI: `TestComfySubmitReturnsPromptID`, `TestComfySubmitNodeErrors`, `TestComfyWaitReadsOutput` (history appears on third poll), `TestComfyFreeBody`, `TestComfyDeleteHistoryBody`, `TestA1111Progress`.
- [ ] **Step 2: Run** `go test ./internal/imageclient` → FAIL.
- [ ] **Step 3: Implement**; reuse `maxResponseBytes` and the bounded error body.
- [ ] **Step 4: Run** → PASS. Commit `imageclient: ComfyUI client, A1111 progress and interrupt`.

### Task 7: Provider column on image profiles

**Files:**
- Create: `internal/db/migrations/00032_image_provider.sql`
- Modify: `internal/db/backend_profiles.go`, `internal/web/settings.templ` (profile form), `internal/web/handlers_settings.go`, i18n files
- Test: `internal/db/backend_profiles_test.go`, `internal/web/handlers_settings_test.go`

**Interfaces:**
- Produces: `BackendProfile.Provider string` (`"a1111"` default, `"comfyui"`); column `backend_profiles.provider TEXT NOT NULL DEFAULT 'a1111'`. Profile form shows a Provider select only for kind `image`.

- [ ] **Step 1: Failing tests** `TestBackendProfileProviderDefaultsToA1111`, `TestCreateImageProfileWithComfyProvider` (form round-trip).
- [ ] **Step 2: Run** `go test ./internal/db ./internal/web -run Provider` → FAIL.
- [ ] **Step 3: Implement** migration (with `-- +goose Down` dropping the column), struct, queries, form, keys `settings.profile_provider`, `settings.provider_a1111`, `settings.provider_comfyui` in en and fr; `templ generate`.
- [ ] **Step 4: Run** `go test ./...` → PASS. Commit `db: image profile provider`.

### Task 8: Generation job and model swap

**Files:**
- Create: `internal/imagegen/job.go`, `internal/imagegen/provider.go`, `internal/imagegen/job_test.go`

**Interfaces:**
- Consumes: `gpulock` (Task 1), `llmclient.UnloadModel/LoadModel` (Task 2), `BuildWorkflow`, `FlattenScene` (Tasks 4–5), clients (Task 6).
- Produces:
  - `type Provider interface { Generate(ctx context.Context, sc Scene, st Settings, progress func(done, total int)) (img []byte, seed int64, err error); Free(ctx context.Context) error; Interrupt(ctx context.Context) error }` with `NewComfyProvider(ensure func(context.Context) (baseURL string, err error), touch func())` (Generate = ensure, build, Submit, Wait, Fetch, DeleteHistory — DeleteHistory also on Fetch or Save failure; Interrupt targets the current prompt id) and `NewA1111Provider(p db.BackendProfile)` (flattened prompt through existing `GenerateImage`; Free = `UnloadCheckpoint`; Interrupt = `InterruptA1111`).
  - `type Request struct { SessionID int64; Scene Scene; Settings Settings; Provider Provider; ChatBaseURL, ChatModel string; UnloadChat bool; Save func(img []byte, seed int64) error }`.
  - `type Step string` constants `StepFreeingChat`, `StepStartingEngine`, `StepGenerating`, `StepSaving`, `StepDone`, `StepFailed`, `StepCancelled`.
  - `Start(req Request) error` (one job app-wide; `ErrBusy` when one runs or `gpulock.TryExclusive` fails), `Status() (Progress, bool)`, `Cancel() bool`.
  - `type Progress struct { SessionID int64; Step Step; Done, Total int; Err string }`.
- Order inside the job: take exclusive lock → `UnloadModel` (only if `UnloadChat`) → `Generate` → `Save` → always `Free` → always `LoadModel` in a goroutine (if `UnloadChat`) → release lock. Errors from unload are logged, not fatal; `Free` and reload run on success, error and cancel.
- `StepStartingEngine` is reported through the progress callback before `ensure` runs (Task 11 supplies `comfy.Sidecar.Ensure` and `Touch`). `Cancel` calls `Provider.Interrupt` and then follows the same free/reload path.

- [ ] **Step 1: Failing tests** with a fake provider and a fake router (`httptest`) recording calls: `TestJobOrderSuccess` (unload → generate → save → free → load), `TestJobFreesAndReloadsOnGenerateError` (Review Focus 1), `TestJobCancelInterruptsAndReloads`, `TestJobBusy` (second `Start` → `ErrBusy`), `TestJobSkipsUnloadForRemoteChat`, `TestJobReleasesLock` (`gpulock.ExclusiveHeld()` false after each case).
- [ ] **Step 2: Run** `go test ./internal/imagegen -run Job` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Commit `imagegen: generation job with chat and image model swap`.

### Task 9: Chat dialog: review, progress, cancel

**Files:**
- Modify: `internal/web/handlers_image.go`, `internal/web/chat.templ`, `cmd/aivalon/main.go` (routes), `web/static/aivalon.css` (only if needed, tokens only), i18n files
- Test: `internal/web/handlers_image_test.go`

**Interfaces:**
- Consumes: `DescribeScene` (Task 5), `imagegen.Start/Status/Cancel` (Task 8), `Provider` field (Task 7).
- Produces routes:
  - `POST /chat/{id}/images/scene` (Task 5)
  - `POST /chat/{id}/images` → reads the review form (background, shot, per-character appearance/clothing/action/position, or free-text prompt), resolves profile and settings (preset field wins when set, else catalogue values for that checkpoint; A1111 sampler names mapped to ComfyUI sampler/scheduler with fallback to the catalogue's), builds the `Save` closure (existing vault/plain save, message text = flattened scene + seed), starts the job, returns the progress fragment.
  - `GET /chat/{id}/images/progress` → fragment polled every 1 s with `hx-trigger="every 1s"`; on `StepDone` sends `HX-Redirect` to the chat.
  - `POST /chat/{id}/images/cancel`.
- Generate button disabled with note `chat.image_busy_reply` while a reply streams in the session, and `chat.image_busy_airena` while an AIrena run is active. Step labels: keys `image.step_describing`, `image.step_freeing_chat`, `image.step_starting`, `image.step_generating`, `image.step_saving` (en + fr). The dialog warns `image.vram_warning` when the chat profile is local but not the bundled llama.cpp.

- [ ] **Step 1: Failing tests** `TestGenerateStartsJobFromReviewForm`, `TestPresetFieldWinsCatalogueFillsBlanks`, `TestProgressRedirectsWhenDone`, `TestGenerateRefusedWhileReplyStreams`, `TestVaultedSaveFailureStillDeletesComfyOutput` (Review Focus 5: fake ComfyUI records `/history` delete even though `Save` returns an error), `TestDemoModeRefusesGenerate`.
- [ ] **Step 2: Run** `go test ./internal/web -run Image\|Generate\|Progress` → FAIL.
- [ ] **Step 3: Implement**; `templ generate`.
- [ ] **Step 4: Run** `go test ./...` → PASS. Commit `chat: image dialog with scene review and progress`.

### Task 10: ComfyUI installer

**Files:**
- Create: `internal/comfy/install.go`, `internal/comfy/state.go`, `internal/comfy/versions.go`, `internal/comfy/install_test.go`

**Interfaces:**
- Produces:
  - Uses `imagegen.GPUBackend` (Task 3).
  - `versions.go` constants: `UVVersion`, `ComfyTag`, `PythonVersion = "3.13"`, and torch index URLs per backend: nvidia `--extra-index-url https://download.pytorch.org/whl/cu130`; amd linux `--index-url https://download.pytorch.org/whl/rocm7.2`; amd windows `--index-url https://stable.repo.amd.com/rocm/whl-next/` (preview); intel `--index-url https://download.pytorch.org/whl/xpu`; cpu `--index-url https://download.pytorch.org/whl/cpu`. Builder pins `UVVersion` and `ComfyTag` to the latest releases at implementation time.
  - `type Runner interface { Run(ctx context.Context, dir string, env []string, name string, args ...string) error; Download(ctx context.Context, url, dest, sha256 string, progress func(done, total int64)) error; FreeBytes(path string) (uint64, error) }` with a real implementation (`exec.CommandContext`, resumable HTTP range download to `dest + ".part"`, rename on hash match).
  - `type Installer struct { Dir string; Backend imagegen.GPUBackend; Model imagegen.ImageModel; Runner Runner }`, `(i *Installer) Run(ctx context.Context, progress func(Step InstallStep)) error`.
  - Steps in order: `space`, `uv`, `python`, `comfyui`, `torch`, `requirements`, `model`, `smoke`. `state.json` records completed steps, versions, backend, installed model IDs; `Run` skips completed steps; `cache/` deleted after `smoke` succeeds.
  - `Remove(dir string) error` deletes `comfyui/` (refuses unless `state.json` exists inside).
  - Background job like AIrena: `StartInstall(i Installer) error`, `InstallStatus() (InstallProgress, bool)`.

- [ ] **Step 1: Failing tests** with a fake `Runner`: `TestInstallRunsStepsInOrder` (records `uv python install 3.13`, `uv venv --python 3.13`, torch with the nvidia index, `uv pip install -r ComfyUI/requirements.txt`), `TestInstallResumesAfterFailure` (fail at `torch`, rerun starts at `torch`; Review Focus 3), `TestPartFileNotInstalled` (`model.part` present → `model` step runs), `TestInstallRefusesLowDisk` (Review Focus 4: FreeBytes below plan total → error naming the GB needed, no Download call), `TestUVEnvStaysInsideDir` (every Run env has the four UV_* vars pointing under `Dir`), `TestRemoveRefusesWithoutState`.
- [ ] **Step 2: Run** `go test ./internal/comfy` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Commit `comfy: uv-based ComfyUI installer`.

### Task 11: ComfyUI sidecar

**Files:**
- Create: `internal/comfy/sidecar.go`, `internal/comfy/sidecar_test.go`
- Modify: `cmd/aivalon/main.go` (create, stop on exit), reuse `sidecarSysProcAttr`/`terminateGroup`/`killGroup` by moving them from `cmd/aivalon` into `internal/procgroup` (no behaviour change)

**Interfaces:**
- Produces: `comfy.NewSidecar(dir string, backend imagegen.GPUBackend) *Sidecar`; `(s *Sidecar) Ensure(ctx) (baseURL string, err error)` starts it if needed on a random free port (`net.Listen("tcp","127.0.0.1:0")`, close, pass the port), args `--listen 127.0.0.1 --port <p> --disable-auto-launch --output-directory output --temp-directory temp --user-directory user --disable-all-custom-nodes` + `--cpu` for cpu, logs to `comfyui.log`, waits up to 120 s for `/system_stats`; `(s *Sidecar) Touch()` resets the 10-minute idle timer; `(s *Sidecar) Stop()`.
- The ComfyUI provider (Task 8) calls `Ensure` and `Touch`.

- [ ] **Step 1: Failing tests** using a fake command (a Go test helper process serving `/system_stats`): `TestEnsureStartsAndReusesProcess`, `TestEnsureRandomPortLoopback` (port ≠ 8188, host 127.0.0.1), `TestIdleStopAfterTimeout` (idle duration injected as 50 ms), `TestEnsureFailsWhenProcessExits` (error mentions `comfyui.log`).
- [ ] **Step 2: Run** `go test ./internal/comfy -run Sidecar\|Ensure\|Idle` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./...` → PASS. Commit `comfy: on-demand sidecar with random port and idle stop`.

### Task 12: Settings → Image tab

**Files:**
- Create: `internal/web/handlers_image_install.go`, `internal/web/image_settings.templ`
- Modify: `internal/web/settings.templ` (new tab `image` before `image-presets`), `cmd/aivalon/main.go`, i18n files
- Test: `internal/web/handlers_image_install_test.go`

**Interfaces:**
- Consumes: `comfy.Installer`, `StartInstall`, `InstallStatus`, `Remove`, `DetectBackend` (Task 10); `imagegen.ModelsFor`, `TierFor` (Task 3).
- Produces routes: `GET /settings?tab=image`; `POST /settings/image/install` (backend + model from the form); `GET /settings/image/progress` (polled fragment); `POST /settings/image/models` (add a model, reuses the `model` step); `POST /settings/image/models/{id}/delete`; `POST /settings/image/remove` (confirmation dialog, `showModal()` pattern).
- Seeding: after an install or model add, create one image profile per installed model: name `"<model name> (local)"`, kind `image`, provider `comfyui`, `model` = checkpoint file, base URL left empty (the provider resolves it through the sidecar). Model delete removes its profile.
- The page shows the detected machine, the tier, the recommended model (with license), total download size, and the AMD-on-Windows "preview" note.

- [ ] **Step 1: Failing tests** `TestImageTabShowsRecommendedModelForTier` (fake specs 12 GB NVIDIA → medium default), `TestInstallSeedsOneProfilePerModel`, `TestDeleteModelRemovesProfile`, `TestImageTabFrenchFits` (fr labels present, no missing keys).
- [ ] **Step 2: Run** `go test ./internal/web -run ImageTab\|Install\|DeleteModel` → FAIL.
- [ ] **Step 3: Implement**; `templ generate`.
- [ ] **Step 4: Run** `go test ./...` → PASS. Commit `settings: install and manage image generation`.

### Task 13: Uninstall, docs, manual checks

**Files:**
- Modify: `cmd/aivalon/uninstall.go`, `cmd/aivalon/uninstall_test.go`, `PRODUCT.md`, `docs/DESIGN.md`, `CHANGELOG.md` (Unreleased), `web/static/llms.txt` (only if it lists features)

**Interfaces:**
- Consumes: install layout (Task 10).

- [ ] **Step 1: Failing tests** `TestUninstallRemovesComfyEngineKeepsModels` (`comfyui/ComfyUI`, `venv`, `uv`, `python` removed; `comfyui/models` kept), `TestUninstallAllRemovesComfyModels`, `TestUninstallNamesComfyOutsideFolder` (DB outside → output mentions the path, nothing removed there).
- [ ] **Step 2: Run** `go test ./cmd/aivalon -run Uninstall` → FAIL.
- [ ] **Step 3: Implement** in `planUninstall` (descend into `comfyui/` like the uploads route).
- [ ] **Step 4: Run** `go test ./...`, `go vet ./...`, `gofmt -l cmd internal` (empty), `templ generate` (0 updates) → all clean.
- [ ] **Step 5: Docs.** PRODUCT.md line "Image generation (A1111/Forge) is coded but disabled by default and unvalidated." becomes the ComfyUI reality; DESIGN.md gains a "ComfyUI sidecar" section (install layout, swap order, accepted exposure); CHANGELOG Unreleased lists the feature.
- [ ] **Step 6: Manual checks** (record results in the PR description): NVIDIA Linux 12 GB — install from scratch, kill AIvalon during `torch`, rerun resumes, generate a 2-character scene, chat reply right after works; Windows VM (dockurr `VERSION=11l`, CPU tier) — install and one generation via the OEM script pattern; Forge profile — same flow with progress.
- [ ] **Step 7: Commit** `image generation: uninstall, docs`.
