package web

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/airena"
	"github.com/Lord-ZuzurNC/AIvalon/internal/catalogue"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
)

func TestLoadedContext(t *testing.T) {
	for raw, want := range map[string]int{`{"args":["x","--ctx-size","8192"]}`: 8192, `{}`: 0, `{"args":["--ctx-size"]}`: 0, `{"args":["--ctx-size","-1"]}`: 0, `{"args":false}`: 0, `{"args":["--ctx-size","bad"]}`: 0} {
		if got := loadedContext([]byte(raw)); got != want {
			t.Errorf("%s: %d", raw, got)
		}
	}
}

func TestAIrena(t *testing.T) {
	t.Chdir("../..")
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err = d.Exec("DELETE FROM backend_profiles"); err != nil {
		t.Fatal(err)
	}
	id, err := db.CreateBackendProfile(d, db.BackendProfile{Name: "Local", Kind: "llm", BaseURL: "http://fake", Model: "original"})
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	release := make(chan struct{})
	http.DefaultTransport = replyTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"data":[{"id":"small","status":{"args":["--ctx-size","4096"]}},{"id":"large"}]}`
		if r.URL.Path != "/models" {
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			body = "data: {\"choices\":[{\"delta\":{\"content\":\"A real sentence.\"}}]}\n"
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	h := SettingsHandlers{DB: d}
	w := httptest.NewRecorder()
	h.AIrena(w, httptest.NewRequest("GET", "/airena", nil))
	for _, v := range []string{"small", "large", "Loaded with 4K", "memory-en"} {
		if !strings.Contains(w.Body.String(), v) {
			t.Fatal(v, w.Code)
		}
	}
	form := url.Values{"model": {fmt.Sprintf("%d:small", id), fmt.Sprintf("%d:large", id)}, "size": {"4096", "8192"}, "scenario": {"memory-en", "memory-fr"}, "language": {"en"}}
	r := httptest.NewRequest("POST", "/airena/start", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	h.AIrenaStart(w, r)
	current, pending := airena.Queue()
	close(release)
	defer airena.CancelAll()
	if current.ID == 0 || len(pending) != 2 || !strings.Contains(w.Body.String(), "every 2s") {
		t.Fatal(current, pending, w.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for j, _ := airena.Queue(); j.ID != 0; j, _ = airena.Queue() {
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(time.Millisecond)
	}
	runs, err := db.ListRuns(d)
	if err != nil || len(runs) != 3 {
		t.Fatal(err, runs)
	}
	for _, run := range runs {
		if run.Status != "done" || run.Language != "en" || run.Model == "original" {
			t.Fatal(run)
		}
	}
	w = httptest.NewRecorder()
	h.AIrenaProgress(w, httptest.NewRequest("GET", "/airena/progress?current=1", nil))
	if strings.Contains(w.Body.String(), "every 2s") || !strings.Contains(w.Body.String(), "Automatic total") || !strings.Contains(w.Body.String(), "width:") || !strings.Contains(w.Body.String(), "hx-swap-oob") {
		t.Fatal(w.Body.String())
	}
	r = httptest.NewRequest("GET", "/airena/runs/1", nil)
	r.SetPathValue("id", fmt.Sprint(current.ID))
	w = httptest.NewRecorder()
	h.AIrenaRun(w, r)
	if !strings.Contains(w.Body.String(), "A real sentence.") {
		t.Fatal(w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `id="arena-delete-dialog"`) ||
		!strings.Contains(w.Body.String(), `class="secondary" autofocus`) ||
		!strings.Contains(w.Body.String(), `class="button-danger"`) {
		t.Fatal("run page is missing shared confirmation controls")
	}
	action := fmt.Sprintf("/airena/runs/%d/delete", current.ID)
	r = httptest.NewRequest(http.MethodPost, action, nil)
	r.SetPathValue("id", fmt.Sprint(current.ID))
	w = httptest.NewRecorder()
	h.AIrenaDelete(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Delete this run and all its replies?") {
		t.Fatalf("unconfirmed delete returned %d without a confirmation page", w.Code)
	}
	if _, err := db.GetRun(d, current.ID); err != nil {
		t.Fatalf("unconfirmed request removed the run: %v", err)
	}

	r = httptest.NewRequest(http.MethodPost, action, strings.NewReader("confirm=1"))
	r.SetPathValue("id", fmt.Sprint(current.ID))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	h.AIrenaDelete(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/airena#results" {
		t.Fatalf("confirmed delete returned %d, Location %q", w.Code, w.Header().Get("Location"))
	}
	if runs, err := db.ListRuns(d); err != nil || len(runs) != 2 {
		t.Fatal(err, runs)
	}
}

func TestArenaScorePresentation(t *testing.T) {
	for _, tt := range []struct {
		points  float64
		maximum int
		want    float64
	}{
		{0, 0, 0},
		{1, 0, 0},
		{1, -2, 0},
		{-1, 10, 0},
		{math.NaN(), 10, 0},
		{2.5, 10, 25},
		{15, 10, 100},
	} {
		if got := arenaBarWidth(tt.points, tt.maximum); got != tt.want {
			t.Errorf("arenaBarWidth(%g, %d) = %g, want %g", tt.points, tt.maximum, got, tt.want)
		}
	}
	for elapsed, want := range map[time.Duration]string{
		-time.Second:                          "00:00",
		59 * time.Second:                      "00:59",
		83*time.Second + 500*time.Millisecond: "01:23",
		time.Hour:                             "60:00",
	} {
		if got := arenaElapsed(elapsed); got != want {
			t.Errorf("arenaElapsed(%v) = %q, want %q", elapsed, got, want)
		}
	}
	run := db.Run{Judge: `{"profile":"A","model":"X","coherence":{"score":8,"reason":"ok"},"fidelity":{"score":7,"reason":"ok"},"creativity":{"score":9,"reason":"ok"}}`}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/airena/runs/1", nil)
	render(w, r, arenaDetail(run, nil, nil))
	for _, want := range []string{"16/20", "10.5/15", "9/10"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("detail is missing weighted grade %s", want)
		}
	}
}

func TestGroupRuns(t *testing.T) {
	good := db.Run{Model: "a", Language: "en", ContextSize: 4096, Status: "done", Scores: `{"memory":{"passed":1,"total":1}}`}
	bad := good
	bad.Scores = `{"memory":{"passed":0,"total":3}}`
	other := good
	other.Language = "fr"
	partial := good
	partial.Status = "cancelled"
	groups := groupRuns([]db.Run{good, bad, other, partial})
	if len(groups) != 2 || groups[0].Percent != 100 || groups[1].Percent != 25 || len(groups[1].Runs) != 3 || groups[1].Scores.AutomaticMax != 10 {
		t.Fatal(groups)
	}
}

func TestJudgeGroups(t *testing.T) {
	r := db.Run{Status: "done", Scores: `{"memory":{"passed":1,"total":1}}`, Judge: `{"profile":"A","model":"X","coherence":{"score":8,"reason":"ok"},"fidelity":{"score":6,"reason":"ok"},"creativity":{"score":9,"reason":"ok"}}`}
	other := r
	other.Judge = strings.Replace(strings.Replace(r.Judge, "X", "Y", 1), "8", "4", 1)
	blank := r
	blank.Judge = ""
	g := groupRuns([]db.Run{r, other, blank})[0]
	if g.Judge == nil || g.Judge.Name != airena.MixedJudgesName || g.Judge.Coherence != 12 || g.Total == nil || *g.Total != 40 {
		t.Fatal(g)
	}
}

func TestAIrenaJudgeAndReference(t *testing.T) {
	t.Chdir("../..")
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err = d.Exec("DELETE FROM backend_profiles"); err != nil {
		t.Fatal(err)
	}
	id, err := db.CreateBackendProfile(d, db.BackendProfile{Name: "Expert", Kind: "llm", BaseURL: "http://fake"})
	if err != nil {
		t.Fatal(err)
	}
	h := SettingsHandlers{DB: d, Catalogue: catalogue.Catalogue{Models: []catalogue.Model{{ID: "bard", Name: "Bard"}}}}
	add := func(status string) int64 {
		rid, err := db.CreateRun(d, db.Run{ScenarioID: "memory-en", ScenarioTitle: "Memory", Language: "en", Model: "Bard-Q4_K_M.gguf", ContextSize: 4096})
		if err != nil {
			t.Fatal(err)
		}
		if err = db.AddReply(d, db.Reply{RunID: rid, Turn: 1, Text: "SECRET transcript"}); err != nil {
			t.Fatal(err)
		}
		if err = db.FinishRun(d, rid, status, "", airena.Scores{Memory: &airena.Criterion{Passed: 1, Total: 1}}); err != nil {
			t.Fatal(err)
		}
		return rid
	}
	first, second, failed := add("done"), add("done"), add("failed")
	unjudged := httptest.NewRecorder()
	h.AIrenaExport(unjudged, httptest.NewRequest("GET", "/airena/export", nil))
	if !strings.Contains(unjudged.Body.String(), `"judge": null`) {
		t.Fatal(unjudged.Body.String())
	}
	const grades = `{"coherence":{"score":8,"reason":"logical"},"fidelity":{"score":6,"reason":"consistent"},"creativity":{"score":9,"reason":"fresh"}}`
	var j airena.Judgement
	if err = json.Unmarshal([]byte(grades), &j); err != nil {
		t.Fatal(err)
	}
	j.Profile, j.Model = "Expert", "critic"
	if err = db.SaveJudgement(d, first, j); err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	calls := 0
	http.DefaultTransport = replyTestTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"data":[{"id":"critic"}]}`
		if r.URL.Path != "/models" {
			calls++
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req["temperature"] != float64(0) || req["max_tokens"] != float64(600) || !strings.Contains(fmt.Sprint(req["messages"]), "SECRET transcript") {
				t.Errorf("request: %v %v", req, err)
			}
			output := "garbage"
			if calls > 2 {
				output = grades
			}
			body = fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n", output)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	submit := func() {
		form := url.Values{"judge": {fmt.Sprintf("%d:critic", id)}}
		r := httptest.NewRequest("POST", "/airena/judge", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.AIrenaJudge(w, r)
		deadline := time.Now().Add(5 * time.Second)
		for job, _ := airena.Queue(); job.ID != 0; job, _ = airena.Queue() {
			if time.Now().After(deadline) {
				airena.CancelAll()
				t.Fatal("judge timeout")
			}
			time.Sleep(time.Millisecond)
		}
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	submit()
	run, err := db.GetRun(d, second)
	if result := airena.ReadJudgement(run.Judge); err != nil || calls != 2 || result == nil || result.Error == "" || run.Status != "done" {
		t.Fatal(calls, run, err)
	}
	submit()
	submit()
	run, err = db.GetRun(d, failed)
	if err != nil || run.Judge != "" || calls != 3 {
		t.Fatal(calls, run, err)
	}
	w := httptest.NewRecorder()
	h.AIrenaExport(w, httptest.NewRequest("GET", "/airena/export", nil))
	data := w.Body.String()
	for _, want := range []string{`"version": 2`, `"exported_at":`, `"machine": {`, `"model": "Bard-Q4_K_M.gguf"`, `"context_size": 4096`, `"language": "en"`, `"coherence"`} {
		if !strings.Contains(data, want) {
			t.Fatalf("missing %s in %s", want, data)
		}
	}
	if strings.Contains(data, "SECRET") || strings.Count(data, `"run_id"`) != 2 || !strings.Contains(w.Header().Get("Content-Disposition"), "airena-results.json") {
		t.Fatal(data)
	}
	// Our reference file is an export with a known machine.
	var file airena.ResultsFile
	if err = json.Unmarshal(w.Body.Bytes(), &file); err != nil {
		t.Fatal(err)
	}
	for i := range file.Results {
		file.Results[i].Machine = machine.Specs{GPU: "Test GPU", VRAMGB: 12}
	}
	ref, _ := json.Marshal(file)
	path := t.TempDir() + "/reference.json"
	if err = os.WriteFile(path, ref, 0600); err != nil {
		t.Fatal(err)
	}
	if err = h.LoadReference(path); err != nil {
		t.Fatal(err)
	}
	check := func(handler http.HandlerFunc, path, want string, visible bool) {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), want) != visible {
			t.Errorf("%s visibility of %q, status %d", path, want, w.Code)
		}
	}
	check(h.AIrena, "/airena", "Measured on Test GPU 12 GB", true)
	check(h.ModelCard, "/settings/model-card?model=Bard", "44.0 / 95 · 4K · English", true)
	check(h.ModelCatalogue, "/settings/models", "44.0 / 95 · 4K · English", true)
	if err = os.WriteFile(path, []byte(`{"version":2,"results":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err = h.LoadReference(path); err != nil {
		t.Fatal(err)
	}
	check(h.AIrena, "/airena", "Test GPU", false)
	check(h.AIrena, "/airena", "No reference results yet.", true)
	if err = os.WriteFile(path, []byte(`{"version":1,"machine":"","results":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if h.LoadReference(path) == nil {
		t.Fatal("version 1 accepted")
	}
}
