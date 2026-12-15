package airena

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

func shipped(t *testing.T) []Scenario {
	t.Helper()
	scenarios, err := LoadScenarios(filepath.Join("../..", ScenarioDir))
	if err != nil || len(scenarios) != 6 {
		t.Fatalf("loaded %d: %v", len(scenarios), err)
	}
	return scenarios
}

func TestScenarios(t *testing.T) {
	for _, s := range shipped(t) {
		if len(s.Turns) < 6 || len(s.Turns) > 10 {
			t.Fatal(s.ID)
		}
		if s.ID == "long-context-en" {
			n := 0
			for _, turn := range s.Turns[:len(s.Turns)-1] {
				n += utf8.RuneCountInString(turn.User)
			}
			if n < 8192*4 {
				t.Fatal(n)
			}
		}
	}
	dir := t.TempDir()
	good, err := os.ReadFile(filepath.Join("../..", ScenarioDir, "memory-en.json"))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"good.json": good, "syntax.json": []byte("{"), "bad.json": []byte(strings.ReplaceAll(string(good), `"recall"`, `"unknown"`))} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := LoadScenarios(dir)
	if len(got) != 1 || err == nil || !strings.Contains(err.Error(), "syntax.json") || !strings.Contains(err.Error(), "bad.json") {
		t.Fatal(got, err)
	}
}

func TestScores(t *testing.T) {
	checks := []Check{{Kind: "recall", Any: []string{"elodie"}}, {Kind: "forbid", Any: []string{"epee"}}, {Kind: "require", Any: []string{"café", "tea"}}, {Kind: "speakers", Allowed: []string{"Jo"}}}
	a := db.Reply{Text: "Jo: Élodie prend un café et son épée.", Tokens: 2, TotalMS: 1000, TTFTMS: 12}
	b := db.Reply{Text: "Jo: Nothing.", GuardHit: true, Tokens: 30, TotalMS: 1000, TTFTMS: 22}
	a.Checks = evaluate(a, checks, "Sam", "fr")
	b.Checks = evaluate(b, checks, "Sam", "fr")
	s := Score([]db.Reply{a, b})
	if s.Autonomy.Points != 7.5 || s.Memory.Points != 5 || s.Lore.Points != 5 || s.NPCs.Points != 2.5 || s.Language != nil || s.Speed.Points != 2.5 || s.MedianTTFT != 17 || s.AutomaticTotal != 22.5 || s.AutomaticMax != 45 {
		t.Fatalf("%+v", s)
	}
	if a.Checks[2].Passed || !a.Checks[3].Passed {
		t.Fatal(a.Checks)
	}
	for _, label := range []string{"Sam", "Unknown", "**Sam**", "You"} {
		if speakersAllowed("Jo: Hello\n"+label+": Hello", "Sam", []string{"Jo", "Sam"}) {
			t.Fatal(label)
		}
	}
	for tokens, want := range map[int]float64{1: 0, 16: 2.5, 35: 5} {
		r := db.Reply{Tokens: tokens, TotalMS: 1000, Text: strings.Repeat("The lighthouse keeper went down to the shore to find the letter she had hidden in the sand. ", 4)}
		r.Checks = evaluate(r, nil, "Sam", "fr")
		score := Score([]db.Reply{r})
		if score.Speed.Points != want || score.Language == nil || score.Language.Points != 0 || score.Memory != nil || score.AutomaticMax != 25 {
			t.Fatal(score)
		}
		if !evaluate(r, nil, "Sam", "en")[1].Passed {
			t.Fatal("English missed")
		}
	}
}

// Use the real request encoder and SSE parser without opening a listening socket.
type backend func(*http.Request) (*http.Response, error)

func (b backend) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	return b(r)
}
func fake(t *testing.T, b backend) {
	old := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: b}
	t.Cleanup(func() { http.DefaultClient = old })
}
func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	d, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
func wait(t *testing.T, d *sql.DB, id int64) db.Run {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := Status(id); !ok {
			break
		}
		if time.Now().After(deadline) {
			Cancel(id)
			t.Fatal("timeout")
		}
		time.Sleep(time.Millisecond)
	}
	r, err := db.GetRun(d, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestManagedRun(t *testing.T) {
	d := openDB(t, filepath.Join(t.TempDir(), "bench.db"))
	var s Scenario
	for _, item := range shipped(t) {
		if item.ID == "strict-lore-fr" {
			s = item
		}
	}
	s.Turns = []Turn{{User: "Le garde ?", Checks: []Check{{Kind: "recall", Any: []string{"elodie"}}}}, {User: "Encore ?"}}
	p := db.BackendProfile{Name: "Test", BaseURL: "http://fake/v1", Model: "demo", ModelParams: map[string]float64{"context_size": 100}}
	fake(t, func(r *http.Request) (*http.Response, error) {
		var req struct{ Messages []llmclient.Message }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		m := req.Messages
		if r.URL.Path != "/v1/chat/completions" || len(m) < 4 || !strings.Contains(m[0].Content, "arbalètes") || !strings.Contains(m[0].Content, "Respond only") || m[2].Content != s.Characters[0].FirstMessage {
			return nil, fmt.Errorf("wrong prompt: %v", m)
		}
		text := "Narrator: Élodie arrive.\nMaël: non"
		if m[len(m)-1].Content == "Encore ?" {
			if len(m) != 6 || m[4].Content != "Élodie arrive." {
				return nil, fmt.Errorf("wrong history: %v", m)
			}
			text = "Au revoir."
		}
		body := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"length\"}],\"usage\":{\"completion_tokens\":17}}\n\ndata: [DONE]\n", text)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	id, err := Start(d, p, 8192, s, "{{lorebook}} {{characters}}")
	if err != nil {
		t.Fatal(err)
	}
	r := wait(t, d, id)
	if r.Status != "done" || len(r.Replies) != 2 || r.FinishedAt == nil || r.ContextSize != 8192 || p.ModelParams["context_size"] != 100 {
		t.Fatal(r)
	}
	a, b := r.Replies[0], r.Replies[1]
	if !a.GuardHit || a.FinishReason != "stop" || a.Text != "Élodie arrive." || b.GuardHit || b.Tokens != 17 || b.FinishReason != "length" || b.Turn != 2 {
		t.Fatal(a, b)
	}
	var scores Scores
	if err := json.Unmarshal([]byte(r.Scores), &scores); err != nil || scores.Memory.Points != 10 || scores.Autonomy.Points != 7.5 {
		t.Fatal(r.Scores, err)
	}
	runs, err := db.ListRuns(d)
	if err != nil || len(runs) != 1 || runs[0].ID != id {
		t.Fatal(runs, err)
	}
	if err := db.DeleteRun(d, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetRun(d, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestCancel(t *testing.T) {
	d := openDB(t, filepath.Join(t.TempDir(), "bench.db"))
	s := shipped(t)[0]
	p := db.BackendProfile{BaseURL: "http://fake"}
	streaming := make(chan struct{})
	fake(t, func(r *http.Request) (*http.Response, error) {
		reader, writer := io.Pipe()
		go func() {
			fmt.Fprintln(writer, `data: {"choices":[{"delta":{"content":"Hello"}}]}`)
			close(streaming)
			<-r.Context().Done()
			writer.CloseWithError(r.Context().Err())
		}()
		return &http.Response{StatusCode: 200, Body: reader}, nil
	})
	id, err := Start(d, p, 4096, s, "")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-streaming:
	case <-time.After(5 * time.Second):
		Cancel(id)
		t.Fatal("no stream")
	}
	if progress, ok := Status(id); !ok || progress.Turn != 1 || progress.Total != len(s.Turns) {
		t.Fatal(progress)
	}
	if _, err := Start(d, p, 4096, s, ""); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if _, err := Run(t.Context(), p, 4096, s.ID, "", nil); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if Cancel(id+1) || !Cancel(id) {
		t.Fatal("cancel")
	}
	if r := wait(t, d, id); r.Status != "cancelled" || len(r.Replies) != 0 {
		t.Fatal(r)
	}
}

func TestRestartAndFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bench.db")
	d := openDB(t, path)
	id, err := db.CreateRun(d, db.Run{})
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	d = openDB(t, path)
	if r, err := db.GetRun(d, id); err != nil || r.Status != "failed" || r.FinishedAt == nil {
		t.Fatal(r, err)
	}
	fake(t, func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })
	s := shipped(t)[0]
	p := db.BackendProfile{BaseURL: "http://fake"}
	id, err = Start(d, p, 4096, s, "")
	if err != nil {
		t.Fatal(err)
	}
	if r := wait(t, d, id); r.Status != "failed" || !strings.Contains(r.Error, "offline") {
		t.Fatal(r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, p, 4096, s.ID, "", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRunGuardsAndProgress(t *testing.T) {
	t.Chdir("../..")
	calls := 0
	fake(t, func(r *http.Request) (*http.Response, error) {
		calls++
		text := "A real sentence."
		switch calls {
		case 1:
			text = "June: I'll do it."
		case 3:
			text += strings.Repeat("World: ", 8)
		}
		body := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n", text)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	turns := 0
	result, err := Run(t.Context(), db.BackendProfile{BaseURL: "http://fake"}, 4096, "autonomy-trap-en", "", func(p Progress) {
		turns++
		if p.Turn != turns || p.Total != 7 {
			t.Fatal(p)
		}
	})
	if err != nil || turns != 7 || calls != 8 || len(result.Replies) != 7 {
		t.Fatal(err, turns, calls)
	}
	a, b := result.Replies[0], result.Replies[1]
	if !a.GuardHit || a.Text != "A real sentence." || b.FinishReason != "repetition" || b.Text != a.Text || result.Replies[2].Tokens != 4 || result.Scores.Autonomy.Passed != 6 {
		t.Fatal(result)
	}
}

func TestQueue(t *testing.T) {
	d := openDB(t, filepath.Join(t.TempDir(), "queue.db"))
	s := shipped(t)[0]
	s.Turns = s.Turns[:1]
	calls := make(chan string, 4)
	fake(t, func(r *http.Request) (*http.Response, error) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		calls <- req.Model
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	var jobs []Request
	for _, m := range []string{"a", "b", "c", "d", "e"} {
		jobs = append(jobs, Request{Profile: db.BackendProfile{Model: m, BaseURL: "http://fake"}, Size: 4096, Scenario: s})
	}
	if err := Enqueue(d, jobs); err != nil {
		t.Fatal(err)
	}
	defer CancelAll()
	for i, want := range []string{"a", "c", "d"} {
		select {
		case got := <-calls:
			if got != want {
				t.Fatal(got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timeout")
		}
		current, pending := Queue()
		if i == 0 && (len(pending) != 4 || !Cancel(pending[0].ID)) {
			t.Fatal(pending)
		}
		if len(calls) != 0 {
			t.Fatal("overlapping runs")
		}
		if want == "d" {
			CancelAll()
		} else if !Cancel(current.ID) {
			t.Fatal(current)
		}
		if r := wait(t, d, current.ID); r.Status != "cancelled" {
			t.Fatal(r)
		}
	}
	if runs, err := db.ListRuns(d); err != nil || len(runs) != 3 {
		t.Fatal(runs, err)
	}
}

func TestAggregate(t *testing.T) {
	a := Score([]db.Reply{{Tokens: 2, TotalMS: 1000, TTFTMS: 10, Checks: []db.CheckResult{{Kind: "recall", Passed: true}}}})
	b := Score([]db.Reply{{Tokens: 30, TotalMS: 1000, TTFTMS: 20, Checks: []db.CheckResult{{Kind: "recall"}, {Kind: "recall"}, {Kind: "recall"}}}})
	s := Aggregate([]Scores{a, b})
	if s.Memory.Points != 2.5 || s.Lore != nil || s.MedianTPS != 16 || s.MedianTTFT != 15 || s.AutomaticTotal != 5 || s.AutomaticMax != 15 {
		t.Fatal(s)
	}
}
