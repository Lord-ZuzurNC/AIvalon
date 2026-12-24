package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
	chatprompt "github.com/Lord-ZuzurNC/AIvalon/internal/prompt"
)

func (h ChatHandlers) RegisterSummaryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /chat/{id}/summary", h.SetSummary)
	mux.HandleFunc("POST /chat/{id}/summary/auto", h.SetSummaryAuto)
	mux.HandleFunc("POST /chat/{id}/summary/rebuild", h.RebuildSummary)
	mux.HandleFunc("GET /chat/{id}/summary/status", h.SummaryStatus)
}

func (h ChatHandlers) summarySession(w http.ResponseWriter, r *http.Request) (db.Session, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), 400)
		return db.Session{}, false
	}
	s, err := db.GetSession(h.DB, h.textKey(r), id)
	if err != nil {
		http.Error(w, err.Error(), 404)
		return s, false
	}
	if s.IsVaulted && !h.Gate.Unlocked(r) {
		http.Error(w, "locked", 403)
		return s, false
	}
	return s, true
}

func (h ChatHandlers) SetSummaryAuto(w http.ResponseWriter, r *http.Request) {
	s, ok := h.summarySession(w, r)
	if !ok {
		return
	}
	auto, err := strconv.ParseBool(r.PostFormValue("summary_auto"))
	if err != nil {
		http.Error(w, "invalid summary_auto", 400)
		return
	}
	if err = db.SetSummaryAuto(h.DB, s.ID, auto); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(204)
}

type summaryKey struct {
	database *sql.DB
	id       int64
}

var summaryJobs sync.Map // summaryKey -> completion channel

func (h ChatHandlers) summaryRunning(id int64) bool {
	_, ok := summaryJobs.Load(summaryKey{h.DB, id})
	return ok
}

func (h ChatHandlers) SummaryStatus(w http.ResponseWriter, r *http.Request) {
	// Read running first so a finished job's final write is visible below.
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	done, running := summaryJobs.Load(summaryKey{h.DB, id})
	s, ok := h.summarySession(w, r)
	if !ok {
		return
	}
	// An automatic job needs only a single completion notification. Never
	// return freshly loaded vault content on a long-lived request.
	if running && r.URL.Query().Get("wait") == "1" {
		select {
		case <-done.(chan struct{}):
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"running": running, "summary": s.Summary, "until": s.SummaryUntilID})
}

func (h ChatHandlers) RebuildSummary(w http.ResponseWriter, r *http.Request) {
	s, ok := h.summarySession(w, r)
	if !ok {
		return
	}
	job, err := h.rebuildJob(s, h.textKey(r))
	if err != nil {
		log.Printf("session %d: preparing summary: %v", s.ID, err)
		http.Error(w, i18n.T(r.Context(), "chat.summary_failed"), 500)
		return
	}
	if job.dropped == 0 {
		fmt.Fprint(w, i18n.T(r.Context(), "chat.summary_fits"))
		return
	}
	if !h.startSummary(job) {
		http.Error(w, i18n.T(r.Context(), "chat.summary_running"), 409)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

type summaryJob struct {
	session         db.Session
	profile         db.BackendProfile
	persona         db.Persona
	characters      []db.CharacterCard
	history         []db.ChatMessage
	budget, dropped int
	language        string
	rebuild         bool
	key             []byte // vault text key, held only for the job's lifetime
}

func (h ChatHandlers) rebuildJob(s db.Session, key []byte) (summaryJob, error) {
	j := summaryJob{session: s, persona: h.resolvePersona(s), rebuild: true, key: key}
	settings, err := db.GetAppSettings(h.DB)
	if err != nil {
		return j, err
	}
	j.language = settings.Language
	j.profile, err = db.GetBackendProfile(h.DB, s.BackendProfileID)
	if err != nil {
		return j, err
	}
	j.characters, err = db.ListCharacterCardsForSession(h.DB, j.key, s.ID)
	if err != nil {
		return j, err
	}
	j.history, err = db.ListMessages(h.DB, j.key, s.ID)
	if err != nil {
		return j, err
	}
	j.budget = chatprompt.ModelContextBudget(j.profile.ModelParams, settings.ContextBudgetChars)
	lore, err := h.narratorLore(j.key, s, j.history, j.budget)
	if err != nil {
		return j, err
	}
	_, j.dropped, _ = chatprompt.BuildNarratorMessages(settings.SystemPromptTemplate, j.persona, j.characters, lore, "", s.GameState, j.history, j.budget, j.language)
	return j, nil
}

func (h ChatHandlers) startSummary(j summaryJob) bool {
	key := summaryKey{h.DB, j.session.ID}
	done := make(chan struct{})
	if _, busy := summaryJobs.LoadOrStore(key, done); busy {
		return false
	}
	go func() {
		defer close(done)
		defer summaryJobs.Delete(key)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if err := j.run(ctx, h.DB); err != nil {
			log.Printf("session %d: updating summary: %v", key.id, err)
		}
	}()
	return true
}

func (j summaryJob) line(m db.ChatMessage) string {
	name := "Narrator"
	if m.Role == "user" {
		name = j.persona.Name
	} else if m.Role == "character" {
		if n := chatprompt.CharacterName(j.characters, m.CharacterCardID); n != "" {
			name = n
		}
	}
	return name + ": " + m.Content + "\n"
}

var summaryLabel = regexp.MustCompile(`(?i)^\s*(?:\*\*)?(?:summary|résumé|story so far)\s*:(?:\*\*)?\s*`)

func (j summaryJob) run(ctx context.Context, database *sql.DB) error {
	// Start from the stored summary, not the reply-time snapshot: an earlier
	// job may have saved since.
	previous, err := db.GetSession(database, j.key, j.session.ID)
	if err != nil {
		return err
	}
	summary, until := previous.Summary, previous.SummaryUntilID
	if j.rebuild {
		summary, until = "", 0
	}
	profile := withMaxTokens(j.profile, 700)
	var chunk strings.Builder
	size := 0
	flush := func(checkpoint bool) error {
		if size == 0 {
			return nil
		}
		updated, err := generateSummary(ctx, profile, j.language, j.persona.Name, summary, chunk.String())
		if err != nil {
			return err
		}
		summary = updated
		chunk.Reset()
		size = 0
		// A split message has no durable cutoff until its final piece.
		if !checkpoint {
			return nil
		}
		saved, err := db.SaveSummary(database, j.key, previous, summary, until)
		if err != nil {
			return err
		}
		if !saved {
			return errors.New("summary changed during generation")
		}
		previous.Summary, previous.SummaryUntilID = summary, until
		return nil
	}
	capacity := max(1, j.budget/2)
	for _, m := range j.history {
		if j.dropped == 0 {
			break
		}
		if m.Role == "image" {
			continue
		}
		j.dropped--
		if m.ID <= until {
			continue
		}
		line := []rune(j.line(m))
		if size+len(line) > capacity {
			if err := flush(true); err != nil {
				return err
			}
		}
		for len(line) > capacity {
			chunk.WriteString(string(line[:capacity]))
			size = capacity
			if err := flush(false); err != nil {
				return err
			}
			line = line[capacity:]
		}
		chunk.WriteString(string(line))
		size += len(line)
		until = m.ID
	}
	return flush(true)
}

// transcriptLine matches "Name: text" lines, the shape of the events we send.
var transcriptLine = regexp.MustCompile(`(?m)^[^\n:]{1,40}: `)

// looksCopied rejects an output that is a transcript or barely shorter than
// what it was given: that's an echo, not a summary.
func looksCopied(output, summary, events string) bool {
	in := utf8.RuneCountInString(summary) + utf8.RuneCountInString(events)
	return len(transcriptLine.FindAllString(output, 3)) >= 2 ||
		in > 600 && utf8.RuneCountInString(output)*10 > in*8
}

// generateSummary appends a short summary of the new events to the running
// summary, and condenses the whole summary once it passes summaryCondenseAt.
// Appending, not rewriting: small models asked to rewrite drop the old part.
func generateSummary(ctx context.Context, profile db.BackendProfile, language, player, summary, events string) (string, error) {
	paragraph, err := askSummary(ctx, profile, language,
		"Summary so far (for context, do not repeat it):\n"+summary+"\n\nNew events:\n"+events+"\n\n"+
			"Summarise all of the new events above, from the first to the last, in at most 150 words: third-person prose in past tense, naming who did what (the player is "+player+", name them, never write \"you\"). Keep names, places, relationships, promises, items, open goals and important facts; drop descriptions and exact wording. Do not copy the events or write dialogue lines. Output only the summary.")
	if err != nil {
		return "", err
	}
	if looksCopied(paragraph, "", events) {
		return "", errors.New("the model copied the events instead of summarising them")
	}
	summary = strings.TrimSpace(summary + "\n\n" + paragraph)
	if utf8.RuneCountInString(summary) > summaryCondenseAt {
		condensed, err := askSummary(ctx, profile, language, "Story summary:\n"+summary+"\n\n"+
			"Condense this summary to at most 300 words of third-person prose in past tense. Keep every name, place, relationship, promise, item and open goal; merge and shorten the rest. Output only the summary.")
		if err != nil {
			return "", err
		}
		// A condensed summary that isn't clearly shorter is a failed condense: keep the longer one.
		if utf8.RuneCountInString(condensed)*10 < utf8.RuneCountInString(summary)*8 {
			summary = condensed
		}
	}
	if utf8.RuneCountInString(summary) > 8000 {
		summary = string([]rune(summary)[:8000])
	}
	return summary, nil
}

const summaryCondenseAt = 3000

func askSummary(ctx context.Context, profile db.BackendProfile, language, prompt string) (string, error) {
	if db.IsBundledLlama(profile) {
		release, err := gpulock.Shared(ctx)
		if err != nil {
			return "", err
		}
		defer release()
	}
	system := chatprompt.LanguageInstruction(language) + "You keep the running summary of a role-play story."
	// The instruction goes last in the user turn: small models otherwise tend to echo the events.
	var output strings.Builder
	err := llmclient.StreamChat(ctx, profile, []llmclient.Message{{Role: "system", Content: system}, {Role: "user", Content: prompt}}, func(token string) { output.WriteString(token) })
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(summaryLabel.ReplaceAllString(output.String(), ""))
	if text == "" {
		return "", errors.New("empty summary")
	}
	return text, nil
}
