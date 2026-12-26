package web

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/comfy"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imageclient"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

const tinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="

// stubImageBackend serves backend HTTP requests without opening a listening socket.
func stubImageBackend(t *testing.T, host string, handler http.HandlerFunc) string {
	t.Helper()
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = replyTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != host {
			return original.RoundTrip(r)
		}
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Result(), nil
	})
	return "http://" + host
}

func mockA1111(t *testing.T, host, imageB64 string) (string, func() imageclient.GenerationParams) {
	t.Helper()
	var (
		mu   sync.Mutex
		last imageclient.GenerationParams
	)
	baseURL := stubImageBackend(t, host, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sdapi/v1/unload-checkpoint":
			json.NewEncoder(w).Encode(map[string]any{})
		case "/sdapi/v1/txt2img":
			var got imageclient.GenerationParams
			json.NewDecoder(r.Body).Decode(&got)
			mu.Lock()
			last = got
			mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"images": []string{imageB64}, "info": `{"seed":4242}`})
		default:
			http.NotFound(w, r)
		}
	})
	return baseURL, func() imageclient.GenerationParams {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

// imageForm is everything the Generate dialog still posts.
func imageForm(profileID int64) url.Values {
	return url.Values{"backend_profile_id": {fmt.Sprint(profileID)}, "prompt": {"a castle on a hill"}}
}

func postForm(h http.HandlerFunc, sessionID int64, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/x", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.SetPathValue("id", fmt.Sprint(sessionID))
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func TestGenerateImageEndToEnd(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir()) // uploads land under ./web/static/uploads
	srv, _ := mockA1111(t, "forge.test", tinyPNGBase64)
	profileID, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "sd", Kind: "image", BaseURL: srv})
	if err != nil {
		t.Fatal(err)
	}
	h := ChatHandlers{DB: f.db}

	w := generateAndPollImage(t, h, f.session, imageForm(profileID))
	if got := w.Header().Get("HX-Redirect"); got != fmt.Sprintf("/chat/%d", f.session) {
		t.Fatalf("HX-Redirect = %q, body: %s", got, w.Body.String())
	}

	messages, err := db.ListMessages(f.db, nil, f.session)
	if err != nil {
		t.Fatal(err)
	}
	img := messages[len(messages)-1]
	if img.Role != "image" || img.ImagePath == "" {
		t.Fatalf("last message = %+v, want an image message with image_path", img)
	}
	if !strings.HasPrefix(img.ImagePath, fmt.Sprintf("uploads/generated/%d.png?v=", img.ID)) {
		t.Fatalf("image_path = %q, want saveImageBytes' uploads/generated/<msgID>.png?v=…", img.ImagePath)
	}
	if !strings.HasPrefix(img.Content, "a castle on a hill\n") || !strings.Contains(img.Content, "seed 4242") {
		t.Fatalf("content = %q, want the bare prompt (no preset → no suffix) and the backend's seed", img.Content)
	}
	onDisk, err := os.ReadFile(filepath.Join("web", "static", "uploads", "generated", fmt.Sprintf("%d.png", img.ID)))
	if err != nil {
		t.Fatalf("generated file not on disk: %v", err)
	}
	want, _ := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if !bytes.Equal(onDisk, want) {
		t.Fatal("file on disk differs from the backend's image")
	}

	// The next ordinary message lands after the image.
	postForm(h.PostMessage, f.session, url.Values{"content": {"what a view"}})
	messages, _ = db.ListMessages(f.db, nil, f.session)
	n := len(messages)
	if messages[n-2].ID != img.ID || messages[n-1].Role != "user" || messages[n-1].Content != "what a view" {
		t.Fatalf("order wrong — want …, image, user; got %+v", messages[n-2:])
	}

	// The page renders it inline and in the Gallery tab.
	r := httptest.NewRequest("GET", "/x", nil)
	r.SetPathValue("id", fmt.Sprint(f.session))
	page := httptest.NewRecorder()
	h.Show(page, r)
	src := `src="/static/` + img.ImagePath
	if c := strings.Count(page.Body.String(), src); c != 2 {
		t.Fatalf("image src rendered %d times, want 2 (message + gallery)", c)
	}
	if !strings.Contains(page.Body.String(), " download ") && !strings.Contains(page.Body.String(), " download>") {
		t.Fatal("gallery has no download link")
	}

	// And it never reaches the LLM prompt.
	chatMessages, _, _ := buildNarratorMessages("sys", db.DefaultPersona, nil, "", "", db.GameState{}, messages, 0, "en")
	for _, m := range chatMessages {
		if strings.Contains(m.Content, "a castle on a hill") {
			t.Fatalf("image message leaked into the LLM history: %+v", m)
		}
	}
}

func TestGenerateImageRejectsNonImageBytes(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	srv, _ := mockA1111(t, "forge.test", base64.StdEncoding.EncodeToString([]byte("<html>definitely not a png</html>")))
	profileID, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "sd", Kind: "image", BaseURL: srv})
	before := f.count(t, `SELECT COUNT(*) FROM messages WHERE session_id = ?`, f.session)

	w := generateAndPollImage(t, ChatHandlers{DB: f.db}, f.session, imageForm(profileID))
	if w.Header().Get("HX-Redirect") != "" || !strings.Contains(w.Body.String(), "unsupported image type") {
		t.Fatalf("want writeImageToDisk's sniffing rejection; got redirect %q body %s", w.Header().Get("HX-Redirect"), w.Body.String())
	}
	if after := f.count(t, `SELECT COUNT(*) FROM messages WHERE session_id = ?`, f.session); after != before {
		t.Fatalf("message row left behind after failed save: %d → %d", before, after)
	}
	if entries, _ := os.ReadDir(filepath.Join("web", "static", "uploads", "generated")); len(entries) != 0 {
		t.Fatalf("files written despite rejection: %v", entries)
	}
}

func TestGenerateImageRefusesNonImageProfile(t *testing.T) {
	f := newFixture(t)
	llm, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "chat", Kind: "llm", BaseURL: "http://127.0.0.1:1"})
	w := postForm(ChatHandlers{DB: f.db}.GenerateImage, f.session, imageForm(llm))
	if !strings.Contains(w.Body.String(), "Choose an image generation model.") {
		t.Fatalf("body: %s", w.Body.String())
	}
}

// presetByName finds a preset (case-insensitively) or returns ok=false.
func presetByName(t *testing.T, f fixture, name string) (db.ImagePreset, bool) {
	t.Helper()
	presets, err := db.ListImagePresets(f.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range presets {
		if strings.EqualFold(p.Name, name) {
			return p, true
		}
	}
	return db.ImagePreset{}, false
}

func presetForm(name string, steps int) url.Values {
	return url.Values{
		"name": {name}, "style_suffix": {"ink wash"}, "negative_prompt": {"color"},
		"steps": {fmt.Sprint(steps)}, "cfg_scale": {"6.5"}, "width": {"640"}, "height": {"832"},
		"sampler_name": {"DDIM"}, "seed": {"77"},
	}
}

func TestSettingsImagePresetCRUD(t *testing.T) {
	f := newFixture(t)
	h := SettingsHandlers{DB: f.db}

	// Create.
	w := postForm(h.ImagePresetCreate, 0, presetForm("Sumi-e", 33))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	p, ok := presetByName(t, f, "Sumi-e")
	want := db.ImagePreset{ID: p.ID, Name: "Sumi-e", StyleSuffix: "ink wash", NegativePrompt: "color", Steps: 33, CFGScale: 6.5, Width: 640, Height: 832, SamplerName: "DDIM", Seed: 77}
	if !ok || p != want {
		t.Fatalf("created = %+v, want %+v", p, want)
	}

	// Settings lists it, and the edit URL opens the form in edit mode.
	r := httptest.NewRequest("GET", "/settings", nil)
	page := httptest.NewRecorder()
	h.List(page, r)
	if !strings.Contains(page.Body.String(), fmt.Sprintf(`href="/settings/image-presets/%d/edit"`, p.ID)) {
		t.Fatal("Settings page doesn't list the new preset")
	}
	r = httptest.NewRequest("GET", "/x", nil)
	r.SetPathValue("id", fmt.Sprint(p.ID))
	page = httptest.NewRecorder()
	h.ImagePresetEditForm(page, r)
	body := page.Body.String()
	if !strings.Contains(body, fmt.Sprintf(`action="/settings/image-presets/%d"`, p.ID)) || !strings.Contains(body, `value="ink wash"`) || !strings.Contains(body, `id="image-preset-modal" open`) {
		t.Fatalf("edit form not rendered open in edit mode with the preset's values")
	}

	// Update.
	w = postForm(h.ImagePresetUpdate, p.ID, presetForm("Sumi-e v2", 44))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("update: %d %s", w.Code, w.Body.String())
	}
	if got, err := db.GetImagePreset(f.db, p.ID); err != nil || got.Name != "Sumi-e v2" || got.Steps != 44 {
		t.Fatalf("after update: %+v %v", got, err)
	}

	// Same-name collision (case-insensitive, against a seeded preset):
	// visible error, submitted values kept, nothing written.
	cyber, _ := presetByName(t, f, "Cyberpunk")
	for name, post := range map[string]func() *httptest.ResponseRecorder{
		"create": func() *httptest.ResponseRecorder {
			return postForm(h.ImagePresetCreate, 0, presetForm("cyberpunk", 99))
		},
		"update": func() *httptest.ResponseRecorder {
			return postForm(h.ImagePresetUpdate, p.ID, presetForm("CYBERPUNK", 99))
		},
	} {
		w = post()
		body := w.Body.String()
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(body, `class="danger-text"`) || !strings.Contains(body, "already exists") || !strings.Contains(body, `value="99"`) {
			t.Fatalf("%s collision: code %d, want 422 + visible error + submitted values", name, w.Code)
		}
	}
	if got, _ := db.GetImagePreset(f.db, cyber.ID); got != cyber {
		t.Fatalf("collision clobbered the existing preset: %+v → %+v", cyber, got)
	}
	if got, _ := db.GetImagePreset(f.db, p.ID); got.Name != "Sumi-e v2" || got.Steps != 44 {
		t.Fatalf("rejected update still wrote: %+v", got)
	}

	// Out-of-range field: refused the same visible way.
	bad := presetForm("Huge", 20)
	bad.Set("width", "4096")
	if w = postForm(h.ImagePresetCreate, 0, bad); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "width must be") {
		t.Fatalf("bad width: %d", w.Code)
	}
	if _, ok := presetByName(t, f, "Huge"); ok {
		t.Fatal("invalid preset was saved")
	}

	// Delete.
	if w = postForm(h.ImagePresetDelete, p.ID, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", w.Code)
	}
	if _, err := db.GetImagePreset(f.db, p.ID); err == nil {
		t.Fatal("preset still there after delete")
	}
}

func TestGenerateImageUsesSessionPreset(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	srv, received := mockA1111(t, "forge.test", tinyPNGBase64)
	profileID, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "sd", Kind: "image", BaseURL: srv})
	chat := ChatHandlers{DB: f.db}
	generate := func(step string) imageclient.GenerationParams {
		t.Helper()
		if w := generateAndPollImage(t, chat, f.session, imageForm(profileID)); w.Header().Get("HX-Redirect") == "" {
			t.Fatalf("%s: generation failed: %s", step, w.Body.String())
		}
		return received()
	}
	presetCol := func() sql.NullInt64 {
		t.Helper()
		var v sql.NullInt64
		if err := f.db.QueryRow(`SELECT image_preset_id FROM sessions WHERE id = ?`, f.session).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	defaults := imageclient.GenerationParams{Prompt: "a castle on a hill", Steps: 20, CFGScale: 7, Width: 512, Height: 512, SamplerName: "Euler a", Seed: -1}

	// No preset chosen → defaultImageParams.
	if got := generate("no preset"); got != defaults {
		t.Fatalf("no preset: backend got %+v, want %+v", got, defaults)
	}

	// Pick one through the session panel's handler → persisted.
	preset := db.ImagePreset{Name: "Noir", StyleSuffix: "film noir, black and white", NegativePrompt: "color", Steps: 41, CFGScale: 5.5, Width: 768, Height: 1024, SamplerName: "DDIM", Seed: 1234}
	preset.ID, _ = db.CreateImagePreset(f.db, preset)
	if w := postForm(chat.SetImagePreset, f.session, url.Values{"image_preset_id": {fmt.Sprint(preset.ID)}}); w.Code != http.StatusSeeOther {
		t.Fatalf("SetImagePreset: %d %s", w.Code, w.Body.String())
	}
	if v := presetCol(); !v.Valid || v.Int64 != preset.ID {
		t.Fatalf("sessions.image_preset_id = %+v, want %d", v, preset.ID)
	}

	// The panel shows it selected; the dialog names it.
	r := httptest.NewRequest("GET", "/x", nil)
	r.SetPathValue("id", fmt.Sprint(f.session))
	page := httptest.NewRecorder()
	chat.Show(page, r)
	if !strings.Contains(page.Body.String(), fmt.Sprintf(`<option value="%d" selected>Noir</option>`, preset.ID)) || !strings.Contains(page.Body.String(), "The “Noir” preset") {
		t.Fatal("chat page doesn't show Noir as the session's selected/active preset")
	}

	// Generation uses exactly the preset's fields.
	want := imageclient.GenerationParams{Prompt: "a castle on a hill, film noir, black and white", NegativePrompt: "color", Steps: 41, CFGScale: 5.5, Width: 768, Height: 1024, SamplerName: "DDIM", Seed: 1234}
	if got := generate("with preset"); got != want {
		t.Fatalf("with preset: backend got %+v, want %+v", got, want)
	}

	// An unknown preset ID is refused, leaving the choice alone.
	if w := postForm(chat.SetImagePreset, f.session, url.Values{"image_preset_id": {"999999"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown preset: %d", w.Code)
	}
	if v := presetCol(); v.Int64 != preset.ID {
		t.Fatalf("refused pick changed the row: %+v", v)
	}

	// Deleting the active preset in Settings → NULL, and the next
	// generation quietly uses defaults.
	if w := postForm(SettingsHandlers{DB: f.db}.ImagePresetDelete, preset.ID, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("delete: %d", w.Code)
	}
	if v := presetCol(); v.Valid {
		t.Fatalf("image_preset_id = %d after preset delete, want NULL", v.Int64)
	}
	if got := generate("after delete"); got != defaults {
		t.Fatalf("after delete: backend got %+v, want %+v", got, defaults)
	}

	// Picking "(Default)" stores NULL, not 0.
	other, _ := db.CreateImagePreset(f.db, db.ImagePreset{Name: "Other", Steps: 20, CFGScale: 7, Width: 512, Height: 512, SamplerName: "Euler a", Seed: -1})
	db.SetSessionImagePreset(f.db, f.session, other)
	postForm(chat.SetImagePreset, f.session, url.Values{"image_preset_id": {"0"}})
	if v := presetCol(); v.Valid {
		t.Fatalf("(Default) stored %d, want NULL", v.Int64)
	}
}

// mockLLM supplies a streamed reply and records the last request and call count.
func mockLLM(t *testing.T, reply string) (string, func() ([]llmclient.Message, int)) {
	t.Helper()
	const baseURL = "http://scene-model.test/v1"
	var last []llmclient.Message
	var calls int
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = replyTestTransport(func(r *http.Request) (*http.Response, error) {
		if got := r.URL.String(); got != baseURL+"/chat/completions" {
			t.Errorf("unexpected LLM URL: %s", got)
		}
		var body struct {
			Messages []llmclient.Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		last = body.Messages
		calls++
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", reply)
		fmt.Fprint(w, "data: [DONE]\n\n")
		return w.Result(), nil
	})
	return baseURL, func() ([]llmclient.Message, int) { return last, calls }
}

// TestGenerateImageUnloadsCheckpointAfterSuccess is Lord's VRAM
// complaint: after an image finishes, Forge used to keep the
// checkpoint loaded forever, starving llama.cpp on the next chat
// message. GenerateImage must call the backend's unload-checkpoint
// endpoint once the image is safely saved.
func TestGenerateImageUnloadsCheckpointAfterSuccess(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	var unloadCalls int32
	srv := stubImageBackend(t, "forge.test", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sdapi/v1/unload-checkpoint" {
			atomic.AddInt32(&unloadCalls, 1)
			json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		info, _ := json.Marshal(map[string]any{"seed": 4242})
		json.NewEncoder(w).Encode(map[string]any{"images": []string{tinyPNGBase64}, "info": string(info)})
	})
	profileID, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "sd", Kind: "image", BaseURL: srv})
	h := ChatHandlers{DB: f.db}

	if w := generateAndPollImage(t, h, f.session, imageForm(profileID)); w.Header().Get("HX-Redirect") == "" {
		t.Fatalf("generation failed: %s", w.Body.String())
	}
	if n := atomic.LoadInt32(&unloadCalls); n != 1 {
		t.Fatalf("unload-checkpoint called %d times, want exactly 1", n)
	}
}

// TestGenerateImageUnloadFailureDoesntFailTheRequest: unload is
// best-effort — the image already generated and saved successfully,
// so a broken/old backend without this endpoint must not turn a good
// generation into a user-facing failure.
func TestGenerateImageUnloadFailureDoesntFailTheRequest(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	srv := stubImageBackend(t, "forge.test", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sdapi/v1/unload-checkpoint" {
			http.Error(w, "no such endpoint", http.StatusNotFound)
			return
		}
		info, _ := json.Marshal(map[string]any{"seed": 4242})
		json.NewEncoder(w).Encode(map[string]any{"images": []string{tinyPNGBase64}, "info": string(info)})
	})
	profileID, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "sd", Kind: "image", BaseURL: srv})
	h := ChatHandlers{DB: f.db}

	if w := generateAndPollImage(t, h, f.session, imageForm(profileID)); w.Header().Get("HX-Redirect") == "" {
		t.Fatalf("a 404 on unload must not fail the already-successful generation: %s", w.Body.String())
	}
}

// TestDemoModeDisablesGeneration is Lord's demo-build request: with
// DemoMode on, both image endpoints must refuse without ever reaching
// a real backend — t.Cleanup resets the package var so this doesn't
// leak into other tests run in the same binary.
func TestDemoModeDisablesGeneration(t *testing.T) {
	DemoMode = true
	t.Cleanup(func() { DemoMode = false })

	f := newFixture(t)
	profileID, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "sd", Kind: "image", BaseURL: "http://127.0.0.1:1"})
	h := ChatHandlers{DB: f.db}

	w := postForm(h.GenerateImage, f.session, imageForm(profileID))
	if w.Header().Get("HX-Redirect") != "" || !strings.Contains(w.Body.String(), "disabled in this demo build") {
		t.Fatalf("GenerateImage under DemoMode: redirect %q, body %s", w.Header().Get("HX-Redirect"), w.Body.String())
	}
	if n := f.count(t, `SELECT COUNT(*) FROM messages WHERE session_id = ? AND role = 'image'`, f.session); n != 0 {
		t.Fatalf("DemoMode still created an image message: %d", n)
	}

	w = postForm(h.DescribeScene, f.session, nil)
	for _, want := range []string{"disabled in this demo build", `role="alert"`, `id="image-prompt"`, `aria-describedby="image-prompt-help"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("DescribeScene under DemoMode missing %q in %s", want, w.Body.String())
		}
	}

	// Demo pages hide the generation control even with a configured backend.
	r := httptest.NewRequest("GET", "/x", nil)
	r.SetPathValue("id", fmt.Sprint(f.session))
	page := httptest.NewRecorder()
	h.Show(page, r)
	if strings.Contains(page.Body.String(), `id="generate-image-btn"`) {
		t.Fatal("the Generate image button must be hidden under DemoMode")
	}
}

// TestDescribeSceneUsesLLMAndSubstitutesMacros is Lord's "one
// click" request: the session's own LLM backend writes a candidate
// prompt, and the character context it's given must already have
// {{user}}/{{char}} resolved — a macro leak into this side-channel
// request would be just as wrong as leaking into the chat itself.
func TestDescribeSceneUsesLLMAndSubstitutesMacros(t *testing.T) {
	f := newFixture(t)
	if err := db.UpdateCharacterCard(f.db, nil, db.CharacterCard{ID: f.cardA, Name: "Merlin", Description: "{{char}} watches over {{user}}."}); err != nil {
		t.Fatal(err)
	}
	baseURL, received := mockLLM(t, `{"background":"stone tower","shot":"wide","characters":[{"name":"Merlin","appearance":"an old wizard","clothing":"detailed robes","action":"reading","position":"left"}]}`)
	llmProfile, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "chat-llm", Kind: "llm", BaseURL: baseURL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE sessions SET backend_profile_id = ? WHERE id = ?`, llmProfile, f.session); err != nil {
		t.Fatal(err)
	}

	h := ChatHandlers{DB: f.db}
	w := postForm(h.DescribeScene, f.session, nil)
	body := w.Body.String()
	for _, want := range []string{`name="background"`, `value="stone tower"`, `value="an old wizard"`, `value="detailed robes"`, `value="left" selected`} {
		if !strings.Contains(body, want) {
			t.Errorf("scene review missing %q in %s", want, body)
		}
	}
	if !strings.Contains(body, `id="image-prompt-field"`) {
		t.Fatalf("response isn't the swappable fragment: %s", body)
	}

	msgs, calls := received()
	if calls != 1 {
		t.Errorf("LLM calls = %d, want 1", calls)
	}
	if len(msgs) < 2 {
		t.Fatalf("expected at least a system+user message sent to the LLM, got %+v", msgs)
	}
	joined := msgs[0].Content + "\n" + msgs[1].Content
	if strings.Contains(joined, "{{user}}") || strings.Contains(joined, "{{char}}") {
		t.Fatalf("a literal macro leaked into the prompt-writing LLM request:\n%s", joined)
	}
	if !strings.Contains(joined, "Merlin watches over Hero.") {
		t.Fatalf("substituted character text missing from the LLM request:\n%s", joined)
	}
	if !strings.Contains(joined, "hello") { // f.cardA's "hello" message, seeded by newFixture
		t.Fatalf("recent conversation missing from the LLM request:\n%s", joined)
	}
}

func TestDescribeSceneFallsBackAfterTwoBadReplies(t *testing.T) {
	for name, reply := range map[string]string{
		"prose":     "An old wizard reads by candlelight.",
		"refusal":   "I'm sorry, but I can't help with that request.",
		"malformed": `{"background":"stone tower","characters":[`,
		"empty":     `{}`,
		"blank":     `{"background":" ","shot":"wide","characters":[{"name":"Merlin","appearance":""}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			baseURL, received := mockLLM(t, reply)
			profileID, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "chat-llm", Kind: "llm", BaseURL: baseURL})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.Exec(`UPDATE sessions SET backend_profile_id = ? WHERE id = ?`, profileID, f.session); err != nil {
				t.Fatal(err)
			}
			body := postForm(ChatHandlers{DB: f.db}.DescribeScene, f.session, nil).Body.String()
			if !strings.Contains(body, `<textarea id="image-prompt" name="prompt"`) || !strings.Contains(body, `required="required"></textarea>`) {
				t.Fatalf("empty manual prompt missing from response: %s", body)
			}
			if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, "no usable scene. Write your own prompt below.") {
				t.Errorf("translated failure notice missing: %s", body)
			}
			if strings.Contains(body, `name="background"`) || strings.Contains(body, "stone tower") || strings.Contains(body, "candlelight") || strings.Contains(body, "sorry") {
				t.Errorf("unusable reply was offered as a prompt: %s", body)
			}
			if _, calls := received(); calls != 2 {
				t.Errorf("LLM calls = %d, want 2", calls)
			}
		})
	}
}

func TestBuildSceneInstructionAsksForPreciseScene(t *testing.T) {
	msgs := buildSceneInstruction(db.Persona{Name: "Hero"}, []db.CharacterCard{{Name: "Merlin"}}, []db.ChatMessage{{Role: "user", Content: "hello"}})
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("unexpected messages: %+v", msgs)
	}
	for _, want := range []string{"English", "camera framing", "light source", "gaze", "different position", "consenting adults", "do not add nudity", "reply with {} only"} {
		if !strings.Contains(msgs[0].Content, want) {
			t.Errorf("system instruction missing %q", want)
		}
	}
	if strings.Contains(msgs[0].Content, "every character as an adult") {
		t.Error("ordinary scenes must not force every character to be an adult")
	}
	if !strings.Contains(msgs[1].Content, "hello") {
		t.Errorf("recent conversation missing: %s", msgs[1].Content)
	}
}

// texturedPNG passes the ComfyUI visual check: opaque, varied, and seam-free.
func texturedPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), uint8(128 + 60*math.Sin(float64(x+y)/40)), 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestGenerateImageUsesPresetLinkedBackend is Lord's exact request:
// once a preset is tied to a backend (ImagePreset.BackendProfileID),
// that link wins over whatever the dialog's form posts — simulating a
// stale/manual pick of a DIFFERENT image backend to prove the preset
// really overrides it, not just happens to agree with it.
func TestGenerateImageUsesPresetLinkedBackend(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	realSrv, realReceived := mockA1111(t, "forge.test", tinyPNGBase64)
	staleSrv, staleReceived := mockA1111(t, "stale-forge.test", tinyPNGBase64)
	real, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "Forge-Juggernaut", Kind: "image", BaseURL: realSrv, Model: "Juggernaut-XL_v9.safetensors"})
	stale, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "Forge-Pony", Kind: "image", BaseURL: staleSrv, Model: "ponyDiffusionV6XL.safetensors"})

	preset := db.ImagePreset{Name: "Realistic2", Steps: 30, CFGScale: 6, Width: 512, Height: 768, SamplerName: "DPM++ 2M Karras", Seed: -1, BackendProfileID: real}
	preset.ID, _ = db.CreateImagePreset(f.db, preset)
	if err := db.SetSessionImagePreset(f.db, f.session, preset.ID); err != nil {
		t.Fatal(err)
	}

	// The form still names the OTHER (stale) backend — as a leftover
	// hidden/selected value from before the preset was linked — and it
	// must be ignored.
	chat := ChatHandlers{DB: f.db}
	if w := generateAndPollImage(t, chat, f.session, imageForm(stale)); w.Header().Get("HX-Redirect") == "" {
		t.Fatalf("generation failed: %s", w.Body.String())
	}

	if got := realReceived(); got.Steps != 30 || got.SamplerName != "DPM++ 2M Karras" {
		t.Fatalf("the preset's own backend (Forge-Juggernaut) never got the request: %+v", got)
	}
	if got := staleReceived(); got.Prompt != "" {
		t.Fatalf("the stale form backend (Forge-Pony) got hit instead of being overridden: %+v", got)
	}
}

// The fallback also covers a preset row that vanishes without the FK
// firing (e.g. foreign_keys off on some connection).
func TestGenerateImageMissingPresetFallsBack(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	srv, received := mockA1111(t, "forge.test", tinyPNGBase64)
	profileID, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "sd", Kind: "image", BaseURL: srv})
	// PRAGMA is per-connection: pin one, and re-enable FKs before it
	// goes back to the pool.
	conn, err := f.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`)
	_, err = conn.ExecContext(context.Background(), `UPDATE sessions SET image_preset_id = 987654 WHERE id = ?`, f.session)
	conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	if w := generateAndPollImage(t, ChatHandlers{DB: f.db}, f.session, imageForm(profileID)); w.Header().Get("HX-Redirect") == "" {
		t.Fatalf("generation failed: %s", w.Body.String())
	}
	if got := received(); got.Steps != 20 || got.SamplerName != "Euler a" || got.Prompt != "a castle on a hill" {
		t.Fatalf("backend got %+v, want defaults", got)
	}
}

func generateAndPollImage(t *testing.T, h ChatHandlers, sessionID int64, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	startImageJob(t, h, sessionID, form, nil)
	return pollImage(t, h, sessionID, nil)
}

func startImageJob(t *testing.T, h ChatHandlers, sessionID int64, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	t.Cleanup(func() {
		if p, ok := imagegen.Status(); ok && p.SessionID == sessionID && imageJobRunning(p.Step) {
			imagegen.CancelSession(sessionID)
			waitForImageJob(t, sessionID)
		}
	})
	r := httptest.NewRequest("POST", "/x", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.SetPathValue("id", fmt.Sprint(sessionID))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.GenerateImage(w, r)
	if !strings.Contains(w.Body.String(), `hx-trigger="every 1s"`) {
		t.Fatalf("generation did not start: %s", w.Body.String())
	}
	return w
}

func waitForImageJob(t *testing.T, sessionID int64) imagegen.Progress {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p, ok := imagegen.Status()
		if ok && p.SessionID == sessionID {
			switch p.Step {
			case imagegen.StepDone, imagegen.StepFailed, imagegen.StepCancelled:
				return p
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("image job for session %d did not finish: %+v", sessionID, p)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func pollImage(t *testing.T, h ChatHandlers, sessionID int64, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	waitForImageJob(t, sessionID)
	return imageProgressResponse(h, sessionID, cookie)
}

func imageProgressResponse(h ChatHandlers, sessionID int64, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/x", nil)
	r.SetPathValue("id", fmt.Sprint(sessionID))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ImageProgress(w, r)
	return w
}

func TestGenerateStartsJobFromReviewForm(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	srv, received := mockA1111(t, "forge.test", tinyPNGBase64)
	profileID, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "Forge", Kind: "image", BaseURL: srv})
	if err != nil {
		t.Fatal(err)
	}
	h := ChatHandlers{DB: f.db}
	w := startImageJob(t, h, f.session, url.Values{
		"backend_profile_id": {fmt.Sprint(profileID)},
		"background":         {"a castle"}, "shot": {"wide shot"},
		"name": {"Mira", "Arthur"}, "appearance": {"silver hair", ""},
		"clothing": {"linen coat", "armor"}, "action": {"pointing", "running"},
		"position": {"left", "right"},
	}, nil)
	if w.Header().Get("HX-Redirect") != "" || !strings.Contains(w.Body.String(), `hx-trigger="every 1s"`) ||
		!strings.Contains(w.Body.String(), fmt.Sprintf("/chat/%d/images/cancel", f.session)) {
		t.Errorf("start response did not contain polling and cancellation: %s", w.Body.String())
	}
	if w := pollImage(t, h, f.session, nil); w.Header().Get("HX-Redirect") == "" {
		t.Fatalf("generation failed: %s", w.Body.String())
	}
	const want = "a castle, wide shot, silver hair, linen coat, pointing, left"
	if got := received().Prompt; got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}
	messages, err := db.ListMessages(f.db, nil, f.session)
	if err != nil {
		t.Fatal(err)
	}
	if got := messages[len(messages)-1].Content; got != want+"\n(seed 4242)" {
		t.Fatalf("saved message = %q", got)
	}
}

func TestPresetFieldWinsCatalogueFillsBlanks(t *testing.T) {
	models, err := imagegen.LoadImageCatalogue("../../web/static/models/image-catalogue.json")
	if err != nil {
		t.Fatal(err)
	}
	model := models[0]
	profile := db.BackendProfile{Provider: "comfyui", Model: model.File}
	preset := db.ImagePreset{ID: 1, StyleSuffix: "ink wash", Steps: 42, Height: 768, SamplerName: "DPM++ 2M Karras", Seed: 0}
	got := resolveImageSettings(profile, preset, []imagegen.ImageModel{model})
	want := imagegen.Settings{
		Checkpoint: model.File, Family: model.Family, NegativePrompt: model.NegativePrompt,
		StyleSuffix: "ink wash", Steps: 42, Width: model.Width, Height: 768, CFG: model.CFG,
		Sampler: "dpmpp_2m", Scheduler: "karras", Seed: 0,
	}
	if got != want {
		t.Fatalf("settings = %+v, want %+v", got, want)
	}
	preset.SamplerName = "unknown"
	got = resolveImageSettings(profile, preset, []imagegen.ImageModel{model})
	if got.Sampler != model.Sampler || got.Scheduler != model.Scheduler {
		t.Fatalf("unknown sampler did not fall back to catalogue: %+v", got)
	}
}

func TestProgressRedirectsWhenDone(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	srv, _ := mockA1111(t, "forge.test", tinyPNGBase64)
	profileID, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "Forge", Kind: "image", BaseURL: srv})
	h := ChatHandlers{DB: f.db}
	startImageJob(t, h, f.session, imageForm(profileID), nil)
	w := pollImage(t, h, f.session, nil)
	if got, want := w.Header().Get("HX-Redirect"), fmt.Sprintf("/chat/%d", f.session); got != want {
		t.Fatalf("HX-Redirect = %q, want %q; body: %s", got, want, w.Body.String())
	}
}

func TestGenerateRefusedWhileReplyStreams(t *testing.T) {
	f := newFixture(t)
	h := NewChatHandlers(f.db, nil)
	h.activeReplies.Store(f.session, activeReply{})
	profileID, _ := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "Forge", Kind: "image", BaseURL: "http://127.0.0.1:1"})
	before, _ := imagegen.Status()
	w := postForm(h.GenerateImage, f.session, imageForm(profileID))
	if !strings.Contains(w.Body.String(), "Wait for the reply to finish") {
		t.Fatalf("missing reply-in-progress notice: %s", w.Body.String())
	}
	if after, _ := imagegen.Status(); after != before {
		t.Fatal("generation started during a reply")
	}
	r := httptest.NewRequest("GET", "/x", nil)
	r.SetPathValue("id", fmt.Sprint(f.session))
	page := httptest.NewRecorder()
	h.Show(page, r)
	if body := page.Body.String(); !strings.Contains(body, `data-open-dialog="image-modal" disabled`) ||
		!strings.Contains(body, "Wait for the reply to finish") {
		t.Fatal("chat page did not disable Generate image with a reply-in-progress note")
	}
}

type testComfyEngine struct {
	*comfy.Sidecar
	url string
}

func (s testComfyEngine) Ensure(context.Context) (string, error) { return s.url, nil }

func TestVaultedSaveFailureStillDeletesComfyOutput(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	png := texturedPNG(t, 512, 512)
	dir := t.TempDir()
	path := filepath.Join(dir, "output", "nested", "scene.png")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, png, 0600); err != nil {
		t.Fatal(err)
	}
	deleted := make(chan string, 1)
	srv := stubImageBackend(t, "comfy.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			fmt.Fprint(w, `{"prompt_id":"scene-1"}`)
		case "/history/scene-1":
			fmt.Fprint(w, `{"scene-1":{"outputs":{"8":{"images":[{"filename":"scene.png","subfolder":"nested","type":"output"}]}}}}`)
		case "/view":
			w.Write(png)
		case "/history":
			if _, err := os.Stat(path); err != nil {
				t.Errorf("output must still exist when history is deleted: %v", err)
			}
			var body struct{ Delete []string }
			if r.Method == http.MethodPost && json.NewDecoder(r.Body).Decode(&body) == nil && len(body.Delete) == 1 {
				deleted <- body.Delete[0]
			}
		case "/free":
		default:
			http.NotFound(w, r)
		}
	})
	profileID, err := db.CreateBackendProfile(f.db, db.BackendProfile{
		Name: "Comfy", Kind: "image", Provider: "comfyui", Model: "test.safetensors", BaseURL: "http://unused.test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE sessions SET is_vaulted = 1 WHERE id = ?`, f.session); err != nil {
		t.Fatal(err)
	}
	gate := NewVaultGate()
	cookie := unlockedCookie(t, gate) // Authorized to open the chat, but without an encryption key.
	h := ChatHandlers{DB: f.db, Gate: gate, Comfy: testComfyEngine{
		Sidecar: comfy.NewSidecar(dir, imagegen.BackendCPU), url: srv,
	}}
	startImageJob(t, h, f.session, imageForm(profileID), cookie)
	w := pollImage(t, h, f.session, cookie)
	if body := w.Body.String(); w.Header().Get("HX-Redirect") != "" ||
		!strings.Contains(body, "Image generation failed.") || !strings.Contains(body, "<small>") ||
		!strings.Contains(body, "encryption key") {
		t.Errorf("expected translated failure and save detail: %s", body)
	}
	select {
	case id := <-deleted:
		if id != "scene-1" {
			t.Errorf("deleted history for %q, want scene-1", id)
		}
	default:
		t.Error("ComfyUI history was not deleted after the vaulted save failed")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("ComfyUI output remained after failed save: %v", err)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM messages WHERE session_id = ? AND role = 'image'`, f.session); n != 0 {
		t.Fatalf("failed save left %d image message(s)", n)
	}
}

func TestGenerateImageRefusesSaveAfterVaultStatusChanges(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	// Any attempt to insert a message after the move must fail with a
	// different error so the test verifies the check precedes the insert.
	if _, err := f.db.Exec(`
		CREATE TRIGGER reject_vaulted_image_insert BEFORE INSERT ON messages
		WHEN NEW.role = 'image' AND (SELECT is_vaulted FROM sessions WHERE id = NEW.session_id)
		BEGIN SELECT RAISE(ABORT, 'unexpected image insert'); END
	`); err != nil {
		t.Fatal(err)
	}
	srv := stubImageBackend(t, "forge.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sdapi/v1/txt2img":
			if _, err := f.db.Exec(`UPDATE sessions SET is_vaulted = 1 WHERE id = ?`, f.session); err != nil {
				t.Error(err)
				http.Error(w, "could not move session into vault", http.StatusInternalServerError)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"images": []string{tinyPNGBase64}, "info": `{"seed":4242}`})
		case "/sdapi/v1/progress", "/sdapi/v1/unload-checkpoint":
			fmt.Fprint(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	})
	profileID, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "Forge", Kind: "image", BaseURL: srv})
	if err != nil {
		t.Fatal(err)
	}
	gate := NewVaultGate()
	cookie := unlockedCookie(t, gate)
	h := ChatHandlers{DB: f.db, Gate: gate}
	startImageJob(t, h, f.session, imageForm(profileID), cookie)
	w := pollImage(t, h, f.session, cookie)
	if w.Header().Get("HX-Redirect") != "" || !strings.Contains(w.Body.String(), "The chat moved into or out of the vault during generation") {
		t.Errorf("expected a vault status change error: %s", w.Body.String())
	}
	if n := f.count(t, `SELECT COUNT(*) FROM messages WHERE session_id = ? AND role = 'image'`, f.session); n != 0 {
		t.Errorf("vault status change left %d image message(s)", n)
	}
	if _, err := os.Stat(filepath.Join("web", "static", "uploads")); !os.IsNotExist(err) {
		t.Errorf("expected no uploads after vault status change, got %v", err)
	}
}

func TestDemoModeRefusesGenerate(t *testing.T) {
	t.Setenv("AIVALON_DEMO", "1")
	DemoMode = true
	t.Cleanup(func() { DemoMode = false })
	f := newFixture(t)
	before, _ := imagegen.Status()
	h := ChatHandlers{DB: f.db}
	w := postForm(h.GenerateImage, f.session, imageForm(0))
	if body := w.Body.String(); !strings.Contains(body, "disabled in this demo build") ||
		strings.Contains(body, `hx-trigger="every 1s"`) || w.Header().Get("HX-Redirect") != "" {
		t.Fatalf("demo generation response: %s", body)
	}
	if after, _ := imagegen.Status(); after != before {
		t.Fatal("demo generation changed job state")
	}
}

func TestCancelImageOnlyInterruptsItsSession(t *testing.T) {
	f := newFixture(t)
	session, err := db.GetSession(f.db, nil, f.session)
	if err != nil {
		t.Fatal(err)
	}
	session.Title = "Another chat"
	other, err := db.CreateSession(f.db, nil, session)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan context.Context, 1)
	interrupted := make(chan struct{}, 1)
	baseURL := stubImageBackend(t, "forge.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sdapi/v1/txt2img":
			started <- r.Context()
			<-r.Context().Done()
		case "/sdapi/v1/interrupt":
			interrupted <- struct{}{}
		case "/sdapi/v1/unload-checkpoint":
		default:
			http.NotFound(w, r)
		}
	})
	profileID, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "Forge", Kind: "image", BaseURL: baseURL})
	if err != nil {
		t.Fatal(err)
	}
	h := ChatHandlers{DB: f.db}
	startImageJob(t, h, f.session, imageForm(profileID), nil)
	var generation context.Context
	select {
	case generation = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("backend never started generating")
	}
	if w := imageProgressResponse(h, f.session, nil); w.Code != http.StatusOK ||
		w.Header().Get("HX-Redirect") != "" || !strings.Contains(w.Body.String(), `hx-trigger="every 1s"`) {
		t.Errorf("running job progress returned %d: %s", w.Code, w.Body.String())
	}
	if w := postForm(h.CancelImage, other, nil); strings.Contains(w.Body.String(), "/images/progress") {
		t.Errorf("another session exposed job progress: %s", w.Body.String())
	}
	select {
	case <-generation.Done():
		t.Fatal("another session cancelled generation")
	default:
	}
	postForm(h.CancelImage, f.session, nil)
	w := pollImage(t, h, f.session, nil)
	if !strings.Contains(w.Body.String(), "Image generation cancelled.") {
		t.Errorf("cancel response: %s", w.Body.String())
	}
	select {
	case <-interrupted:
	default:
		t.Fatal("owning session did not interrupt the backend")
	}
	if n := f.count(t, `SELECT COUNT(*) FROM messages WHERE session_id = ? AND role = 'image'`, f.session); n != 0 {
		t.Fatalf("cancelled job left %d image message(s)", n)
	}
}
