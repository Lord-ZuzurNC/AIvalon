package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
)

// benchItem is one AIrena case. Vote is 0 while it awaits a rating; a Skipped case has no image and no vote.
type benchItem struct {
	ID, Seed                           int64
	Style, Context, Prompt, Model, LLM string
	Vote                               int
	Skipped                            bool
}

// benchRun summarizes a saved image series for resuming from the selection page.
type benchRun struct {
	ID            int64
	Series, Model string
	Rated, Total  int
}

// benchPage feeds imageBenchPage. RunID 0 means the blank selection page.
type benchPage struct {
	RunID        int64
	Series       string
	LLMs, Models []db.BackendProfile
	Items        []benchItem
	Runs         []benchRun
	Total        int
	Error        string
	Auto         bool
}

// benchCataloguePath is a variable so tests can point at a synthetic catalogue.
var benchCataloguePath = "web/static/models/image-catalogue.json"

const benchGenerateWait = 12 * time.Minute // the job's own limit is 10 minutes plus cleanup

// benchBusy holds run IDs with a generate request in flight.
var benchBusy sync.Map

// RegisterImageBenchRoutes adds the AIrena image benchmark routes.
func (h ChatHandlers) RegisterImageBenchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /airena/images", h.ImageBenchIndex)
	mux.HandleFunc("GET /airena/images/{id}", h.ImageBenchShow)
	// One handler for both two-segment GETs: ".../output/{item}" and ".../{id}/export" overlap.
	mux.HandleFunc("GET /airena/images/{a}/{b}", h.imageBenchSub)
	mux.HandleFunc("POST /airena/images/start", h.ImageBenchStart)
	mux.HandleFunc("POST /airena/images/{id}/generate", h.ImageBenchGenerate)
	mux.HandleFunc("POST /airena/images/{id}/vote", h.ImageBenchVote)
	mux.HandleFunc("POST /airena/images/{id}/skip", h.ImageBenchSkip)
	mux.HandleFunc("POST /airena/images/{id}/delete", h.ImageBenchDelete)
}

func (h ChatHandlers) imageBenchSub(w http.ResponseWriter, r *http.Request) {
	a, b := r.PathValue("a"), r.PathValue("b")
	switch {
	case a == "output":
		h.imageBenchOutput(w, r, b)
	case b == "export":
		h.imageBenchExport(w, r, a)
	default:
		http.NotFound(w, r)
	}
}

// benchGuard applies the headers and demo refusal shared by every bench route.
func benchGuard(w http.ResponseWriter) bool {
	w.Header().Set("Cache-Control", "no-store")
	if DemoMode {
		http.Error(w, "disabled in the demo", http.StatusForbidden)
		return false
	}
	return true
}

func (h ChatHandlers) benchRunFor(w http.ResponseWriter, r *http.Request, id string) (db.ImageBenchRun, bool) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err == nil {
		var run db.ImageBenchRun
		if run, err = db.GetImageBenchRun(h.DB, n); err == nil {
			return run, true
		}
	}
	http.NotFound(w, r)
	return db.ImageBenchRun{}, false
}

// loadBenchPage builds the selection page (id 0) or a series page. auto is the ?next=1 request.
func (h ChatHandlers) loadBenchPage(id int64, auto bool) (benchPage, error) {
	if id == 0 {
		profiles, err := db.ListBackendProfiles(h.DB)
		if err != nil {
			return benchPage{}, err
		}
		var p benchPage
		for _, b := range profiles {
			switch {
			case b.Kind == "llm":
				p.LLMs = append(p.LLMs, b)
			case b.Kind == "image" && b.Provider == "comfyui":
				p.Models = append(p.Models, b)
			}
		}
		runs, err := db.ListImageBenchRuns(h.DB)
		for _, run := range runs {
			p.Runs = append(p.Runs, benchRun{ID: run.ID, Series: run.Series, Model: run.ModelName, Rated: run.Rated, Total: len(benchCases(run.Series))})
		}
		return p, err
	}
	run, err := db.GetImageBenchRun(h.DB, id)
	if err != nil {
		return benchPage{}, err
	}
	items, err := db.ListImageBenchItems(h.DB, id)
	if err != nil {
		return benchPage{}, err
	}
	p := benchPage{RunID: id, Series: run.Series, Total: len(benchCases(run.Series)), Error: run.Error}
	for _, it := range items {
		p.Items = append(p.Items, benchItem{ID: it.ID, Seed: it.Seed, Style: it.Style, Context: it.Context,
			Prompt: it.Prompt, Model: it.Model, LLM: it.LLM, Vote: it.Vote, Skipped: it.Skipped})
	}
	p.Auto = auto && !benchPending(items) && len(items) < p.Total && p.Error == ""
	return p, nil
}

// benchPending reports whether the last case still awaits a rating.
func benchPending(items []db.ImageBenchItem) bool {
	return len(items) > 0 && items[len(items)-1].Vote == 0 && !items[len(items)-1].Skipped
}

func (h ChatHandlers) ImageBenchIndex(w http.ResponseWriter, r *http.Request) {
	if !benchGuard(w) {
		return
	}
	p, err := h.loadBenchPage(0, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	render(w, r, imageBenchPage(p))
}

func (h ChatHandlers) ImageBenchShow(w http.ResponseWriter, r *http.Request) {
	if !benchGuard(w) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	p, err := h.loadBenchPage(id, r.URL.Query().Get("next") == "1")
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	render(w, r, imageBenchPage(p))
}

func benchAnime(file string) bool {
	models, _ := imagegen.LoadImageCatalogue(benchCataloguePath)
	i := slices.IndexFunc(models, func(m imagegen.ImageModel) bool { return m.File == file })
	return i >= 0 && slices.Contains(models[i].Styles, "anime")
}

// benchProfiles loads a run's profiles; key names the i18n error when they can no longer run it.
// A profile edited to another model is refused rather than silently mixed into the series.
func (h ChatHandlers) benchProfiles(run db.ImageBenchRun) (llm, model db.BackendProfile, key string) {
	llm, err1 := db.GetBackendProfile(h.DB, run.LLMProfileID)
	model, err2 := db.GetBackendProfile(h.DB, run.ModelProfileID)
	switch {
	case err1 != nil || llm.Kind != "llm":
		key = "bench.llmMissing"
	case err2 != nil || model.Kind != "image" || model.Provider != "comfyui" || h.Comfy == nil:
		key = "bench.modelMissing"
	case benchLabel(llm) != run.LLMName || benchLabel(model) != run.ModelName:
		key = "bench.profileChanged"
	case run.Series == "nsfw" && !benchAnime(model.Model):
		key = "bench.animeOnly"
	}
	return llm, model, key
}

// benchSettings resolves a case's image settings and their JSON for the export.
func benchSettings(model db.BackendProfile, series string, index int) (imagegen.Settings, string) {
	models, _ := imagegen.LoadImageCatalogue(benchCataloguePath)
	s := resolveImageSettings(model, db.ImagePreset{}, models)
	s.StyleSuffix = benchCases(series)[index].Suffix
	s.Seed = benchSeed(series, index)
	data, _ := json.Marshal(s)
	return s, string(data)
}

func (h ChatHandlers) ImageBenchStart(w http.ResponseWriter, r *http.Request) {
	if !benchGuard(w) {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	series := r.PostForm.Get("series")
	llmID, _ := strconv.ParseInt(r.PostForm.Get("llm_id"), 10, 64)
	modelID, _ := strconv.ParseInt(r.PostForm.Get("model_id"), 10, 64)
	llm, err1 := db.GetBackendProfile(h.DB, llmID)
	model, err2 := db.GetBackendProfile(h.DB, modelID)
	key := ""
	switch {
	case series != "sfw" && series != "nsfw":
		http.Error(w, "invalid series", http.StatusBadRequest)
		return
	case err1 != nil || llm.Kind != "llm":
		key = "bench.llmMissing"
	case err2 != nil || model.Kind != "image" || model.Provider != "comfyui" || h.Comfy == nil:
		key = "bench.modelMissing"
	case series == "nsfw" && r.PostForm.Get("adult") != "1":
		key = "bench.adultRequired"
	case series == "nsfw" && !benchAnime(model.Model):
		key = "bench.animeOnly"
	}
	if key != "" {
		http.Error(w, i18n.T(r.Context(), key), http.StatusBadRequest)
		return
	}
	id, err := db.CreateImageBenchRun(h.DB, db.ImageBenchRun{Series: series, LLMProfileID: llmID, ModelProfileID: modelID,
		LLMName: benchLabel(llm), ModelName: benchLabel(model)})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/airena/images/%d?next=1", id), http.StatusSeeOther)
}

// benchLabel is the display name kept with results: the model name, never URLs or keys.
func benchLabel(p db.BackendProfile) string {
	if p.Model != "" {
		return p.Model
	}
	return p.Name
}

// benchScrub keeps profile URLs and keys out of stored error text.
func benchScrub(msg string, profiles ...db.BackendProfile) string {
	for _, p := range profiles {
		for _, secret := range []string{p.APIKey, p.BaseURL} {
			if secret != "" {
				msg = strings.ReplaceAll(msg, secret, "[hidden]")
			}
		}
	}
	return msg
}

// benchSeed is stable per scene so every run renders a case from the same noise.
// 53 bits keep the seed exact in JSON read by JavaScript (Number.MAX_SAFE_INTEGER).
func benchSeed(series string, index int) int64 {
	h := fnv.New64a()
	fmt.Fprintf(h, "%s/%d", series, index)
	return int64(h.Sum64() & (1<<53 - 1))
}

// benchPrompts lists the CLIPTextEncode texts of a workflow, walking node IDs in order:
// the first is the positive prompt, later ones before the sampler's negative are regions,
// ones after it are per-character refinements. The negative comes last.
func benchPrompts(graph map[string]any) string {
	ids := make([]int, 0, len(graph))
	for id := range graph {
		if n, err := strconv.Atoi(id); err == nil {
			ids = append(ids, n)
		}
	}
	slices.Sort(ids)
	node := func(id int) (string, map[string]any) {
		n, _ := graph[strconv.Itoa(id)].(map[string]any)
		inputs, _ := n["inputs"].(map[string]any)
		class, _ := n["class_type"].(string)
		return class, inputs
	}
	negative := -1
	for _, id := range ids {
		if class, inputs := node(id); class == "KSampler" {
			if ref, ok := inputs["negative"].([]any); ok && len(ref) > 0 {
				negative, _ = strconv.Atoi(fmt.Sprint(ref[0]))
			}
			break
		}
	}
	var lines []string
	negativeLine := ""
	regions, refines := 0, 0
	for _, id := range ids {
		class, inputs := node(id)
		text, ok := inputs["text"].(string)
		switch {
		case class != "CLIPTextEncode" || !ok:
		case id == negative:
			negativeLine = "Negative: " + text
		case negative >= 0 && id > negative:
			refines++
			lines = append(lines, fmt.Sprintf("Refine %d: %s", refines, text))
		case len(lines) == 0:
			lines = append(lines, "Positive: "+text)
		default:
			regions++
			lines = append(lines, fmt.Sprintf("Region %d: %s", regions, text))
		}
	}
	if negativeLine != "" {
		lines = append(lines, negativeLine)
	}
	return strings.Join(lines, "\n")
}

func (h ChatHandlers) ImageBenchGenerate(w http.ResponseWriter, r *http.Request) {
	if !benchGuard(w) {
		return
	}
	run, ok := h.benchRunFor(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	back := func() { http.Redirect(w, r, fmt.Sprintf("/airena/images/%d", run.ID), http.StatusSeeOther) }
	if _, busy := benchBusy.LoadOrStore(run.ID, true); busy {
		back()
		return
	}
	defer benchBusy.Delete(run.ID)

	// Reload under the guard: a request that waited must see the first one's item.
	items, err := db.ListImageBenchItems(h.DB, run.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cases := benchCases(run.Series)
	if len(items) >= len(cases) || benchPending(items) {
		back()
		return
	}
	index := len(items)
	c := cases[index]

	llm, model, key := h.benchProfiles(run)
	fail := func(msg string) {
		if err := db.SetImageBenchRunError(h.DB, run.ID, benchScrub(msg, llm, model)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		back()
	}
	ctx := r.Context()
	if err := db.SetImageBenchRunError(h.DB, run.ID, ""); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if key == "" {
		key = h.imageBusyKey(0)
	}
	if key != "" {
		fail(i18n.T(ctx, key))
		return
	}

	// Only synthetic data reaches the language model.
	card := db.CharacterCard{ID: 1, Name: "Narrator"}
	messages := []db.ChatMessage{{Role: "character", CharacterCardID: card.ID, Content: c.Context}}
	instruction := buildSceneInstruction(db.Persona{Name: "Player"}, []db.CharacterCard{card}, messages)
	askCtx, cancel := context.WithTimeout(ctx, describeSceneTimeout)
	defer cancel()
	// Every case shows people: a scene without a character is retried once, then reported.
	var scene imagegen.Scene
	key = "chat.scene_unusable"
	for range 2 {
		reply, err := askScene(askCtx, llm, instruction)
		if err != nil {
			fail(i18n.T(ctx, "chat.scene_failed", "error", err.Error()))
			return
		}
		s, ok := usableScene(reply)
		if ok && len(s.Characters) > 0 {
			scene, key = s, ""
			break
		}
		if ok {
			key = "bench.noSubject"
		}
	}
	if key != "" {
		fail(i18n.T(ctx, key))
		return
	}

	settings, settingsJSON := benchSettings(model, run.Series, index)
	prompt := benchPrompts(imagegen.BuildWorkflow(scene, settings))
	sessionID := -run.ID // negative IDs never collide with chat sessions
	req := imagegen.Request{
		SessionID: sessionID, Scene: scene, Settings: settings, Provider: h.newImageProvider(model),
		Save: func(img []byte, seed int64) error {
			return db.AddImageBenchItem(h.DB, db.ImageBenchItem{RunID: run.ID, CaseIndex: index, Style: c.Style,
				Context: c.Context, Prompt: prompt, Model: run.ModelName, LLM: run.LLMName, Seed: seed, Image: img, Settings: settingsJSON})
		},
	}
	// The bundled llama-server must leave VRAM to the image job, as in chat.
	if db.IsBundledLlama(llm) {
		req.UnloadChat, req.ChatBaseURL, req.ChatModel = true, llm.BaseURL, llm.Model
	}
	err = imagegen.Start(req)
	if err != nil {
		fail(i18n.T(ctx, "image.busy"))
		return
	}
	if !imagegen.WaitIdle(benchGenerateWait) {
		imagegen.CancelSession(sessionID)
		fail(i18n.T(ctx, "chat.image_generation_failed"))
		return
	}
	// The saved row is the proof of success: Status may already show a later chat job.
	if saved, err := db.ListImageBenchItems(h.DB, run.ID); err != nil || len(saved) <= index {
		msg := i18n.T(ctx, "chat.image_generation_failed")
		if p, _ := imagegen.Status(); p.SessionID == sessionID && p.Detail != "" {
			msg += " " + p.Detail
		}
		fail(msg)
		return
	}
	back()
}

func (h ChatHandlers) ImageBenchVote(w http.ResponseWriter, r *http.Request) {
	if !benchGuard(w) {
		return
	}
	run, ok := h.benchRunFor(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	itemID, err := strconv.ParseInt(r.PostForm.Get("item_id"), 10, 64)
	vote, verr := strconv.Atoi(r.PostForm.Get("vote"))
	if err != nil || verr != nil || vote != 1 && vote != -1 {
		http.Error(w, "invalid vote", http.StatusBadRequest)
		return
	}
	voted, err := db.VoteImageBenchItem(h.DB, run.ID, itemID, vote)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !voted {
		http.Error(w, "nothing to rate", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/airena/images/%d?next=1", run.ID), http.StatusSeeOther)
}

// ImageBenchSkip stores the failed next case as skipped, without an image, so the series goes on.
func (h ChatHandlers) ImageBenchSkip(w http.ResponseWriter, r *http.Request) {
	if !benchGuard(w) {
		return
	}
	run, ok := h.benchRunFor(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, busy := benchBusy.LoadOrStore(run.ID, true); busy {
		http.Error(w, "generation in progress", http.StatusConflict)
		return
	}
	defer benchBusy.Delete(run.ID)

	// Reload under the guard: the error and items may have changed while waiting.
	run, err := db.GetImageBenchRun(h.DB, run.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	items, err := db.ListImageBenchItems(h.DB, run.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cases, index := benchCases(run.Series), len(items)
	// The form names the case whose error it showed: a stale tab must not skip a later case.
	shown, cerr := strconv.Atoi(r.PostForm.Get("case_index"))
	if cerr != nil || shown != index || run.Error == "" || index >= len(cases) || benchPending(items) {
		http.Error(w, "nothing to skip", http.StatusBadRequest)
		return
	}
	c := cases[index]
	// run.Error was scrubbed of URLs and keys when stored.
	it := db.ImageBenchItem{RunID: run.ID, CaseIndex: index, Style: c.Style, Context: c.Context, Model: run.ModelName,
		LLM: run.LLMName, Seed: benchSeed(run.Series, index), Skipped: true, SkipReason: run.Error}
	if _, model, key := h.benchProfiles(run); key == "" {
		_, it.Settings = benchSettings(model, run.Series, index)
	}
	if err := db.AddImageBenchItem(h.DB, it); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := db.SetImageBenchRunError(h.DB, run.ID, ""); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/airena/images/%d?next=1", run.ID), http.StatusSeeOther)
}

func (h ChatHandlers) ImageBenchDelete(w http.ResponseWriter, r *http.Request) {
	if !benchGuard(w) {
		return
	}
	run, ok := h.benchRunFor(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if _, busy := benchBusy.Load(run.ID); busy {
		http.Error(w, "generation in progress", http.StatusConflict)
		return
	}
	if err := db.DeleteImageBenchRun(h.DB, run.ID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/airena/images", http.StatusSeeOther)
}

func (h ChatHandlers) imageBenchExport(w http.ResponseWriter, r *http.Request, id string) {
	if !benchGuard(w) {
		return
	}
	run, ok := h.benchRunFor(w, r, id)
	if !ok {
		return
	}
	items, err := db.ListImageBenchItems(h.DB, run.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	type row struct {
		Context    string          `json:"context"`
		Style      string          `json:"style"`
		Prompt     string          `json:"prompt"`
		Model      string          `json:"model"`
		LLM        string          `json:"llm"`
		Seed       int64           `json:"seed"`
		Settings   json.RawMessage `json:"settings,omitempty"`
		Vote       int             `json:"vote"`
		Skipped    bool            `json:"skipped"`
		SkipReason string          `json:"skip_reason,omitempty"`
		Created    string          `json:"created"`
	}
	out := struct {
		Series string `json:"series"`
		Items  []row  `json:"items"`
	}{run.Series, []row{}}
	for _, it := range items {
		out.Items = append(out.Items, row{it.Context, it.Style, it.Prompt, it.Model, it.LLM, it.Seed,
			json.RawMessage(it.Settings), it.Vote, it.Skipped, it.SkipReason, it.Created})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="aivalon-image-bench-%d.json"`, run.ID))
	json.NewEncoder(w).Encode(out)
}

func (h ChatHandlers) imageBenchOutput(w http.ResponseWriter, r *http.Request, id string) {
	if !benchGuard(w) {
		return
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	img, err := db.GetImageBenchImage(h.DB, n)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(img)
}
