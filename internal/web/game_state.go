package web

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

func renderGameState(state db.GameState) string {
	var b strings.Builder
	for _, cat := range db.StateCategories {
		rows := *state.Entries(cat)
		if len(rows) == 0 {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Game state:")
		}
		b.WriteString("\n" + strings.ToUpper(cat[:1]) + cat[1:] + ":")
		for _, row := range rows {
			b.WriteString("\n- " + row.Name)
			if row.Value != "" {
				b.WriteString(": " + row.Value)
			}
		}
	}
	return b.String()
}

func validEntry(e db.StateEntry) bool {
	return e.Name != "" && utf8.RuneCountInString(e.Name) <= 80 && utf8.RuneCountInString(e.Value) <= 300
}

func parseStateForm(v url.Values) (db.GameState, bool) {
	var state db.GameState
	for _, cat := range db.StateCategories {
		names, values := v[cat+"_name"], v[cat+"_value"]
		if len(names) > 30 || len(names) != len(values) {
			return state, false
		}
		rows := state.Entries(cat)
		for i, name := range names {
			e := db.StateEntry{Name: strings.TrimSpace(name), Value: strings.TrimSpace(values[i])}
			if e.Name == "" {
				continue
			}
			if !validEntry(e) {
				return state, false
			}
			*rows = append(*rows, e)
		}
	}
	return state, true
}

func findEntry(rows []db.StateEntry, name string) int {
	return slices.IndexFunc(rows, func(e db.StateEntry) bool { return e.Name == name })
}

func parseSuggestions(text string, state db.GameState) ([]db.StateChange, error) {
	start, end := strings.IndexByte(text, '['), strings.LastIndexByte(text, ']')
	if start < 0 || end < start {
		return nil, errors.New("missing suggestions array")
	}
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(text[start:end+1]), &raw); err != nil {
		return nil, err
	}
	var changes []db.StateChange
	for _, item := range raw {
		var c db.StateChange
		if json.Unmarshal(item, &c) != nil {
			continue
		}
		c.Name = strings.TrimSpace(c.Name)
		c.Value = strings.TrimSpace(c.Value)
		rows := state.Entries(c.Category)
		if rows == nil || !validEntry(c.StateEntry) {
			continue
		}
		i := findEntry(*rows, c.Name)
		switch c.Op {
		case "remove":
			if i < 0 {
				continue
			}
		case "update", "add":
			if i < 0 {
				c.Op = "add"
			} else if (*rows)[i].Value == c.Value {
				continue
			} else {
				c.Op = "update"
			}
		default:
			continue
		}
		changes = append(changes, c)
		if len(changes) == 8 {
			break
		}
	}
	return changes, nil
}

var stateJobs sync.Map // summaryKey -> running

func (h ChatHandlers) stateRunning(id int64) bool {
	_, ok := stateJobs.Load(summaryKey{h.DB, id})
	return ok
}

func (h ChatHandlers) startSuggestions(id int64) {
	key := summaryKey{h.DB, id}
	if _, busy := stateJobs.LoadOrStore(key, true); busy {
		return
	}
	go func() {
		defer stateJobs.Delete(key)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := h.suggestChanges(ctx, id); err != nil {
			log.Printf("session %d: suggesting game state changes: %v", id, err)
		}
	}()
}

func (h ChatHandlers) suggestChanges(ctx context.Context, id int64) error {
	s, err := db.GetSession(h.DB, id)
	if err != nil {
		return err
	}
	settings, err := db.GetAppSettings(h.DB)
	if err != nil {
		return err
	}
	profile, err := db.GetBackendProfile(h.DB, s.BackendProfileID)
	if err != nil {
		return err
	}
	history, err := db.ListMessages(h.DB, id)
	if err != nil {
		return err
	}
	persona := h.resolvePersona(s)
	events := ""
	for i, n := len(history)-1, 0; i >= 0 && n < 4; i-- {
		m := history[i]
		name := "Narrator"
		if m.Role == "user" {
			name = persona.Name
		} else if !isAIMessage(m.Role) {
			continue
		}
		events = name + ": " + m.Content + "\n" + events
		n++
	}
	prompt := "Current game state (JSON):\n" + s.GameState.JSON() + "\n\nLast messages:\n" + events + `
Update the game state from these messages. Look for:
- quests: goals started, advanced or finished (value = current status)
- inventory: items ` + persona.Name + ` picked up, received, used, gave away or lost (remove what is gone)
- relationships: how characters now feel about ` + persona.Name + `
- notes: important facts, places and clues to remember
Only include what actually happened in the messages, and nothing already in the state with the same value.
Answer with ONLY a JSON array (at most 8 items), [] if truly nothing changed. Example:
[{"op":"add","category":"inventory","name":"Old key","value":"found under the mat"},{"op":"update","category":"quests","name":"Find the thief","value":"the thief fled north"},{"op":"remove","category":"inventory","name":"Bread"}]
Keep existing names exactly as written. Write names and values in the language of the chat; names under 80 characters, values under 300.`
	var out strings.Builder
	messages := []llmclient.Message{
		{Role: "system", Content: languageInstruction(settings.Language) + "You track game state in a role-play story."},
		{Role: "user", Content: prompt},
	}
	err = llmclient.StreamChat(ctx, withMaxTokens(profile, 400), messages, func(token string) { out.WriteString(token) })
	if err != nil {
		return err
	}
	changes, parseErr := parseSuggestions(out.String(), s.GameState)
	return errors.Join(parseErr, db.SetSuggestions(h.DB, id, changes))
}

func (h ChatHandlers) RegisterGameStateRoutes(mux *http.ServeMux) {
	const path = "/chat/{id}/game-state"
	mux.HandleFunc("POST "+path, h.saveState)
	mux.HandleFunc("POST "+path+"/auto", h.stateAuto)
	mux.HandleFunc("POST "+path+"/suggest", h.stateStatus)
	mux.HandleFunc("GET "+path+"/status", h.stateStatus)
	for _, action := range []string{"accept", "dismiss"} {
		mux.HandleFunc("POST "+path+"/suggestions/{index}/"+action, h.reviewState)
		mux.HandleFunc("POST "+path+"/suggestions/"+action+"-all", h.reviewState)
	}
}

func (h ChatHandlers) saveState(w http.ResponseWriter, r *http.Request) {
	s, ok := h.summarySession(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		w.WriteHeader(400)
		return
	}
	state, ok := parseStateForm(r.PostForm)
	if !ok {
		w.WriteHeader(400)
		return
	}
	if err := db.SetGameState(h.DB, s.ID, state); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(204)
}

func (h ChatHandlers) stateAuto(w http.ResponseWriter, r *http.Request) {
	s, ok := h.summarySession(w, r)
	if !ok {
		return
	}
	on, err := strconv.ParseBool(r.PostFormValue("enabled"))
	if err != nil {
		w.WriteHeader(400)
		return
	}
	if err := db.SetGameStateSuggest(h.DB, s.ID, on); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(204)
}

func (h ChatHandlers) stateStatus(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	running := h.stateRunning(id)
	s, ok := h.summarySession(w, r)
	if !ok {
		return
	}
	if r.Method == "POST" {
		h.startSuggestions(s.ID)
		running = true
	}
	w.Header().Set("Cache-Control", "no-store")
	gameSuggestions(s, running).Render(r.Context(), w)
}

func suggestionVersion(changes []db.StateChange) string {
	b, _ := json.Marshal(changes)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (h ChatHandlers) reviewState(w http.ResponseWriter, r *http.Request) {
	s, ok := h.summarySession(w, r)
	if !ok {
		return
	}
	changes := s.GameStateSuggestions
	if version := r.PostFormValue("version"); version != "" && version != suggestionVersion(changes) {
		w.WriteHeader(409)
		return
	}
	start, end := 0, len(changes)
	if index := r.PathValue("index"); index != "" {
		i, err := strconv.Atoi(index)
		if err != nil || i < 0 || i >= end {
			w.WriteHeader(400)
			return
		}
		start, end = i, i+1
	}
	accept := strings.HasSuffix(r.Pattern, "/accept") || strings.HasSuffix(r.Pattern, "/accept-all")
	state := s.GameState
	if accept {
		for _, c := range changes[start:end] {
			rows := state.Entries(c.Category)
			if rows == nil || !validEntry(c.StateEntry) {
				w.WriteHeader(400)
				return
			}
			i := findEntry(*rows, c.Name)
			if c.Op == "remove" {
				if i >= 0 {
					*rows = slices.Delete(*rows, i, i+1)
				}
			} else if i >= 0 {
				(*rows)[i] = c.StateEntry
			} else if len(*rows) < 30 {
				*rows = append(*rows, c.StateEntry)
			} else {
				http.Error(w, i18n.T(r.Context(), "chat.state_full"), 422)
				return
			}
		}
	}
	pending := slices.Delete(changes, start, end)
	saved, err := db.ReviewSuggestions(h.DB, s, state, pending)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if !saved {
		w.WriteHeader(409)
		return
	}
	s.GameStateSuggestions = pending
	gameSuggestions(s, h.stateRunning(s.ID)).Render(r.Context(), w)
	if accept {
		gameRows(state).Render(r.Context(), w)
	}
}
