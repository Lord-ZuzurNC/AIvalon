package web

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestSummaryControls(t *testing.T) {
	h, id := newReplyTestChat(t, nil)
	mux := http.NewServeMux()
	h.RegisterSummaryRoutes(mux)
	post := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", fmt.Sprintf("/chat/%d/summary%s", id, path), strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := post("/rebuild", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Everything still fits") {
		t.Fatal(w)
	}
	if w := post("/auto", "summary_auto=false"); w.Code != 204 {
		t.Fatal(w)
	}
	s, err := db.GetSession(h.DB, nil, id)
	if err != nil || s.SummaryAuto {
		t.Fatal(s, err)
	}
	if ok, err := db.SaveSummary(h.DB, nil, s, "new", 1); err != nil || !ok {
		t.Fatal(err)
	}
	if w := post("", "summary_until_id=0&summary=old"); w.Code != 409 || !strings.Contains(w.Body.String(), "reload to see it") {
		t.Fatal(w)
	}
	status := httptest.NewRecorder()
	mux.ServeHTTP(status, httptest.NewRequest("GET", fmt.Sprintf("/chat/%d/summary/status", id), nil))
	if status.Code != 200 || strings.TrimSpace(status.Body.String()) != `{"running":false,"summary":"new","until":1}` {
		t.Fatal(status)
	}
	if ok, err := db.SaveSummary(h.DB, nil, s, "late", 2); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestSummaryJob(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(fmt.Sprint(edit), func(t *testing.T) {
			started := make(chan string, 1)
			release := make(chan struct{})
			h, id := newReplyTestChat(t, func(r *http.Request) (*http.Response, error) {
				b, _ := io.ReadAll(r.Body)
				started <- string(b)
				<-release
				w := httptest.NewRecorder()
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Summary: Updated\"}}]}\n\ndata: [DONE]\n\n")
				return w.Result(), nil
			})
			s, _ := db.GetSession(h.DB, nil, id)
			if !s.SummaryAuto {
				t.Fatal("default off")
			}
			if ok, err := db.SaveSummary(h.DB, nil, s, "Before", 1); err != nil || !ok {
				t.Fatal(err)
			}
			s, _ = db.GetSession(h.DB, nil, id)
			p, _ := db.GetBackendProfile(h.DB, s.BackendProfileID)
			job := summaryJob{session: s, profile: p, persona: db.Persona{Name: "Sam"}, budget: 4000, language: "en", dropped: 2, history: []db.ChatMessage{{ID: 1, Content: "covered"}, {ID: 2, Role: "image"}, {ID: 3, Role: "user", Content: "event"}, {ID: 4, Content: "retained"}}}
			if !h.startSummary(job) {
				t.Fatal("skipped")
			}
			select {
			case b := <-started:
				if !strings.Contains(b, "Sam: event") || !strings.Contains(b, "Before") || strings.Contains(b, "covered") || strings.Contains(b, "retained") || !strings.Contains(b, `"max_tokens":700`) {
					t.Error(b)
				}
			case <-time.After(3 * time.Second):
				close(release)
				t.Fatal("no request")
			}
			if h.startSummary(job) {
				t.Error("duplicate")
			}
			if edit {
				if err := db.UpdateSessionSummary(h.DB, nil, id, "manual"); err != nil {
					t.Error(err)
				}
			}
			close(release)
			for deadline := time.Now().Add(3 * time.Second); h.summaryRunning(id); {
				if time.Now().After(deadline) {
					t.Fatal("timeout")
				}
				time.Sleep(time.Millisecond)
			}
			got, err := db.GetSession(h.DB, nil, id)
			if err != nil || edit && (got.Summary != "manual" || got.SummaryUntilID != 1) || !edit && (got.Summary != "Before\n\nUpdated" || got.SummaryUntilID != 3) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestSummaryTrimNotice(t *testing.T) {
	for _, auto := range []bool{false, true} {
		var out strings.Builder
		if err := ContextTrimNotice(2, false, auto).Render(t.Context(), &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "2 older messages are kept as a summary") != auto || strings.Contains(out.String(), "2 earlier messages were left out") == auto {
			t.Fatal(out.String())
		}
	}
}

func TestSummaryAfterSavedReply(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(summaryTestBackend))
	defer server.Close()
	testSavedReply(t, server.URL)
}

func TestSummaryInMemoryReply(t *testing.T) {
	client := http.DefaultClient
	defer func() { http.DefaultClient = client }()
	http.DefaultClient = &http.Client{Transport: replyTestTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		summaryTestBackend(w, r)
		return w.Result(), nil
	})}
	testSavedReply(t, "http://backend.test")
}

func summaryTestBackend(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	token := "A reply."
	if strings.Contains(string(b), "running summary") {
		token = "Summary: A memory."
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", token)
}

func testSavedReply(t *testing.T, backend string) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pid, err := db.CreateBackendProfile(database, db.BackendProfile{Name: "fake", Kind: "llm", BaseURL: backend, ModelParams: map[string]float64{"context_size": 1600}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := db.CreateSession(database, nil, db.Session{Title: "test", BackendProfileID: pid})
	if err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{strings.Repeat("é", 1200), "Go on."} {
		if _, err := db.CreateMessage(database, nil, db.ChatMessage{SessionID: id, Role: "user", Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	h := NewChatHandlers(database, nil)
	s, _ := db.GetSession(database, nil, id)
	p, _ := db.GetBackendProfile(database, pid)
	history, err := db.ListMessages(database, nil, id)
	if err != nil {
		t.Fatal(err)
	}
	_, ok := h.streamWorldReply(httptest.NewRequest("GET", "/", nil), httptest.NewRecorder(), s, p, db.DefaultPersona, nil, history, nil, false, func(string) {}, func(err error) { t.Error(err) })
	if !ok {
		t.Fatal("reply failed")
	}
	for deadline := time.Now().Add(3 * time.Second); h.summaryRunning(id); {
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(time.Millisecond)
	}
	got, err := db.GetSession(database, nil, id)
	if err != nil || !strings.HasPrefix(got.Summary, "A memory.") || got.SummaryUntilID != history[0].ID {
		t.Fatal(got, err)
	}
}

func TestLooksCopied(t *testing.T) {
	events := strings.Repeat("Z: I walk into the tavern and ask about Maelis.\nNarrator: The tavern is warm and Odran answers.\n", 10)
	if !looksCopied(events, "", events) {
		t.Error("an echo of the events must be rejected")
	}
	if !looksCopied("Z: hi\nNarrator: hello", "", "short") {
		t.Error("a transcript must be rejected")
	}
	if looksCopied("Z asked Odran about the missing keeper Maelis and paid him with a silver ring.", "", events) {
		t.Error("a real summary must pass")
	}
}
