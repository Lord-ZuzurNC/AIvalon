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
		s, err := db.GetSession(h.DB, id)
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
		s, err := db.GetSession(h.DB, id)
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
		if _, err := db.CreateMessage(h.DB, db.ChatMessage{SessionID: id, Role: "user", Content: line}); err != nil {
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
		if w.Code != 200 || !strings.Contains(w.Body.String(), `data-running="true"`) {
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
