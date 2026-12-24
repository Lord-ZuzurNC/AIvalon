package web

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

func TestGameStatePrompt(t *testing.T) {
	prompt := func(s db.GameState) string {
		return buildNarratorPrompt(db.DefaultSystemPromptTemplate, db.DefaultPersona, nil, "", "", s, "en")
	}
	if p := prompt(db.GameState{}); strings.Contains(p, "Game state:") || strings.Contains(p, "{{game_state}}") {
		t.Fatal(p)
	}
	if p := prompt(db.GameState{Quests: []db.StateEntry{{Name: "Find", Value: "open"}}, Notes: []db.StateEntry{{Name: "Note"}}}); !strings.Contains(p, "Game state:\nQuests:\n- Find: open\nNotes:\n- Note\n") {
		t.Fatal(p)
	}
}

func TestStateForm(t *testing.T) {
	v := url.Values{"quests_name": {strings.Repeat("é", 80), " "}, "quests_value": {strings.Repeat("é", 300), ""}}
	if s, ok := parseStateForm(v); !ok || len(s.Quests) != 1 {
		t.Fatal(s)
	}
	for _, key := range []string{"quests_name", "quests_value"} {
		v[key][0] += "x"
		if _, ok := parseStateForm(v); ok {
			t.Fatal(key)
		}
		v[key][0] = strings.TrimSuffix(v[key][0], "x")
	}
	v["quests_name"] = make([]string, 31)
	v["quests_value"] = make([]string, 31)
	if _, ok := parseStateForm(v); ok {
		t.Fatal("too many")
	}
}

func TestParseSuggestions(t *testing.T) {
	s := db.GameState{Inventory: []db.StateEntry{{Name: "ring"}}}
	raw := `[
		{"op":"add","category":"inventory","name":"ring"},
		{"op":"update","category":"notes","name":"door"},
		{"op":"remove","category":"notes","name":"missing"},
		{"op":"remove","category":"inventory","name":"ring"},
		{"op":"bad","category":"notes","name":"x"},
		{"op":"add","category":"bad","name":"x"},
		{"op":"add","category":"notes","name":" "},
		{"op":"add","category":"notes","name":"` + strings.Repeat("x", 81) + `"},
		{"op":"add","category":"notes","name":"x","value":"` + strings.Repeat("x", 301) + `"}
	]`
	for _, out := range []string{raw, "Here is ```json\n" + raw + "\n```"} {
		c, err := parseSuggestions(out, s)
		if err != nil || len(c) != 2 || c[0].Op != "add" || c[1].Op != "remove" {
			t.Fatal(c, err)
		}
	}
	var entries []string
	for i := range 10 {
		entries = append(entries, fmt.Sprintf(`{"op":"add","category":"quests","name":"quest %d"}`, i))
	}
	if c, err := parseSuggestions("["+strings.Join(entries, ",")+"]", s); err != nil || len(c) != 8 {
		t.Fatal(c, err)
	}
	for _, out := range []string{"garbage", "[oops]"} {
		if c, err := parseSuggestions(out, s); err == nil || len(c) > 0 {
			t.Fatal(out)
		}
	}
}

func TestStateActions(t *testing.T) {
	h, id := newReplyTestChat(t, nil)
	mux := http.NewServeMux()
	h.RegisterGameStateRoutes(mux)
	post := func(path string, body string, want int) {
		t.Helper()
		r := httptest.NewRequest("POST", fmt.Sprintf("/chat/%d/game-state%s", id, path), strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(path, w)
		}
	}
	post("", "inventory_name=ring&inventory_value=silver", 204)
	post("", "inventory_name="+strings.Repeat("x", 81)+"&inventory_value=bad", 400)
	changes := []db.StateChange{
		{Op: "remove", Category: "inventory", StateEntry: db.StateEntry{Name: "ring"}},
		{Op: "add", Category: "notes", StateEntry: db.StateEntry{Name: "door"}},
	}
	seed := func() {
		if err := db.SetSuggestions(h.DB, id, changes); err != nil {
			t.Fatal(err)
		}
	}
	check := func(items, notes, pending int) {
		t.Helper()
		s, err := db.GetSession(h.DB, nil, id)
		if err != nil || len(s.GameState.Inventory) != items || len(s.GameState.Notes) != notes || len(s.GameStateSuggestions) != pending {
			t.Fatal(s, err)
		}
	}
	seed()
	post("/suggestions/0/accept", "version=stale", 409)
	check(1, 0, 2)
	post("/suggestions/0/dismiss", "", 200)
	check(1, 0, 1)
	post("/suggestions/0/accept", "", 200)
	check(1, 1, 0)
	seed()
	post("/suggestions/dismiss-all", "", 200)
	check(1, 1, 0)
	seed()
	post("/suggestions/accept-all", "", 200)
	check(0, 1, 0)
}

func TestStateAfterReply(t *testing.T) {
	for _, on := range []bool{false, true} {
		h, id := newReplyTestChat(t, func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.Header().Set("Content-Type", "text/event-stream")
			out := "found ring"
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(string(b), "track game state") {
				if !strings.Contains(string(b), "Narrator: found ring") || !strings.Contains(string(b), `"max_tokens":400`) {
					t.Error(string(b))
				}
				out = `[{"op":"add","category":"inventory","name":"ring"}]`
			}
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", out)
			return w.Result(), nil
		})
		if on {
			if err := db.SetGameStateSuggest(h.DB, id, true); err != nil {
				t.Fatal(err)
			}
		}
		body := get(h.Stream, "/chat/stream", map[string]string{"id": fmt.Sprint(id)}, nil).Body.String()
		if !strings.Contains(body, "found ring") {
			t.Fatal(body)
		}
		waitForSuggestions(t, h, id)
		s, err := db.GetSession(h.DB, nil, id)
		if err != nil || (len(s.GameStateSuggestions) == 1) != on || len(s.GameState.Inventory) > 0 {
			t.Fatal(s, err)
		}
	}
}

func waitForSuggestions(t *testing.T, h ChatHandlers, id int64) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); h.stateRunning(id); {
		if time.Now().After(end) {
			t.Fatal("suggestion job timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSuggestNow(t *testing.T) {
	requests := make(chan string, 2)
	release := make(chan struct{})
	h, id := newReplyTestChat(t, func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		requests <- string(body)
		<-release
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"[]\"}}]}\n\ndata: [DONE]\n\n")
		return w.Result(), nil
	})
	for _, line := range []string{"one", "two", "three", "four"} {
		if _, err := db.CreateMessage(h.DB, nil, db.ChatMessage{SessionID: id, Role: "user", Content: line}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetGameState(h.DB, id, db.GameState{Notes: []db.StateEntry{{Name: "lighthouse"}}}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.RegisterGameStateRoutes(mux)
	for range 2 {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", fmt.Sprintf("/chat/%d/game-state/suggest", id), nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `data-running="true"`) || !strings.Contains(w.Body.String(), `hx-trigger="every 2s, state-refresh"`) {
			t.Error(w)
		}
	}
	close(release)
	waitForSuggestions(t, h, id)
	if len(requests) != 1 {
		t.Fatal(len(requests))
	}
	body := <-requests
	if strings.Contains(body, "Go on.") || !strings.Contains(body, db.DefaultPersona.Name+": one") || !strings.Contains(body, "lighthouse") {
		t.Fatal(body)
	}
}

func TestGameStateHTMXFragments(t *testing.T) {
	h, id := newReplyTestChat(t, nil)
	mux := http.NewServeMux()
	h.RegisterGameStateRoutes(mux)
	path := fmt.Sprintf("/chat/%d/game-state", id)
	request := func(method, suffix, form string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path+suffix, strings.NewReader(form))
		r.Header.Set("HX-Request", "true")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s returned %d, want %d", method, suffix, w.Code, status)
		}
		return w.Body.String()
	}
	require := func(body string, markers ...string) {
		t.Helper()
		for _, marker := range markers {
			if !strings.Contains(body, marker) {
				t.Errorf("fragment missing %q", marker)
			}
		}
	}
	seed := func(changes []db.StateChange) string {
		t.Helper()
		if err := db.SetSuggestions(h.DB, id, changes); err != nil {
			t.Fatal(err)
		}
		return "version=" + suggestionVersion(changes)
	}
	changes := []db.StateChange{
		{Op: "add", Category: "notes", StateEntry: db.StateEntry{Name: "door"}},
		{Op: "add", Category: "notes", StateEntry: db.StateEntry{Name: "window"}},
	}
	version := seed(changes)
	body := request(http.MethodGet, "/status", "", http.StatusOK)
	require(body, `hx-trigger="state-refresh"`, `hx-post="`+path+`/suggestions/0/accept"`,
		`hx-post="`+path+`/suggestions/1/dismiss"`, `name="version" value="`+suggestionVersion(changes)+`"`,
		`id="story-state-count" class="state-count" hx-swap-oob="true"`,
		`id="tab-state-count" class="state-count" hx-swap-oob="true"`, `data-state-number>2</span>`)
	body = request(http.MethodPost, "/suggestions/0/dismiss", version, http.StatusOK)
	require(body, `data-state-number>1</span>`, `data-state-singular>suggestion</span>`)
	if strings.Contains(body, `id="game-rows"`) {
		t.Error("dismissing a suggestion replaced editable rows")
	}
	version = "version=" + suggestionVersion(changes[1:])
	body = request(http.MethodPost, "/suggestions/0/accept", version, http.StatusOK)
	require(body, `id="game-rows" hx-swap-oob="true"`, `name="notes_name" value="window"`,
		`id="tab-state-count" class="state-count" hx-swap-oob="true" hidden`, `data-state-number>0</span>`)

	var full db.GameState
	for i := range 30 {
		full.Notes = append(full.Notes, db.StateEntry{Name: fmt.Sprintf("note %d", i)})
	}
	if err := db.SetGameState(h.DB, id, full); err != nil {
		t.Fatal(err)
	}
	version = seed(changes[:1])
	body = request(http.MethodPost, "/suggestions/accept-all", version, http.StatusUnprocessableEntity)
	if got, want := strings.TrimSpace(body), i18n.T(t.Context(), "chat.state_full"); got != want {
		t.Errorf("full-state message = %q, want %q", got, want)
	}
	body = request(http.MethodGet, "/status", "", http.StatusOK)
	require(body, `data-state-number>1</span>`, `name="version" value="`+suggestionVersion(changes[:1])+`"`)
	request(http.MethodPost, "/auto", "enabled=true", http.StatusNoContent)
	request(http.MethodPost, "/auto", "enabled=invalid", http.StatusBadRequest)
	if s, err := db.GetSession(h.DB, nil, id); err != nil || !s.GameStateSuggest || len(s.GameState.Notes) != 30 {
		t.Fatalf("auto setting or full state unexpectedly changed: %v, %v", s, err)
	}
}
