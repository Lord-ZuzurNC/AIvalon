package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/airena"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
	"github.com/Lord-ZuzurNC/AIvalon/internal/prompt"
)

// ImageGenForm is what the chat page's image UI needs: the kind="image"
// backend profiles for the "Generate image" dialog, and the saved
// presets for the session panel's picker (and the dialog's
// "using preset X" note).
type ImageGenForm struct {
	Profiles    []db.BackendProfile
	Presets     []db.ImagePreset
	BusyKey     string
	VRAMWarning bool
	Progress    imagegen.Progress
}

// activePreset is the session's chosen preset, or the zero value when
// none is chosen (or it no longer exists — GenerateImage falls back to
// defaults in both cases).
func (f ImageGenForm) activePreset(presetID int64) db.ImagePreset {
	for _, p := range f.Presets {
		if p.ID == presetID {
			return p
		}
	}
	return db.ImagePreset{}
}

// defaultImageParams is what a session with no preset chosen generates
// with — A1111's own txt2img defaults.
var defaultImageParams = db.ImagePreset{Steps: 20, CFGScale: 7, Width: 512, Height: 512, SamplerName: "Euler a", Seed: -1}

// DemoMode disables image generation for trial builds (AIVALON_DEMO=1).
var DemoMode bool

func (h ChatHandlers) imageGenForm() (ImageGenForm, error) {
	var f ImageGenForm
	profiles, err := db.ListBackendProfiles(h.DB)
	if err != nil {
		return f, err
	}
	f.Profiles = imageProfiles(profiles)
	f.Presets, err = db.ListImagePresets(h.DB)
	return f, err
}

// GenerateImage starts a background job using the reviewed scene or a free-text prompt.
func (h ChatHandlers) GenerateImage(w http.ResponseWriter, r *http.Request) {
	session, ok := h.imageSession(w, r)
	if !ok {
		return
	}
	fail := func(key string) { render(w, r, imageGenerationError(key, "")) }
	if DemoMode {
		fail("image.demo_disabled")
		return
	}
	if key := h.imageBusyKey(session.ID); key != "" {
		fail(key)
		return
	}

	if err := r.ParseForm(); err != nil {
		render(w, r, imageGenerationError("chat.image_generation_failed", err.Error()))
		return
	}
	scene := sceneFromReview(r.PostForm)
	description := imagegen.FlattenScene(scene)
	if description == "" {
		fail("image.prompt_required")
		return
	}

	// A preset linked to a backend takes precedence over the dialog's picker.
	preset, _ := db.GetImagePreset(h.DB, session.ImagePresetID)
	profileID := preset.BackendProfileID
	if profileID == 0 {
		profileID, _ = strconv.ParseInt(r.PostForm.Get("backend_profile_id"), 10, 64)
	}
	profile, err := db.GetBackendProfile(h.DB, profileID)
	if err != nil || profile.Kind != "image" || (profile.Provider == "comfyui" && h.Comfy == nil) {
		fail("chat.image_model_invalid")
		return
	}
	var models []imagegen.ImageModel
	if profile.Model != "" {
		models, _ = imagegen.LoadImageCatalogue("web/static/models/image-catalogue.json")
	}
	settings := resolveImageSettings(profile, preset, models)
	chatProfile, _ := db.GetBackendProfile(h.DB, session.BackendProfileID)
	req := imagegen.Request{
		SessionID: session.ID, Scene: scene, Settings: settings, Provider: h.newImageProvider(profile),
	}
	if db.IsBundledLlama(chatProfile) {
		req.UnloadChat, req.ChatBaseURL, req.ChatModel = true, chatProfile.BaseURL, chatProfile.Model
	}
	req.Save = func(img []byte, seed int64) error {
		sessionVaultMoveMu.Lock()
		defer sessionVaultMoveMu.Unlock()
		current, err := db.GetSession(h.DB, h.textKey(r), session.ID)
		if err != nil {
			return err
		}
		if current.IsVaulted != session.IsVaulted {
			return errors.New(i18n.T(r.Context(), "image.vault_status_changed"))
		}
		if current.IsVaulted && h.textKey(r) == nil {
			return errors.New(i18n.T(r.Context(), "image.vault_key_required"))
		}
		msgID, err := db.CreateMessage(h.DB, h.textKey(r), db.ChatMessage{
			SessionID: session.ID, Role: "image", Content: fmt.Sprintf("%s\n(seed %d)", description, seed),
		})
		if err != nil {
			return err
		}
		var path string
		dir := filepath.Join("web", "static", "uploads", "generated")
		if current.IsVaulted {
			dir = filepath.Join("web", "static", "uploads", "vault", "generated")
			if encKey, ok := h.Gate.EncKey(r); ok {
				path, err = saveVaultImageBytes(encKey, img, "generated", msgID)
			} else {
				err = errors.New(i18n.T(r.Context(), "image.vault_key_required"))
			}
		} else {
			path, err = saveImageBytes(img, "generated", msgID)
		}
		if err == nil {
			err = db.SetMessageImagePath(h.DB, msgID, path)
		}
		if err != nil {
			removeExistingUploads(dir, msgID)
			return fmt.Errorf("saving generated image: %w", errors.Join(err, db.DeleteMessage(h.DB, msgID)))
		}
		return nil
	}
	if err := imagegen.Start(req); err != nil {
		fail("image.busy")
		return
	}
	progress := imagegen.Progress{SessionID: session.ID, Step: imagegen.StepStartingEngine}
	if req.UnloadChat {
		progress.Step = imagegen.StepFreeingChat
	}
	render(w, r, imageJobProgress(progress))
}

func sceneFromReview(form url.Values) imagegen.Scene {
	if !form.Has("background") {
		return imagegen.Scene{Background: form.Get("prompt")}
	}
	scene := imagegen.Scene{Background: form.Get("background"), Shot: form.Get("shot")}
	appearances, clothing, actions, positions := form["appearance"], form["clothing"], form["action"], form["position"]
	if len(appearances) != len(clothing) || len(appearances) != len(actions) || len(appearances) != len(positions) {
		return scene
	}
	for i, appearance := range appearances {
		if strings.TrimSpace(appearance) == "" {
			continue
		}
		position := positions[i]
		if position != "left" && position != "right" {
			position = "center"
		}
		scene.Characters = append(scene.Characters, imagegen.Character{
			Appearance: appearance, Clothing: clothing[i], Action: actions[i], Position: position,
		})
	}
	return scene
}

func (h ChatHandlers) newImageProvider(profile db.BackendProfile) imagegen.Provider {
	if profile.Provider != "comfyui" {
		return imagegen.NewA1111Provider(profile)
	}
	return imagegen.NewComfyProviderWithOutputCleanup(h.Comfy.Ensure, h.Comfy.Touch, h.Comfy.RemoveOutput, h.Comfy.SweepOutputs)
}

func resolveImageSettings(profile db.BackendProfile, preset db.ImagePreset, models []imagegen.ImageModel) imagegen.Settings {
	st := imagegen.Settings{
		Checkpoint: profile.Model, Steps: defaultImageParams.Steps, CFG: defaultImageParams.CFGScale,
		Width: defaultImageParams.Width, Height: defaultImageParams.Height,
		Sampler: defaultImageParams.SamplerName, Seed: defaultImageParams.Seed,
	}
	comfy := profile.Provider == "comfyui"
	if comfy {
		st.Sampler, st.Scheduler = "euler_ancestral", "normal"
	}
	// Some catalogue checkpoints have different defaults for different tiers.
	index := slices.IndexFunc(models, func(m imagegen.ImageModel) bool { return m.File == profile.Model })
	if index >= 0 {
		model := models[index]
		if slices.ContainsFunc(models[index+1:], func(m imagegen.ImageModel) bool { return m.File == profile.Model }) {
			specs := machine.Detect()
			tier := imagegen.TierFor(specs, imagegen.DetectBackend(specs))
			for _, candidate := range models {
				if candidate.File == model.File && slices.Contains(candidate.Tiers, tier) {
					model = candidate
					break
				}
			}
		}
		st.Family, st.NegativePrompt = model.Family, model.NegativePrompt
		st.Steps, st.CFG, st.Width, st.Height = model.Steps, model.CFG, model.Width, model.Height
		if comfy {
			st.Sampler, st.Scheduler = model.Sampler, model.Scheduler
		} else {
			switch model.Sampler {
			case "euler":
				st.Sampler = "Euler"
			case "dpmpp_2m":
				st.Sampler = "DPM++ 2M"
				if model.Scheduler == "karras" {
					st.Sampler += " Karras"
				}
			}
		}
	}
	st.StyleSuffix = preset.StyleSuffix
	if preset.Steps > 0 {
		st.Steps = preset.Steps
	}
	if preset.CFGScale > 0 {
		st.CFG = preset.CFGScale
	}
	if preset.Width > 0 {
		st.Width = preset.Width
	}
	if preset.Height > 0 {
		st.Height = preset.Height
	}
	if preset.ID != 0 {
		st.Seed = preset.Seed // Zero is a valid fixed seed.
	}
	if strings.TrimSpace(preset.NegativePrompt) != "" {
		st.NegativePrompt = preset.NegativePrompt
	}
	if name := strings.TrimSpace(preset.SamplerName); name != "" {
		if !comfy {
			st.Sampler = name
		} else if pair, ok := comfySamplers[strings.ToLower(name)]; ok {
			st.Sampler, st.Scheduler = pair[0], pair[1]
		}
	}
	return st
}

var comfySamplers = map[string][2]string{
	"euler a":             {"euler_ancestral", "normal"},
	"euler":               {"euler", "normal"},
	"dpm++ 2m":            {"dpmpp_2m", "normal"},
	"dpm++ 2m karras":     {"dpmpp_2m", "karras"},
	"dpm++ sde karras":    {"dpmpp_sde", "karras"},
	"dpm++ 2m sde karras": {"dpmpp_2m_sde", "karras"},
	"ddim":                {"ddim", "ddim_uniform"},
	"unipc":               {"uni_pc", "normal"},
}

func (h ChatHandlers) imageBusyKey(id int64) string {
	if h.activeReplies != nil {
		if _, running := h.activeReplies.Load(id); running {
			return "chat.image_busy_reply"
		}
	}
	if current, _ := airena.Queue(); current.ID != 0 {
		return "chat.image_busy_airena"
	}
	return ""
}

func imageVRAMWarning(profile db.BackendProfile) bool {
	if db.IsBundledLlama(profile) {
		return false
	}
	u, err := url.Parse(profile.BaseURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func (h ChatHandlers) imageSession(w http.ResponseWriter, r *http.Request) (db.Session, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return db.Session{}, false
	}
	session, err := db.GetSession(h.DB, h.textKey(r), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return db.Session{}, false
	}
	if session.IsVaulted && !h.Gate.Unlocked(r) {
		http.Error(w, "locked", http.StatusForbidden)
		return db.Session{}, false
	}
	return session, true
}

func (h ChatHandlers) ImageProgress(w http.ResponseWriter, r *http.Request) {
	session, ok := h.imageSession(w, r)
	if ok {
		h.renderImageProgress(w, r, session)
	}
}

func (h ChatHandlers) CancelImage(w http.ResponseWriter, r *http.Request) {
	session, ok := h.imageSession(w, r)
	if ok {
		if !DemoMode {
			imagegen.CancelSession(session.ID)
		}
		h.renderImageProgress(w, r, session)
	}
}

func (h ChatHandlers) renderImageProgress(w http.ResponseWriter, r *http.Request, session db.Session) {
	w.Header().Set("Cache-Control", "no-store")
	progress, _ := imagegen.Status()
	if DemoMode || progress.SessionID != session.ID {
		render(w, r, imageJobProgress(imagegen.Progress{}))
		return
	}
	if progress.Step == imagegen.StepDone {
		w.Header().Set("HX-Redirect", chatURL(session.ID, session.IsVaulted))
		return
	}
	render(w, r, imageJobProgress(progress))
}

// SetImagePreset is the session panel's preset picker — same plain
// POST-then-redirect shape as SetBackground. image_preset_id 0 (or
// empty) clears it back to defaultImageParams.
func (h ChatHandlers) SetImagePreset(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if blocked, err := h.vaultBlocks(r, id); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	} else if blocked {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	r.ParseForm()
	presetID, _ := strconv.ParseInt(r.FormValue("image_preset_id"), 10, 64)
	if presetID != 0 {
		if _, err := db.GetImagePreset(h.DB, presetID); err != nil {
			http.Error(w, "no such image preset", http.StatusBadRequest)
			return
		}
	}
	if err := db.SetSessionImagePreset(h.DB, id, presetID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, h.sessionURL(id), http.StatusSeeOther)
}

const describeSceneTimeout = 60 * time.Second

// DescribeScene asks the session's chat model for a scene to review.
func (h ChatHandlers) DescribeScene(w http.ResponseWriter, r *http.Request) {
	sessionID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if blocked, err := h.vaultBlocks(r, sessionID); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	} else if blocked {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	fail := func(msg string) { render(w, r, imageSceneReview(nil, "", msg)) }
	if DemoMode {
		fail(i18n.T(ctx, "chat.scene_demo_disabled"))
		return
	}

	session, messages, err := h.loadSession(r)
	if err != nil {
		fail(err.Error())
		return
	}
	profile, err := db.GetBackendProfile(h.DB, session.BackendProfileID)
	if err != nil || profile.Kind != "llm" {
		fail(i18n.T(ctx, "chat.scene_no_model"))
		return
	}
	characters, err := db.ListCharacterCardsForSession(h.DB, h.textKey(r), sessionID)
	if errors.Is(err, db.ErrVaultKeyRequired) || errors.Is(err, db.ErrVaultKeyMismatch) {
		fail(i18n.T(ctx, "vault.text_key_required"))
		return
	} else if err != nil {
		fail(err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(ctx, describeSceneTimeout)
	defer cancel()
	instruction := buildSceneInstruction(h.resolvePersona(session), characters, messages)
	var reply string
	for range 2 {
		reply, err = askScene(ctx, profile, instruction)
		if err != nil {
			fail(i18n.T(ctx, "chat.scene_failed", "error", err.Error()))
			return
		}
		if scene, ok := usableScene(reply); ok {
			render(w, r, imageSceneReview(&scene, "", ""))
			return
		}
	}
	// A refusal or malformed reply is never offered as a prompt; the user writes one.
	fail(i18n.T(ctx, "chat.scene_unusable"))
}

// usableScene accepts only a parsed scene that describes something.
func usableScene(reply string) (imagegen.Scene, bool) {
	scene, err := imagegen.ParseScene(reply)
	if err != nil || strings.TrimSpace(scene.Background) == "" && len(scene.Characters) == 0 {
		return imagegen.Scene{}, false
	}
	return scene, true
}

func askScene(ctx context.Context, profile db.BackendProfile, instruction []llmclient.Message) (string, error) {
	if db.IsBundledLlama(profile) {
		release, err := gpulock.Shared(ctx)
		if err != nil {
			return "", err
		}
		defer release()
	}
	var out strings.Builder
	err := llmclient.StreamChat(ctx, profile, instruction, func(token string) { out.WriteString(token) })
	return out.String(), err
}

func buildSceneInstruction(persona db.Persona, characters []db.CharacterCard, messages []db.ChatMessage) []llmclient.Message {
	const system = `Describe the current scene for an image generator. Reply with only one JSON object in this shape:
{"background":"","shot":"","characters":[{"name":"","appearance":"","clothing":"","action":"","position":""}]}
Write every value in English as short comma-separated visual phrases, not sentences or dialogue.
background: the setting, time of day, and one consistent light source and mood shared by everyone.
shot: a precise camera framing such as wide shot, full body, medium shot, or close-up, plus the camera angle. Favor a wide or full-body shot when several characters are present, and a closer shot only when the scene centers on one character.
characters: only characters physically present now. appearance: visible features from their cards such as age, build, hair, and eyes; if unspecified, supply brief plausible details. clothing: what they wear now per the conversation. action: pose, gesture, gaze direction, and expression, naming whom or what they look at or touch so interactions read clearly.
position: left, center, or right; give each character a different position when possible, matching where they stand relative to each other.
Use character names only in the name field. Use an empty characters array if nobody is present.
For intimate scenes, describe only consenting adults in neutral, non-graphic terms and do not add nudity the conversation does not establish. If you will not describe the scene, reply with {} only.`
	start, count := len(messages), 0
	for start > 0 && count < 6 {
		start--
		if messages[start].Role != "image" {
			count++
		}
	}
	var scene strings.Builder
	scene.WriteString(prompt.RenderCharactersBlock(characters, persona.Name))
	if count > 0 {
		scene.WriteString("\n\nRecent conversation:")
		for _, m := range messages[start:] {
			if m.Role != "image" {
				fmt.Fprintf(&scene, "\n%s", prompt.NamePrefixed(m, characters))
			}
		}
	}
	scene.WriteString("\n\nDescribe the scene as JSON now.")
	return []llmclient.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: scene.String()},
	}
}

func imageJobRunning(step imagegen.Step) bool {
	return imageStepKey(step) != ""
}

func imageStepKey(step imagegen.Step) string {
	switch step {
	case imagegen.StepFreeingChat:
		return "image.step_freeing_chat"
	case imagegen.StepStartingEngine:
		return "image.step_starting"
	case imagegen.StepGenerating:
		return "image.step_generating"
	case imagegen.StepSaving:
		return "image.step_saving"
	default:
		return ""
	}
}
