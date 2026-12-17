package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imageclient"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
	"github.com/Lord-ZuzurNC/AIvalon/internal/prompt"
)

// ImageGenForm is what the chat page's image UI needs: the kind="image"
// backend profiles for the "Generate image" dialog, and the saved
// presets for the session panel's picker (and the dialog's
// "using preset X" note).
type ImageGenForm struct {
	Profiles []db.BackendProfile
	Presets  []db.ImagePreset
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

// GenerateImage runs one txt2img call and appends the result to the
// session as an "image" message, using the session's chosen preset
// (sessions.image_preset_id) or defaultImageParams — only the prompt
// and backend come from the dialog. The message row is inserted first
// because its ID names the file (writeImageToDisk overwrites per entity
// ID); a failed save rolls the row back. Being a normal message row, it
// sorts like any other — whatever's posted next lands below it.
//
// Errors come back as a 200 fragment so htmx
// swaps them into the dialog; success redirects to the session.
func (h ChatHandlers) GenerateImage(w http.ResponseWriter, r *http.Request) {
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
	fail := func(err error) { render(w, r, imageGenerationError(err)) }
	if DemoMode {
		fail(errors.New("image generation is disabled in this demo build"))
		return
	}

	r.ParseForm()
	prompt := strings.TrimSpace(r.FormValue("prompt"))
	if r.PostForm.Has("background") {
		scene := imagegen.Scene{Background: r.PostForm.Get("background"), Shot: r.PostForm.Get("shot")}
		appearances, clothing := r.PostForm["appearance"], r.PostForm["clothing"]
		actions, positions := r.PostForm["action"], r.PostForm["position"]
		if len(appearances) == len(clothing) && len(appearances) == len(actions) && len(appearances) == len(positions) {
			for i, appearance := range appearances {
				if strings.TrimSpace(appearance) != "" {
					scene.Characters = append(scene.Characters, imagegen.Character{
						Appearance: appearance, Clothing: clothing[i], Action: actions[i], Position: positions[i],
					})
				}
			}
		}
		prompt = imagegen.FlattenScene(scene)
	}
	if prompt == "" {
		fail(errors.New("a prompt is required"))
		return
	}
	session, err := db.GetSession(h.DB, sessionID)
	if err != nil {
		fail(err)
		return
	}
	preset := defaultImageParams
	if session.ImagePresetID != 0 {
		// A vanished preset (deleted mid-flight) degrades to defaults
		// rather than failing the whole generation.
		if p, err := db.GetImagePreset(h.DB, session.ImagePresetID); err == nil {
			preset = p
		}
	}

	// A preset tied to a backend always wins over the dialog's manual
	// picker — the whole point of linking them (Lord's report:
	// "Realistic" must always mean Juggernaut, never a style/model
	// mismatch picked by hand) is that this decision shouldn't be
	// re-made every single generation once a preset has settled it.
	profileID := preset.BackendProfileID
	if profileID == 0 {
		profileID, _ = strconv.ParseInt(r.FormValue("backend_profile_id"), 10, 64)
	}
	profile, err := db.GetBackendProfile(h.DB, profileID)
	if err != nil || profile.Kind != "image" {
		fail(errors.New(i18n.T(r.Context(), "chat.image_model_invalid")))
		return
	}
	params := imageclient.GenerationParams{
		Prompt: prompt, NegativePrompt: preset.NegativePrompt, Steps: preset.Steps, CFGScale: preset.CFGScale,
		Width: preset.Width, Height: preset.Height, SamplerName: preset.SamplerName, Seed: preset.Seed,
	}
	if preset.StyleSuffix != "" {
		params.Prompt += ", " + preset.StyleSuffix
	}

	result, err := imageclient.GenerateImage(r.Context(), profile, params)
	if err != nil {
		fail(err)
		return
	}

	content := fmt.Sprintf("%s\n(seed %d)", params.Prompt, result.Seed)
	msgID, err := db.CreateMessage(h.DB, db.ChatMessage{SessionID: sessionID, Role: "image", Content: content})
	if err != nil {
		fail(err)
		return
	}
	// A vaulted session's generated image is encrypted at rest — Lord:
	// "si on va dans static/uploads on voit tout, il n'y a pas trop
	// d'intérêt d'avoir un vault". Needs the decrypt key this browser's
	// unlock token is holding (see VaultGate.EncKey); Setup's PIN-change
	// path grants an unlock without one (see handlers_vault.go), so
	// that's a real failure mode here, not just a theoretical one —
	// surfaced with a message that says what to do about it, not a
	// generic 500.
	var path string
	if session.IsVaulted {
		encKey, ok := h.Gate.EncKey(r)
		if !ok {
			_ = db.DeleteMessage(h.DB, msgID)
			fail(errors.New("can't encrypt this for the vault right now — close the vault and unlock it again (just setting the PIN doesn't hand over the encryption key), then retry"))
			return
		}
		path, err = saveVaultImageBytes(encKey, result.Image, "generated", msgID)
	} else {
		path, err = saveImageBytes(result.Image, "generated", msgID)
	}
	if err == nil {
		err = db.SetMessageImagePath(h.DB, msgID, path)
	}
	if err != nil {
		_ = db.DeleteMessage(h.DB, msgID)
		fail(fmt.Errorf("saving generated image: %w", err))
		return
	}

	// Free the checkpoint from VRAM now that the image is saved —
	// best-effort, never blocks the redirect on it. Fixes Lord's
	// report: Forge used to keep the checkpoint loaded indefinitely
	// after a generation, leaving llama.cpp no room and OOMing on the
	// next chat message.
	if unloadErr := imageclient.UnloadCheckpoint(r.Context(), profile); unloadErr != nil {
		log.Printf("session %d: couldn't unload the image backend's checkpoint after generating: %v", sessionID, unloadErr)
	}

	dest := chatURL(sessionID, session.IsVaulted)
	if r.Header.Get("HX-Request") == "" {
		http.Redirect(w, r, dest, http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Redirect", dest)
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
	characters, err := db.ListCharacterCardsForSession(h.DB, sessionID)
	if err != nil {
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
		if scene, err := imagegen.ParseScene(reply); err == nil {
			render(w, r, imageSceneReview(&scene, "", ""))
			return
		}
	}
	render(w, r, imageSceneReview(nil, reply, ""))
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
Describe the setting and lighting in background and the framing in shot. Include only characters present in the scene. Use their cards to describe visible features such as age, build, and hair in appearance, and use the recent conversation for clothing and action. If looks are unspecified, supply brief plausible details. Use character names only in the name field. Position must be left, center, or right. Use an empty characters array if nobody is present. Favor a wide establishing shot unless the scene is clearly focused on one character.`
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
