package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/comfy"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
)

const benchSecret = "sk-bench-secret-key"

type benchEnv struct {
	f        fixture
	h        ChatHandlers
	mux      *http.ServeMux
	llm      int64
	anime    int64
	realist  int64
	prompts  func() []string
	comfyHit func() int
	llmCalls func() int
}

func benchCatalogue(t *testing.T) {
	t.Helper()
	entry := func(id, file, style string) map[string]any {
		return map[string]any{"id": id, "name": id, "family": "sd15", "file": file,
			"url": "https://huggingface.co/x/y/resolve/main/" + file, "sha256": strings.Repeat("ab", 32),
			"license": "mit", "size_gb": 1, "styles": []string{style}, "cfg": 7, "sampler": "euler",
			"scheduler": "normal", "negative_prompt": "bad", "min_vram_gb": 0, "width": 512, "height": 512,
			"steps": 4, "tiers": []string{"cpu"}}
	}
	data, _ := json.Marshal([]any{entry("a", "anime.safetensors", "anime"), entry("r", "real.safetensors", "realistic")})
	path := filepath.Join(t.TempDir(), "catalogue.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	old := benchCataloguePath
	benchCataloguePath = path
	t.Cleanup(func() { benchCataloguePath = old })
}

func newBenchEnv(t *testing.T, llmReply string) *benchEnv {
	t.Helper()
	benchCatalogue(t)
	f := newFixture(t)
	llmURL, llmLast := mockLLM(t, llmReply)
	llm, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "chat", Kind: "llm", BaseURL: llmURL, APIKey: benchSecret})
	if err != nil {
		t.Fatal(err)
	}
	png := texturedPNG(t, 512, 512)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "output"), 0700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var bodies []string
	hits := 0
	srv := stubImageBackend(t, "comfy.test", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			bodies = append(bodies, string(b))
			hits++
			mu.Unlock()
			os.WriteFile(filepath.Join(dir, "output", "scene.png"), png, 0600)
			fmt.Fprint(w, `{"prompt_id":"p1"}`)
		case "/history/p1":
			fmt.Fprint(w, `{"p1":{"outputs":{"9":{"images":[{"filename":"scene.png","subfolder":"","type":"output"}]}}}}`)
		case "/view":
			w.Write(png)
		case "/history", "/free", "/interrupt":
		default:
			http.NotFound(w, r)
		}
	})
	mk := func(name, file string) int64 {
		id, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: name, Kind: "image", Provider: "comfyui", Model: file, BaseURL: "http://secret-host.test", APIKey: benchSecret})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	e := &benchEnv{f: f, llm: llm, anime: mk("Anime", "anime.safetensors"), realist: mk("Real", "real.safetensors")}
	e.h = NewChatHandlers(f.db, NewVaultGate())
	e.h.Comfy = testComfyEngine{Sidecar: comfy.NewSidecar(dir, imagegen.BackendCPU), url: srv}
	e.mux = http.NewServeMux()
	e.h.RegisterImageBenchRoutes(e.mux)
	e.prompts = func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), bodies...) }
	e.comfyHit = func() int { mu.Lock(); defer mu.Unlock(); return hits }
	e.llmCalls = func() int { _, n := llmLast(); return n }
	return e
}

const benchScene = `{"background":"rooftop at dusk","shot":"wide shot","characters":[{"name":"A","appearance":"swordswoman","clothing":"coat","action":"kneeling","position":"left"},{"name":"B","appearance":"black cat","clothing":"none","action":"sitting","position":"right"}]}`

func (e *benchEnv) do(method, path string, form url.Values) *httptest.ResponseRecorder {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func (e *benchEnv) start(t *testing.T, series string, model int64) int64 {
	t.Helper()
	w := e.do("POST", "/airena/images/start", url.Values{"series": {series}, "llm_id": {fmt.Sprint(e.llm)}, "model_id": {fmt.Sprint(model)}, "adult": {"1"}})
	var id int64
	if _, err := fmt.Sscanf(w.Header().Get("Location"), "/airena/images/%d?next=1", &id); w.Code != 303 || err != nil {
		t.Fatalf("start = %d %q (%s)", w.Code, w.Header().Get("Location"), w.Body)
	}
	return id
}

func (e *benchEnv) generate(id int64) *httptest.ResponseRecorder {
	return e.do("POST", fmt.Sprintf("/airena/images/%d/generate", id), url.Values{})
}

func (e *benchEnv) items(t *testing.T, id int64) []db.ImageBenchItem {
	t.Helper()
	items, err := db.ListImageBenchItems(e.f.db, id)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestBenchStartValidation(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	post := func(series string, llm, model int64) int {
		return e.do("POST", "/airena/images/start", url.Values{"series": {series}, "llm_id": {fmt.Sprint(llm)}, "model_id": {fmt.Sprint(model)}, "adult": {"1"}}).Code
	}
	a1111, err := db.CreateBackendProfile(e.f.db, db.BackendProfile{Name: "A1111", Kind: "image", Provider: "a1111", Model: "anime.safetensors", BaseURL: "http://a1111.test"})
	if err != nil {
		t.Fatal(err)
	}
	noAdult := e.do("POST", "/airena/images/start", url.Values{"series": {"nsfw"}, "llm_id": {fmt.Sprint(e.llm)}, "model_id": {fmt.Sprint(e.anime)}}).Code
	for name, code := range map[string]int{
		"bad series":     post("other", e.llm, e.anime),
		"missing llm":    post("sfw", 9999, e.anime),
		"missing model":  post("sfw", e.llm, 9999),
		"llm as model":   post("sfw", e.llm, e.llm),
		"nsfw non-anime": post("nsfw", e.llm, e.realist),
		"nsfw no adult":  noAdult,
		"image as llm":   post("sfw", e.anime, e.anime),
		"not comfyui":    post("sfw", e.llm, a1111),
	} {
		if code != 400 {
			t.Errorf("%s = %d, want 400", name, code)
		}
	}
	if runs, _ := db.ListImageBenchRuns(e.f.db); len(runs) != 0 {
		t.Fatalf("refused starts created %d runs", len(runs))
	}
	if blank, _ := e.h.loadBenchPage(0, false); len(blank.Models) != 2 || blank.Models[0].Provider != "comfyui" || blank.Models[1].Provider != "comfyui" {
		t.Fatalf("selection offers non-ComfyUI models: %+v", blank.Models)
	}
	e.start(t, "sfw", e.realist)
	e.start(t, "nsfw", e.anime)
}

func TestBenchDemoModeRefusesEverything(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	id := e.start(t, "sfw", e.anime)
	DemoMode = true
	defer func() { DemoMode = false }()
	for _, c := range [][2]string{{"GET", "/airena/images"}, {"GET", fmt.Sprintf("/airena/images/%d", id)}, {"GET", fmt.Sprintf("/airena/images/%d/export", id)},
		{"GET", "/airena/images/output/1"}, {"POST", "/airena/images/start"}, {"POST", fmt.Sprintf("/airena/images/%d/generate", id)},
		{"POST", fmt.Sprintf("/airena/images/%d/vote", id)}, {"POST", fmt.Sprintf("/airena/images/%d/delete", id)}} {
		if w := e.do(c[0], c[1], nil); w.Code != http.StatusForbidden || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s = %d cache %q", c[0], c[1], w.Code, w.Header().Get("Cache-Control"))
		}
	}
	if len(e.items(t, id)) != 0 || e.comfyHit() != 0 {
		t.Fatal("demo mode generated something")
	}
}

func TestBenchGetNeverGeneratesAndAutoNeedsNext(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	id := e.start(t, "sfw", e.anime)
	page, err := e.h.loadBenchPage(id, false)
	if err != nil || page.Auto || page.Total != len(benchCases("sfw")) || len(page.Items) != 0 {
		t.Fatalf("plain page = %+v, %v", page, err)
	}
	if page, _ = e.h.loadBenchPage(id, true); !page.Auto {
		t.Fatal("?next=1 on an empty run should auto-generate")
	}
	for _, p := range []string{fmt.Sprintf("/airena/images/%d", id), fmt.Sprintf("/airena/images/%d?next=1", id), "/airena/images"} {
		if w := e.do("GET", p, nil); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s = %d", p, w.Code)
		}
	}
	if e.comfyHit() != 0 || len(e.items(t, id)) != 0 {
		t.Fatal("a GET generated an image")
	}
	if w := e.do("GET", "/airena/images/999", nil); w.Code != 404 {
		t.Errorf("unknown run = %d", w.Code)
	}
	blank, err := e.h.loadBenchPage(0, false)
	if err != nil || len(blank.Models) != 2 || len(blank.LLMs) < 2 || len(blank.Runs) != 1 || len(blank.Items) != 0 {
		t.Fatalf("selection page = %+v, %v", blank, err)
	}

	// A pending vote and a stored error both turn Auto off.
	e.generate(id)
	if page, _ = e.h.loadBenchPage(id, true); page.Auto {
		t.Fatal("Auto with a pending vote")
	}
	itemID := e.items(t, id)[0].ID
	e.do("POST", fmt.Sprintf("/airena/images/%d/vote", id), url.Values{"item_id": {fmt.Sprint(itemID)}, "vote": {"1"}})
	if page, _ = e.h.loadBenchPage(id, true); !page.Auto {
		t.Fatal("Auto expected after voting")
	}
	db.SetImageBenchRunError(e.f.db, id, "boom")
	if page, _ = e.h.loadBenchPage(id, true); page.Auto || page.Error != "boom" {
		t.Fatalf("Auto with an error: %+v", page)
	}
}

func TestBenchGenerateOneItemWithPromptsAndStableSeed(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	var seeds []int64
	for range 2 {
		id := e.start(t, "sfw", e.anime)
		w := e.generate(id)
		if w.Code != 303 || w.Header().Get("Location") != fmt.Sprintf("/airena/images/%d", id) {
			t.Fatalf("generate = %d %q", w.Code, w.Header().Get("Location"))
		}
		items := e.items(t, id)
		if len(items) != 1 {
			t.Fatalf("items = %d, want 1", len(items))
		}
		it := items[0]
		c := benchCases("sfw")[0]
		if it.Seed != benchSeed("sfw", 0) || it.Style != c.Style || it.Context != c.Context || it.Vote != 0 {
			t.Fatalf("item = %+v", it)
		}
		for _, want := range []string{"Positive: ", "rooftop at dusk", c.Suffix, "Region 1: ", "Region 2: ", "swordswoman", "Negative: bad"} {
			if !strings.Contains(it.Prompt, want) {
				t.Errorf("prompt missing %q:\n%s", want, it.Prompt)
			}
		}
		if strings.Index(it.Prompt, "Negative: ") < strings.Index(it.Prompt, "Region 2: ") {
			t.Errorf("negative must come last:\n%s", it.Prompt)
		}
		seeds = append(seeds, it.Seed)
		if bodies := e.prompts(); !strings.Contains(bodies[len(bodies)-1], fmt.Sprintf(`"seed":%d`, it.Seed)) {
			t.Errorf("comfy request did not use seed %d", it.Seed)
		}
		// A second generate while the first image awaits a rating is a no-op.
		hits := e.comfyHit()
		if w := e.generate(id); w.Code != 303 || e.comfyHit() != hits || len(e.items(t, id)) != 1 {
			t.Fatal("generate with a pending vote must do nothing")
		}
	}
	if seeds[0] != seeds[1] {
		t.Fatalf("seeds differ across runs: %v", seeds)
	}
}

func TestBenchLLMRefusalStoresErrorWithoutImage(t *testing.T) {
	e := newBenchEnv(t, "{}")
	id := e.start(t, "sfw", e.anime)
	if w := e.generate(id); w.Code != 303 {
		t.Fatalf("generate = %d", w.Code)
	}
	page, _ := e.h.loadBenchPage(id, true)
	if page.Error == "" || page.Auto || len(page.Items) != 0 || e.comfyHit() != 0 {
		t.Fatalf("page = %+v, comfy hits %d", page, e.comfyHit())
	}
}

func TestBenchNSFWRefusedAtGenerate(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	id := e.start(t, "nsfw", e.anime)
	if _, err := e.f.db.Exec(`UPDATE image_bench_runs SET model_profile_id = ? WHERE id = ?`, e.realist, id); err != nil {
		t.Fatal(err)
	}
	e.generate(id)
	if page, _ := e.h.loadBenchPage(id, false); page.Error == "" || len(page.Items) != 0 || e.comfyHit() != 0 {
		t.Fatalf("page = %+v", page)
	}
}

func TestBenchConcurrentGenerateMakesOneItem(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	id := e.start(t, "sfw", e.anime)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); e.generate(id) }()
	}
	wg.Wait()
	if n := len(e.items(t, id)); n != 1 {
		t.Fatalf("items = %d, want 1", n)
	}
}

func TestBenchVoteValidationAndDoubleVote(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	id, other := e.start(t, "sfw", e.anime), e.start(t, "sfw", e.anime)
	e.generate(id)
	item := e.items(t, id)[0].ID
	vote := func(run int64, item int64, v string) int {
		return e.do("POST", fmt.Sprintf("/airena/images/%d/vote", run), url.Values{"item_id": {fmt.Sprint(item)}, "vote": {v}}).Code
	}
	for _, v := range []string{"0", "2", "", "x"} {
		if c := vote(id, item, v); c != 400 {
			t.Errorf("vote %q = %d", v, c)
		}
	}
	if c := vote(other, item, "1"); c != 400 {
		t.Errorf("foreign run vote = %d", c)
	}
	if c := vote(999, item, "1"); c != 404 {
		t.Errorf("unknown run vote = %d", c)
	}
	w := e.do("POST", fmt.Sprintf("/airena/images/%d/vote", id), url.Values{"item_id": {fmt.Sprint(item)}, "vote": {"-1"}})
	if w.Code != 303 || w.Header().Get("Location") != fmt.Sprintf("/airena/images/%d?next=1", id) {
		t.Fatalf("vote = %d %q", w.Code, w.Header().Get("Location"))
	}
	if c := vote(id, item, "1"); c != 400 {
		t.Errorf("double vote = %d", c)
	}
	if got := e.items(t, id)[0].Vote; got != -1 {
		t.Fatalf("vote = %d, want -1", got)
	}
}

func TestBenchExportOutputAndDelete(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	id := e.start(t, "sfw", e.anime)
	e.generate(id)
	item := e.items(t, id)[0]

	w := e.do("GET", fmt.Sprintf("/airena/images/%d/export", id), nil)
	body := w.Body.String()
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("export = %d %v", w.Code, w.Header())
	}
	var out struct{ Items []map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Items) != 1 {
		t.Fatalf("export JSON: %v %s", err, body)
	}
	for _, key := range []string{"context", "style", "prompt", "model", "llm", "seed", "vote", "created"} {
		if _, ok := out.Items[0][key]; !ok {
			t.Errorf("export missing %q", key)
		}
	}
	for _, bad := range []string{benchSecret, "secret-host", "scene-model.test", "iVBOR", "PNG", "image"} {
		if strings.Contains(body, bad) {
			t.Errorf("export contains %q: %s", bad, body)
		}
	}

	w = e.do("GET", fmt.Sprintf("/airena/images/output/%d", item.ID), nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !strings.HasPrefix(w.Body.String(), "\x89PNG") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("output = %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w := e.do("GET", "/airena/images/output/9999", nil); w.Code != 404 {
		t.Errorf("missing output = %d", w.Code)
	}

	w = e.do("POST", fmt.Sprintf("/airena/images/%d/delete", id), nil)
	if w.Code != 303 || w.Header().Get("Location") != "/airena/images" {
		t.Fatalf("delete = %d %q", w.Code, w.Header().Get("Location"))
	}
	if n := e.f.count(t, `SELECT COUNT(*) FROM image_bench_items`); n != 0 {
		t.Fatalf("%d items left after delete", n)
	}
	if w := e.do("POST", fmt.Sprintf("/airena/images/%d/delete", id), nil); w.Code != 404 {
		t.Errorf("second delete = %d", w.Code)
	}
}

func TestBenchPromptsExtraction(t *testing.T) {
	st := imagegen.Settings{Checkpoint: "x.safetensors", Family: "sd15", NegativePrompt: "bad", StyleSuffix: "style", Steps: 8, CFG: 7, Width: 512, Height: 512, Sampler: "euler", Scheduler: "normal", Seed: 5}
	scene := imagegen.Scene{Background: "bg", Characters: []imagegen.Character{{Appearance: "one", Position: "left"}, {Appearance: "two", Position: "right"}}}
	got := benchPrompts(imagegen.BuildWorkflow(scene, st))
	lines := strings.Split(got, "\n")
	if len(lines) != 6 || !strings.HasPrefix(lines[0], "Positive: ") || !strings.HasPrefix(lines[1], "Region 1: ") ||
		!strings.HasPrefix(lines[2], "Region 2: ") || !strings.HasPrefix(lines[3], "Refine 1: ") || !strings.Contains(lines[3], "one, bg") ||
		!strings.HasPrefix(lines[4], "Refine 2: ") || !strings.HasPrefix(lines[5], "Negative: bad") {
		t.Fatalf("prompts:\n%s", got)
	}
	if again := benchPrompts(imagegen.BuildWorkflow(scene, st)); again != got {
		t.Fatal("extraction is not deterministic")
	}
}

func TestBenchSkipAfterError(t *testing.T) {
	e := newBenchEnv(t, "{}")
	id := e.start(t, "sfw", e.anime)
	skipAt := func(index string) *httptest.ResponseRecorder {
		return e.do("POST", fmt.Sprintf("/airena/images/%d/skip", id), url.Values{"case_index": {index}})
	}
	skip := func() *httptest.ResponseRecorder { return skipAt(fmt.Sprint(len(e.items(t, id)))) }
	if w := skip(); w.Code != 400 || len(e.items(t, id)) != 0 {
		t.Fatalf("skip without an error = %d", w.Code)
	}
	e.generate(id)
	for _, bad := range []string{"", "x", "-1", "1"} {
		if w := skipAt(bad); w.Code != 400 || len(e.items(t, id)) != 0 {
			t.Fatalf("skip with case_index %q = %d", bad, w.Code)
		}
	}
	w := skip()
	if w.Code != 303 || w.Header().Get("Location") != fmt.Sprintf("/airena/images/%d?next=1", id) {
		t.Fatalf("skip = %d %q", w.Code, w.Header().Get("Location"))
	}
	items := e.items(t, id)
	if len(items) != 1 || !items[0].Skipped || items[0].Vote != 0 || items[0].CaseIndex != 0 || items[0].SkipReason == "" ||
		items[0].Seed != benchSeed("sfw", 0) || !strings.Contains(items[0].Settings, `"Steps":4`) {
		t.Fatalf("skipped item = %+v", items)
	}
	if strings.Contains(items[0].SkipReason, benchSecret) {
		t.Fatalf("skip reason leaks the key: %q", items[0].SkipReason)
	}
	if page, _ := e.h.loadBenchPage(id, true); !page.Auto || page.Error != "" || !page.Items[0].Skipped {
		t.Fatalf("a skipped case must not block the series: %+v", page)
	}
	if w := skip(); w.Code != 400 || len(e.items(t, id)) != 1 {
		t.Fatalf("second skip without a new error = %d", w.Code)
	}
	vote := e.do("POST", fmt.Sprintf("/airena/images/%d/vote", id), url.Values{"item_id": {fmt.Sprint(items[0].ID)}, "vote": {"1"}})
	if vote.Code != 400 {
		t.Fatalf("vote on a skipped case = %d", vote.Code)
	}
	if w := e.do("GET", fmt.Sprintf("/airena/images/output/%d", items[0].ID), nil); w.Code != 404 {
		t.Fatalf("skipped case served an image: %d", w.Code)
	}
	var out struct{ Items []map[string]any }
	json.Unmarshal(e.do("GET", fmt.Sprintf("/airena/images/%d/export", id), nil).Body.Bytes(), &out)
	if len(out.Items) != 1 || out.Items[0]["skipped"] != true || out.Items[0]["skip_reason"] == "" || out.Items[0]["settings"] == nil {
		t.Fatalf("export = %+v", out.Items)
	}
	// The next case runs after the skip.
	e.generate(id)
	if items := e.items(t, id); len(items) != 1 {
		t.Fatalf("refused scene stored %d items", len(items))
	}
	// A stale tab still showing case 0's error cannot skip case 1's new error.
	if w := skipAt("0"); w.Code != 400 || len(e.items(t, id)) != 1 {
		t.Fatalf("replayed skip of case 0 after a new error = %d", w.Code)
	}
	if w := skipAt("1"); w.Code != 303 || len(e.items(t, id)) != 2 || e.items(t, id)[1].CaseIndex != 1 {
		t.Fatalf("skip of the second case = %d", w.Code)
	}
	if w := skipAt("1"); w.Code != 400 || len(e.items(t, id)) != 2 {
		t.Fatalf("replayed skip of case 1 = %d", w.Code)
	}
}

func TestBenchSeedDeterministicAndJSSafe(t *testing.T) {
	const maxSafe = 1<<53 - 1 // JavaScript Number.MAX_SAFE_INTEGER
	seen := map[int64]bool{}
	for _, series := range []string{"sfw", "nsfw"} {
		for i := range benchCases(series) {
			s := benchSeed(series, i)
			if s < 0 || s > maxSafe || s != benchSeed(series, i) || int64(float64(s)) != s {
				t.Fatalf("benchSeed(%s, %d) = %d", series, i, s)
			}
			seen[s] = true
		}
	}
	if len(seen) != len(benchCases("sfw"))+len(benchCases("nsfw")) {
		t.Fatalf("seeds collide: %v", seen)
	}
}

func TestBenchFullSeriesAlternatingVotesEnds(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	id := e.start(t, "sfw", e.anime)
	total := len(benchCases("sfw"))
	if total != 8 {
		t.Fatalf("sfw series has %d cases, want 8", total)
	}
	for i := range total {
		if w := e.generate(id); w.Code != 303 {
			t.Fatalf("generate %d = %d", i, w.Code)
		}
		items := e.items(t, id)
		if len(items) != i+1 || items[i].CaseIndex != i {
			t.Fatalf("after generate %d: %d items", i, len(items))
		}
		vote := []string{"1", "-1"}[i%2]
		if w := e.do("POST", fmt.Sprintf("/airena/images/%d/vote", id), url.Values{"item_id": {fmt.Sprint(items[i].ID)}, "vote": {vote}}); w.Code != 303 {
			t.Fatalf("vote %d = %d", i, w.Code)
		}
	}
	if page, _ := e.h.loadBenchPage(id, true); page.Auto || page.Error != "" || len(page.Items) != total {
		t.Fatalf("finished series page = %+v", page)
	}
	hits := e.comfyHit()
	if w := e.generate(id); w.Code != 303 || e.comfyHit() != hits || len(e.items(t, id)) != total || hits != total {
		t.Fatalf("9th generate: code %d, comfy %d -> %d", w.Code, hits, e.comfyHit())
	}
	var out struct {
		Series string
		Items  []struct {
			Vote    int
			Seed    int64
			Skipped bool
		}
	}
	if err := json.Unmarshal(e.do("GET", fmt.Sprintf("/airena/images/%d/export", id), nil).Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Series != "sfw" || len(out.Items) != total {
		t.Fatalf("export = %+v", out)
	}
	for i, it := range out.Items {
		if want := 1 - 2*(i%2); it.Vote != want || it.Skipped || it.Seed != benchSeed("sfw", i) {
			t.Fatalf("export item %d = %+v", i, it)
		}
	}
}

func TestBenchSceneWithoutCharacterRetriedThenReported(t *testing.T) {
	e := newBenchEnv(t, `{"background":"empty rooftop at dusk","characters":[]}`)
	id := e.start(t, "sfw", e.anime)
	e.generate(id)
	page, _ := e.h.loadBenchPage(id, false)
	if e.llmCalls() != 2 || e.comfyHit() != 0 || len(page.Items) != 0 || !strings.Contains(page.Error, "no usable prompt") {
		t.Fatalf("calls %d, comfy %d, page %+v", e.llmCalls(), e.comfyHit(), page)
	}
}

func TestBenchRefusesProfileChangedToAnotherModel(t *testing.T) {
	e := newBenchEnv(t, benchScene)
	id := e.start(t, "sfw", e.anime)
	if _, err := e.f.db.Exec(`UPDATE backend_profiles SET model = 'real.safetensors' WHERE id = ?`, e.anime); err != nil {
		t.Fatal(err)
	}
	e.generate(id)
	page, _ := e.h.loadBenchPage(id, false)
	if e.llmCalls() != 0 || e.comfyHit() != 0 || len(page.Items) != 0 || !strings.Contains(page.Error, "changed") {
		t.Fatalf("calls %d, comfy %d, page %+v", e.llmCalls(), e.comfyHit(), page)
	}
}
