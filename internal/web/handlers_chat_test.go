package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

func TestNamePrefixed(t *testing.T) {
	merlin := db.CharacterCard{ID: 1, Name: "Merlin"}
	characters := []db.CharacterCard{merlin}

	t.Run("a character message gets its speaker's name prefixed back in", func(t *testing.T) {
		got := namePrefixed(db.ChatMessage{Role: "character", CharacterCardID: merlin.ID, Content: "Welcome."}, characters)
		if got != "Merlin: Welcome." {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("a narrator message passes through untouched — it's already a coherent passage", func(t *testing.T) {
		got := namePrefixed(db.ChatMessage{Role: "narrator", Content: "Merlin nods. Merlinette waves back."}, characters)
		if got != "Merlin nods. Merlinette waves back." {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("a user message is untouched regardless of characters", func(t *testing.T) {
		got := namePrefixed(db.ChatMessage{Role: "user", Content: "Hello?"}, characters)
		if got != "Hello?" {
			t.Fatalf("got %q", got)
		}
	})
}

func TestHistoryRole(t *testing.T) {
	if got := historyRole(db.ChatMessage{Role: "user"}); got != "user" {
		t.Fatalf("got %q", got)
	}
	for _, role := range []string{"character", "narrator", "system"} {
		if got := historyRole(db.ChatMessage{Role: role}); got != "assistant" {
			t.Fatalf("role %q: got %q, want assistant", role, got)
		}
	}
}

func TestBuildNarratorPrompt(t *testing.T) {
	persona := db.Persona{Name: "Asteroid Destroyer", Description: "a curious engineer"}
	merlin := db.CharacterCard{Name: "Merlin", Description: "An ancient wizard."}
	merlinette := db.CharacterCard{Name: "Merlinette", Description: "His apprentice."}
	prompt := buildNarratorPrompt(db.DefaultSystemPromptTemplate, persona, []db.CharacterCard{merlin, merlinette}, "", "", db.GameState{}, "en")

	// This is the whole point of the narrator redesign: the prompt must
	// explicitly allow narrating MULTIPLE characters and MUST forbid
	// speaking for the persona — unlike the old per-character prompt,
	// there's no "voice only X" restriction to assert here.
	for _, want := range []string{"not any single character", persona.Name, merlin.Name, merlinette.Name, "Never write"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("narrator prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "{{") {
		t.Errorf("a placeholder was left unsubstituted:\n%s", prompt)
	}
}

func TestBuildNarratorPromptWithNoCharacters(t *testing.T) {
	// Lord's explicit ask: a naked session (no cards) still goes through
	// the world/narrator, acting as a free-form GM that invents whoever
	// the scene needs instead of being told about fixed cards.
	persona := db.Persona{Name: "Asteroid Destroyer"}
	prompt := buildNarratorPrompt(db.DefaultSystemPromptTemplate, persona, nil, "", "", db.GameState{}, "en")
	for _, want := range []string{"game master", "inventing names", "consistent"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("narrator prompt (no characters) missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "These are the fixed characters") {
		t.Errorf("narrator prompt (no characters) shouldn't claim there are predefined characters:\n%s", prompt)
	}
}

func TestBuildNarratorPromptWithCustomTemplate(t *testing.T) {
	// The whole point of this feature: Lord can rewrite the template
	// freely in Settings. A trivial custom template must still get its
	// placeholders substituted exactly like the default one.
	custom := "Narrator mode. Player: {{persona_name}}. Cast: {{characters}}. Lore: {{lorebook}}."
	persona := db.Persona{Name: "Z"}
	merlin := db.CharacterCard{Name: "Merlin", Description: "A wizard."}
	got := buildNarratorPrompt(custom, persona, []db.CharacterCard{merlin}, "The tower is warded", "", db.GameState{}, "en")
	want := "Narrator mode. Player: Z. Cast: These are the fixed characters who live in this world, as described by their character cards:\nMerlin: A wizard.. Lore: The tower is warded."
	want += "\n\n" + strings.ReplaceAll(db.PersonaTurnInstruction, "{{user}}", "Z")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestLanguageInstruction(t *testing.T) {
	// "en" (and "") must stay a true no-op — byte-for-byte the same
	// prompt as before this feature existed, for every install that
	// never touches the language switcher.
	for _, code := range []string{"", "en"} {
		if got := languageInstruction(code); got != "" {
			t.Errorf("languageInstruction(%q) = %q, want \"\"", code, got)
		}
	}

	// A non-English target language prepends an instruction naming
	// that language (by internal/i18n's own "_name" for it — here
	// "fr" -> "Français", loaded from web/static/i18n/fr.json by
	// TestMain) — proof the backend prompt actually changes with the
	// nav switcher's choice (task t_424b1a52's part B).
	instr := languageInstruction("fr")
	if !strings.Contains(instr, "Français") {
		t.Fatalf("languageInstruction(\"fr\") = %q, want it to name the language (Français)", instr)
	}

	custom := "Narrator mode. Player: {{persona_name}}."
	persona := db.Persona{Name: "Z"}
	got := buildNarratorPrompt(custom, persona, nil, "", "", db.GameState{}, "fr")
	if !strings.HasPrefix(got, instr) {
		t.Fatalf("buildNarratorPrompt with language=fr didn't prepend the instruction:\n%s", got)
	}
	if !strings.HasSuffix(got, "Narrator mode. Player: Z.\n\n"+strings.ReplaceAll(db.PersonaTurnInstruction, "{{user}}", "Z")) {
		t.Fatalf("buildNarratorPrompt with language=fr altered the template itself:\n%s", got)
	}
}

func TestRenderCharactersBlockIncludesAuthorNote(t *testing.T) {
	// Lord's clarification: "Author's Note" in his classic prompt isn't
	// a separate per-session feature — it's a note some card authors put
	// IN the character card's own JSON (the V2/V3 spec's creator_notes).
	merlin := db.CharacterCard{Name: "Merlin", Description: "A wizard.", AuthorNote: "Best run with a verbose model."}
	got := renderCharactersBlock([]db.CharacterCard{merlin}, "Z")
	if !strings.Contains(got, "Best run with a verbose model.") {
		t.Errorf("author note missing from characters block:\n%s", got)
	}

	t.Run("omitted entirely when a card has none, no empty label left behind", func(t *testing.T) {
		gorak := db.CharacterCard{Name: "Gorak", Description: "A guard."}
		got := renderCharactersBlock([]db.CharacterCard{gorak}, "Z")
		if strings.Contains(got, "Author's note") {
			t.Errorf("shouldn't mention an author's note when the card has none:\n%s", got)
		}
	})
}

// TestRenderCharactersBlockSubstitutesCardMacros is Lord's exact report:
// a card author writes {{user}}/{{char}} directly into Description/
// Personality/Scenario/AuthorNote (standard Character Card V2/V3
// convention) expecting the consuming app to resolve them — AIvalon
// must substitute both before they ever reach the LLM, not forward the
// literal placeholder as context. Each character resolves {{char}} to
// its OWN name, not a shared value — the point of the per-card macro
// closure in renderCharactersBlock.
func TestRenderCharactersBlockSubstitutesCardMacros(t *testing.T) {
	merlin := db.CharacterCard{
		Name:        "Merlin",
		Description: "{{char}} has watched over {{user}} since childhood.",
		Personality: "Warm towards {{user}}.",
		Scenario:    "{{user}} just arrived at {{char}}'s tower.",
		AuthorNote:  "Always address {{user}} by name.",
	}
	got := renderCharactersBlock([]db.CharacterCard{merlin}, "Z")
	if strings.Contains(got, "{{user}}") || strings.Contains(got, "{{char}}") {
		t.Fatalf("a literal macro leaked into the LLM-facing block:\n%s", got)
	}
	for _, want := range []string{"Merlin has watched over Z", "Warm towards Z.", "Z just arrived at Merlin's tower", "Always address Z by name."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing substituted text %q:\n%s", want, got)
		}
	}
}

func TestSubstituteCardMacros(t *testing.T) {
	got := substituteCardMacros("{{char}} greets {{user}} warmly.", "Z", "Merlin")
	if got != "Merlin greets Z warmly." {
		t.Fatalf("got %q", got)
	}
}

func TestTruncateHistoryToBudget(t *testing.T) {
	msg := func(s string) llmclient.Message { return llmclient.Message{Role: "user", Content: s} }
	history := []llmclient.Message{msg("aaaaaaaaaa"), msg("bbbbbbbbbb"), msg("cccccccccc"), msg("dddddddddd")} // 4 × 10 chars

	// Budget 0 = no limit, even when far over.
	if kept, dropped, over := truncateHistoryToBudget(history, 1000, 0); len(kept) != 4 || dropped != 0 || over {
		t.Fatalf("budget 0 must not truncate, kept %d dropped %d over %v", len(kept), dropped, over)
	}

	// system 15 + 40 history = 55 > 40: drop oldest-first until it fits
	// (15+30=45 still over, 15+20=35 fits) → a and b gone.
	kept, dropped, over := truncateHistoryToBudget(history, 15, 40)
	if dropped != 2 || len(kept) != 2 || kept[0].Content != "cccccccccc" || kept[1].Content != "dddddddddd" || over {
		t.Fatalf("expected the two oldest dropped, got dropped=%d kept=%+v over=%v", dropped, kept, over)
	}

	// Already fits: untouched.
	if kept, dropped, over := truncateHistoryToBudget(history, 0, 40); len(kept) != 4 || dropped != 0 || over {
		t.Fatalf("fitting history must be untouched, kept %d dropped %d over %v", len(kept), dropped, over)
	}

	// System prompt alone over budget: history shrinks to just the
	// latest message, the system prompt itself is never what's cut —
	// and that's reported (over=true) so the caller can warn instead
	// of silently sending an oversized prompt.
	kept, dropped, over = truncateHistoryToBudget(history, 500, 100)
	if dropped != 3 || len(kept) != 1 || kept[0].Content != "dddddddddd" || !over {
		t.Fatalf("expected only the latest message kept and over=true, got dropped=%d kept=%+v over=%v", dropped, kept, over)
	}

	// Counts runes, not bytes: 10 × "é" is 10 chars (20 bytes).
	if _, dropped, over := truncateHistoryToBudget([]llmclient.Message{msg("éééééééééé"), msg("x")}, 0, 11); dropped != 0 || over {
		t.Fatalf("multi-byte text over-counted, dropped %d over %v", dropped, over)
	}
}

func TestBuildNarratorMessagesKeepsSystemPromptOverBudget(t *testing.T) {
	history := []db.ChatMessage{{Role: "user", Content: "old"}, {Role: "narrator", Content: "reply"}, {Role: "user", Content: "latest"}}
	msgs, dropped, over := buildNarratorMessages("a very long system prompt that is over budget by itself", db.DefaultPersona, nil, "", "", db.GameState{}, history, 10, "en")
	if msgs[0].Role != "system" || !strings.Contains(msgs[0].Content, "very long system prompt") {
		t.Fatalf("system message must be first and untouched, got %+v", msgs[0])
	}
	if dropped != 2 || len(msgs) != 2 || msgs[1].Content != "latest" || !over {
		t.Fatalf("expected system + latest only and over=true, got dropped=%d over=%v msgs=%+v", dropped, over, msgs)
	}
}

// TestChatCreate_RejectsImageKindBackend is the regression test for
// Lord's real report: nothing stopped a session from being created on
// an "image" kind backend (A1111/Forge), which then has no chat API to
// talk to at all. Create must reject it server-side even if a stale
// client somehow still offers one (the picker itself is now filtered
// too — see ChatHandlers.List's llmProfiles filter).
func TestChatCreate_RejectsImageKindBackend(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	imageProfile, err := db.CreateBackendProfile(sqlDB, db.BackendProfile{Name: "Forge", Kind: "image", BaseURL: "http://127.0.0.1:7860"})
	if err != nil {
		t.Fatal(err)
	}
	llmProfile, err := db.CreateBackendProfile(sqlDB, db.BackendProfile{Name: "Ollama", Kind: "llm", BaseURL: "http://127.0.0.1:11434"})
	if err != nil {
		t.Fatal(err)
	}

	h := ChatHandlers{DB: sqlDB}
	create := func(profileID int64) *httptest.ResponseRecorder {
		form := url.Values{"backend_profile_id": {strconv.FormatInt(profileID, 10)}, "title": {"Test"}}
		req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.Create(w, req)
		return w
	}

	if w := create(imageProfile); w.Code != http.StatusBadRequest {
		t.Fatalf("creating a session on an image-kind backend: status = %d, want 400", w.Code)
	}
	if n, err := db.CountSessions(sqlDB); err != nil || n != 0 {
		t.Fatalf("an image-kind backend must not create a session, got n=%d err=%v", n, err)
	}

	if w := create(llmProfile); w.Code != http.StatusSeeOther {
		t.Fatalf("creating a session on an llm-kind backend: status = %d, want 303", w.Code)
	}
	if n, err := db.CountSessions(sqlDB); err != nil || n != 1 {
		t.Fatalf("expected exactly one session after the valid create, got n=%d err=%v", n, err)
	}
}

// TestChatCreate_DefaultImagePreset is the session-creation half of
// Lord's preset→backend request: picking a default preset right in
// the "New session" form must stick on the created session, and an
// unknown preset ID must be refused rather than silently ignored.
func TestChatCreate_DefaultImagePreset(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	llmProfile, err := db.CreateBackendProfile(sqlDB, db.BackendProfile{Name: "Ollama", Kind: "llm", BaseURL: "http://127.0.0.1:11434"})
	if err != nil {
		t.Fatal(err)
	}
	preset, err := db.CreateImagePreset(sqlDB, db.ImagePreset{Name: "Realistic3", Steps: 20, CFGScale: 7, Width: 512, Height: 512, SamplerName: "Euler a", Seed: -1})
	if err != nil {
		t.Fatal(err)
	}

	h := ChatHandlers{DB: sqlDB}
	create := func(presetID int64) *httptest.ResponseRecorder {
		form := url.Values{"backend_profile_id": {strconv.FormatInt(llmProfile, 10)}, "title": {"Test"}, "image_preset_id": {strconv.FormatInt(presetID, 10)}}
		req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.Create(w, req)
		return w
	}

	// An unknown preset ID is refused, nothing created.
	if w := create(999999); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown preset id: status = %d, want 400", w.Code)
	}
	if n, err := db.CountSessions(sqlDB); err != nil || n != 0 {
		t.Fatalf("an unknown preset must not create a session, got n=%d err=%v", n, err)
	}

	// A real preset sticks on the created session.
	if w := create(preset); w.Code != http.StatusSeeOther {
		t.Fatalf("valid preset: status = %d, want 303, body hint: %s", w.Code, w.Body.String())
	}
	sessions, err := db.ListSessions(sqlDB, -1, 0)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("ListSessions: %v, %+v", err, sessions)
	}
	got, err := db.GetSession(sqlDB, nil, sessions[0].ID)
	if err != nil || got.ImagePresetID != preset {
		t.Fatalf("session.ImagePresetID = %d, err = %v, want %d", got.ImagePresetID, err, preset)
	}
}

type replyTestTransport func(*http.Request) (*http.Response, error)

func (f replyTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newReplyTestChat(t *testing.T, transport replyTestTransport) (ChatHandlers, int64) {
	t.Helper()
	client := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: transport}
	t.Cleanup(func() { http.DefaultClient = client })
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	profileID, err := db.CreateBackendProfile(sqlDB, db.BackendProfile{Name: "test", Kind: "llm", BaseURL: "http://backend.test"})
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := db.CreateSession(sqlDB, nil, db.Session{Title: "Test", BackendProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateMessage(sqlDB, nil, db.ChatMessage{SessionID: sessionID, Role: "user", Content: "Go on."}); err != nil {
		t.Fatal(err)
	}
	return NewChatHandlers(sqlDB, nil), sessionID
}

func TestChatStreamErrorIsTerminal(t *testing.T) {
	h, sessionID := newReplyTestChat(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Status:     "502 Bad Gateway",
			Body:       io.NopCloser(strings.NewReader("bad <script>model</script>")),
		}, nil
	})
	r := httptest.NewRequest("GET", "/chat/1/stream", nil)
	r.SetPathValue("id", strconv.FormatInt(sessionID, 10))
	w := httptest.NewRecorder()
	h.Stream(w, r)
	body := w.Body.String()
	session, err := db.GetSession(h.DB, nil, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"event: reply-error\n", `id="live"`, `hx-swap-oob="true"`, "<details", "http://backend.test/chat/completions", "&lt;script&gt;", `?reply=1`, `class="reply-notice" role="status"`, fmt.Sprintf(`href="/settings#backend-profile-%d"`, session.BackendProfileID)} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if !strings.HasSuffix(body, "event: done\ndata: \n\n") || strings.Contains(body, "World:") {
		t.Errorf("unexpected event framing: %s", body)
	}
	messages, err := db.ListMessages(h.DB, nil, sessionID)
	if err != nil || len(messages) != 1 || messages[0].Role != "user" {
		t.Fatalf("failed reply changed history: %v, %v", messages, err)
	}
}

func TestChatStreamSecFetchSiteGuard(t *testing.T) {
	calls := 0
	h, sessionID := newReplyTestChat(t, func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusBadGateway, Status: "502 Bad Gateway", Body: io.NopCloser(strings.NewReader("x"))}, nil
	})
	for site, allowed := range map[string]bool{"": true, "same-origin": true, "none": true, "same-site": false, "cross-site": false, "bogus": false} {
		before := calls
		r := httptest.NewRequest("GET", "/chat/1/stream", nil)
		r.SetPathValue("id", strconv.FormatInt(sessionID, 10))
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		h.Stream(w, r)
		if refused := w.Code == http.StatusForbidden; refused == allowed || (calls > before) != allowed {
			t.Errorf("Sec-Fetch-Site %q: HTTP %d, backend called %v; want allowed=%v", site, w.Code, calls > before, allowed)
		}
	}
}

func TestChatUnreachableModelNamesProfileAndKeepsDetails(t *testing.T) {
	for _, failure := range []error{syscall.ECONNREFUSED, context.DeadlineExceeded} {
		t.Run(failure.Error(), func(t *testing.T) {
			h, id := newReplyTestChat(t, func(*http.Request) (*http.Response, error) {
				return nil, failure
			})
			params := map[string]string{"id": fmt.Sprint(id)}
			live := get(h.Stream, "/chat/stream", params, nil).Body.String()
			reload := get(h.Show, "/chat", params, nil).Body.String()
			for _, body := range []string{live, reload} {
				for _, want := range []string{"AI model “test”", "It may still be starting", "<details", "http://backend.test/chat/completions", failure.Error()} {
					if !strings.Contains(body, want) {
						t.Errorf("missing %q from reply notice", want)
					}
				}
			}
		})
	}
}

func TestChatRetryNoticeIsInertWhileStreaming(t *testing.T) {
	h, id := newReplyTestChat(t, nil)
	body := get(h.Show, "/chat?reply=1", map[string]string{"id": fmt.Sprint(id)}, nil).Body.String()
	before, fallback, found := strings.Cut(body, `<template id="reply-network-failure">`)
	notice, after, closed := strings.Cut(fallback, "</template>")
	if !found || !closed || strings.Count(notice, `class="reply-notice"`) != 1 {
		t.Fatal("expected one notice inside the inert network fallback template")
	}
	body = before + after
	if strings.Contains(body, `class="reply-notice"`) {
		t.Fatal("streaming page contains a notice outside the fallback templates")
	}
	body = get(h.Show, "/chat", map[string]string{"id": fmt.Sprint(id)}, nil).Body.String()
	if strings.Count(body, `class="reply-notice"`) != 1 || !strings.Contains(body, `<div id="live"><div class="reply-notice"`) {
		t.Fatal("unanswered chat should render exactly one notice in the live slot")
	}
}

func TestChatReplyFailureSurvivesReloadUntilReplySucceeds(t *testing.T) {
	fail := true
	h, id := newReplyTestChat(t, func(*http.Request) (*http.Response, error) {
		if fail {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader("private backend details"))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"A reply.\"}}]}\n\ndata: [DONE]\n\n"))}, nil
	})
	stream := func() string {
		return get(h.Stream, "/chat/stream", map[string]string{"id": fmt.Sprint(id)}, nil).Body.String()
	}
	show := func() string {
		return get(h.Show, "/chat", map[string]string{"id": fmt.Sprint(id)}, nil).Body.String()
	}
	stream()
	body := show()
	if !strings.Contains(body, "generate a reply.") || !strings.Contains(body, "private backend details") || !strings.Contains(body, `<details class="reply-error-detail">`) {
		t.Error("reload should show the same plain-language failure with collapsed technical details")
	}
	fail = false
	stream()
	messages, err := db.ListMessages(h.DB, nil, id)
	if err != nil || len(messages) != 2 || messages[1].Role != "narrator" {
		t.Fatalf("expected a stored reply, got %v, %v", messages, err)
	}
	deleteReply := fmt.Sprintf("/chat/%d/messages/%d/delete", id, messages[1].ID)
	r := httptest.NewRequest(http.MethodPost, deleteReply, strings.NewReader("confirm=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", fmt.Sprint(id))
	r.SetPathValue("messageID", fmt.Sprint(messages[1].ID))
	w := httptest.NewRecorder()
	h.DeleteMessage(w, r)
	if w.Code != http.StatusSeeOther || !strings.Contains(show(), "No reply yet.") {
		t.Fatalf("successful reply should clear the failure, delete returned %d", w.Code)
	}
}

func TestChatStopSavesOnlyNonemptyPartialReply(t *testing.T) {
	for _, token := range []string{"", "A partial reply."} {
		t.Run("token="+token, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h, sessionID := newReplyTestChat(t, func(r *http.Request) (*http.Response, error) {
				if token == "" {
					cancel()
					return nil, r.Context().Err()
				}
				body := fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", token)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			session, err := db.GetSession(h.DB, nil, sessionID)
			if err != nil {
				t.Fatal(err)
			}
			profile, err := db.GetBackendProfile(h.DB, session.BackendProfileID)
			if err != nil {
				t.Fatal(err)
			}
			history, err := db.ListMessages(h.DB, nil, sessionID)
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("GET", "/chat/1/stream", nil).WithContext(ctx)
			var streamErr error
			_, ok := h.streamWorldReply(r, httptest.NewRecorder(), session, profile, db.DefaultPersona, nil, history, nil, false,
				func(string) { cancel() }, func(err error) { streamErr = err })
			messages, err := db.ListMessages(h.DB, nil, sessionID)
			if err != nil || streamErr != nil {
				t.Fatalf("reading history: %v, stream error: %v", err, streamErr)
			}
			if token == "" {
				if ok || len(messages) != 1 {
					t.Fatalf("empty stop changed history: %v", messages)
				}
			} else if !ok || len(messages) != 2 || messages[1].Role != "narrator" || messages[1].Content != token {
				t.Fatalf("partial reply wasn't saved: %v", messages)
			}
			show := httptest.NewRecorder()
			r = httptest.NewRequest("GET", "/chat/1", nil)
			r.SetPathValue("id", strconv.FormatInt(sessionID, 10))
			h.Show(show, r)
			page := show.Body.String()
			if show.Code != http.StatusOK || strings.Contains(page, "sse-connect=") || strings.Contains(page, "?reply=1") != (token == "") {
				t.Fatalf("reload should offer Retry only after an empty stop, without connecting: status %d", show.Code)
			}
		})
	}
}

func TestPostComposerMessage(t *testing.T) {
	f := newFixture(t)
	h := ChatHandlers{DB: f.db}
	post := func(content string) *httptest.ResponseRecorder {
		return postForm(h.PostMessage, f.session, url.Values{"content": {content}, "composer": {"1"}})
	}

	if location := post(" \r\n ").Header().Get("Location"); location != fmt.Sprintf("/chat/%d", f.session) {
		t.Fatalf("blank message location = %q", location)
	}
	w := post("  First line\r\n\r\nSecond line  ")
	if location := w.Header().Get("Location"); w.Code != http.StatusSeeOther || location != fmt.Sprintf("/chat/%d?reply=1&sent=1", f.session) {
		t.Fatalf("composer response = %d, location %q", w.Code, location)
	}
	messages, err := db.ListMessages(f.db, nil, f.session)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) == 0 || messages[len(messages)-1].Content != "First line\n\nSecond line" {
		t.Fatalf("multiline content was not preserved: %+v", messages)
	}
}

func TestSendRefusedWhileImageJobHoldsGPU(t *testing.T) {
	f := newFixture(t)
	var profileID int64
	if err := f.db.QueryRow("SELECT id FROM backend_profiles WHERE name = ?", "llama.cpp (local)").Scan(&profileID); err != nil {
		t.Fatal(err)
	}
	sessionID, err := db.CreateSession(f.db, nil, db.Session{Title: "Test", BackendProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	release, ok := gpulock.TryExclusive()
	if !ok {
		t.Fatal("could not acquire exclusive GPU lock")
	}
	defer release()

	h := NewChatHandlers(f.db, nil)
	w := postForm(h.PostMessage, sessionID, url.Values{"content": {"Go on."}, "composer": {"1"}})
	const want = "An image is being generated. Your message can be sent once it is done."
	messages, err := db.ListMessages(f.db, nil, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.Body.String(), want) || len(messages) != 0 {
		t.Fatalf("send while GPU is held: status %d, body %q, messages %v", w.Code, w.Body.String(), messages)
	}
}

func TestRegenerateKeepsLatestAIMessage(t *testing.T) {
	f := newFixture(t)
	h := ChatHandlers{DB: f.db}
	messages, err := db.ListMessages(f.db, nil, f.session)
	if err != nil {
		t.Fatal(err)
	}
	firstReply := messages[len(messages)-1].ID
	newer, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "user", Content: "next"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{firstReply, newer} {
		w := chatMessagePost(h.RegenerateMessage, f.session, id, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("regenerating message %d: status %d, want 400", id, w.Code)
		}
	}
	latest, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "narrator", Content: "reply"})
	if err != nil {
		t.Fatal(err)
	}
	w := chatMessagePost(h.RegenerateMessage, f.session, latest, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/chat/%d?regenerate=%d", f.session, latest) {
		t.Fatalf("regenerating latest AI reply: status %d, location %q", w.Code, w.Header().Get("Location"))
	}
	messages, err = db.ListMessages(f.db, nil, f.session)
	if err != nil || len(messages) != 4 || messages[1].ID != firstReply || messages[2].ID != newer || messages[3].ID != latest || messages[3].Content != "reply" {
		t.Fatalf("remaining messages: %+v, error %v", messages, err)
	}
}

func TestEditRegenerateOnlyAllowsLatestUserMessage(t *testing.T) {
	f := newFixture(t)
	h := ChatHandlers{DB: f.db}
	messages, err := db.ListMessages(f.db, nil, f.session)
	if err != nil {
		t.Fatal(err)
	}
	first := messages[0]
	add := func(role string) int64 {
		t.Helper()
		id, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: role, Content: "new turn"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	latest := add("user")
	reply := add("narrator")
	edit := func(id int64, mode string) *httptest.ResponseRecorder {
		return chatMessagePost(h.EditMessage, f.session, id, url.Values{"content": {"revised"}, "mode": {mode}})
	}
	for _, mode := range []string{"regenerate", ""} {
		if w := edit(first.ID, mode); w.Code != http.StatusBadRequest {
			t.Fatalf("editing earlier user message with mode %q: status %d, want 400", mode, w.Code)
		}
	}
	got, err := db.ListMessages(f.db, nil, f.session)
	if err != nil || len(got) != len(messages)+2 || got[0].Content != first.Content {
		t.Fatalf("rejected edits changed history: %+v, error %v", got, err)
	}
	if w := edit(first.ID, "save"); w.Code != http.StatusSeeOther {
		t.Fatalf("plain save of earlier user message: status %d", w.Code)
	}
	got, err = db.ListMessages(f.db, nil, f.session)
	if err != nil || len(got) != len(messages)+2 || got[0].Content != "revised" || got[len(got)-1].ID != reply {
		t.Fatalf("plain save changed later history or failed to save: %+v, error %v", got, err)
	}
	if w := edit(latest, "regenerate"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/chat/%d?reply=1", f.session) {
		t.Fatalf("editing latest user message: status %d, location %q", w.Code, w.Header().Get("Location"))
	}
	got, err = db.ListMessages(f.db, nil, f.session)
	if err != nil || len(got) != len(messages)+1 || got[len(got)-1].ID != latest || got[len(got)-1].Content != "revised" {
		t.Fatalf("latest edit should save the user turn and remove its reply: %+v, error %v", got, err)
	}
}

func TestEditAIMessagePreservesLaterTurns(t *testing.T) {
	f := newFixture(t)
	h := ChatHandlers{DB: f.db}
	for _, role := range []string{"character", "narrator"} {
		t.Run(role, func(t *testing.T) {
			id, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: role, Content: "old"})
			if err != nil {
				t.Fatal(err)
			}
			later, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "user", Content: "later"})
			if err != nil {
				t.Fatal(err)
			}
			form := url.Values{"content": {"revised"}, "mode": {"regenerate"}}
			w := chatMessagePost(h.EditMessage, f.session, id, form)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("AI edit with regenerate: status %d, want 400", w.Code)
			}
			if m, err := db.GetMessage(f.db, nil, id); err != nil || m.Content != "old" {
				t.Fatalf("AI message after rejected edit: %+v, error %v", m, err)
			}
			form.Set("mode", "save")
			w = chatMessagePost(h.EditMessage, f.session, id, form)
			if w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/chat/%d", f.session) {
				t.Fatalf("AI plain edit: status %d, location %q", w.Code, w.Header().Get("Location"))
			}
			if m, err := db.GetMessage(f.db, nil, id); err != nil || m.Content != "revised" || m.Role != role {
				t.Fatalf("saved AI message: %+v, error %v", m, err)
			}
			if _, err := db.GetMessage(f.db, nil, later); err != nil {
				t.Fatalf("later turn was lost: %v", err)
			}
		})
	}
}

func chatMessagePost(handler http.HandlerFunc, sessionID, messageID int64, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", fmt.Sprint(sessionID))
	r.SetPathValue("messageID", fmt.Sprint(messageID))
	r.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestChatListShowsLatestActivityAndFirstCharacter(t *testing.T) {
	f := newFixture(t)
	h := ChatHandlers{DB: f.db}
	session, err := db.GetSession(f.db, nil, f.session)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []db.Session{
		{Title: "Quiet session", BackendProfileID: session.BackendProfileID},
		{Title: "Vault secret", BackendProfileID: session.BackendProfileID, IsVaulted: true},
	} {
		if _, err := db.CreateSession(f.db, testVaultKey, candidate); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.CreatePersona(f.db, db.Persona{Name: "User"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	formatTime := func(t time.Time) string { return t.Format("2006-01-02T15:04:05.000Z") }
	if _, err := f.db.Exec(`UPDATE sessions SET created_at = CASE WHEN id = ? THEN ? ELSE ? END`,
		f.session, formatTime(now.Add(-4*time.Hour)), formatTime(now.Add(-3*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE messages SET created_at = ?, content = CASE role WHEN 'character' THEN ? ELSE content END WHERE session_id = ?`,
		formatTime(now.Add(-2*time.Hour-time.Minute)), "*She waves.*\n   « Bonjour ! »", f.session); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/chat", nil)
	r = r.WithContext(i18n.WithLang(r.Context(), "fr"))
	w := httptest.NewRecorder()
	h.List(w, r)
	body := w.Body.String()
	quest, quiet := strings.Index(body, "The Quest"), strings.Index(body, "Quiet session")
	if w.Code != http.StatusOK || quest < 0 || quiet < quest || strings.Contains(body, "Vault secret") {
		t.Fatalf("unexpected chat list order or visibility (status %d)", w.Code)
	}
	for _, expected := range []string{`avatar-fallback" aria-hidden="true">M</span>`, "She waves. « Bonjour ! »", "il y a 2\u00a0h", "Titre (facultatif)", "Qui vous incarnez dans cette histoire", "Lieux et histoires dont le conteur peut s’inspirer", "Par défaut (Utilisateur)", ">User</option>"} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing chat list content %q", expected)
		}
	}
	characters, title := strings.Index(body, `name="character_ids"`), strings.Index(body, `name="title"`)
	if characters < 0 || title < characters {
		t.Error("new chat should show the character picker before the title field")
	}
	if got := chatExcerpt(strings.Repeat("é", 121)); got != strings.Repeat("é", 119)+"…" {
		t.Errorf("unexpected Unicode excerpt: %q", got)
	}
}

func TestChatPageMessageActionsAndImageControls(t *testing.T) {
	f := newFixture(t)
	h := ChatHandlers{DB: f.db}
	latestUser, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "user", Content: "next user turn"})
	if err != nil {
		t.Fatal(err)
	}
	latest, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "narrator", Content: "latest"})
	if err != nil {
		t.Fatal(err)
	}
	show := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/chat", nil)
		r.SetPathValue("id", fmt.Sprint(f.session))
		h.Show(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("show chat: status %d, body %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	body := show()
	regenerateURL := fmt.Sprintf("/chat/%d/messages/%d/regenerate", f.session, latest)
	if strings.Count(body, "/regenerate\"") != 4 ||
		strings.Count(body, `formaction="`+regenerateURL+`"`) != 3 ||
		!strings.Contains(body, `name="mode" value="continue"`) ||
		!strings.Contains(body, `data-regenerate-reply method="post" action="`+regenerateURL+`"`) {
		t.Error("only the latest AI message should have regenerate and continue actions")
	}
	if strings.Count(body, `name="mode" value="save"`) != 4 || strings.Count(body, `name="mode" value="regenerate"`) != 1 {
		t.Error("all four messages should be editable, with save and regenerate available only for the latest user message")
	}
	_, latestForm, found := strings.Cut(body, fmt.Sprintf(`/messages/%d/edit"`, latestUser))
	latestForm, _, _ = strings.Cut(latestForm, "</form>")
	if !found || !strings.Contains(latestForm, `name="mode" value="regenerate"`) {
		t.Error("latest user message should offer save and regenerate")
	}
	if !strings.Contains(body, `aria-label="Edit message — Merlin"`) {
		t.Error("character message textarea should announce the speaker")
	}
	if !strings.Contains(body, `aria-label="Message options — Merlin, message 2"`) {
		t.Error("character message menu should announce the speaker and position")
	}
	if !strings.Contains(body, "Merlin, Arthur") {
		t.Error("the story summary should list the characters")
	}
	for _, control := range []string{`id="generate-image-btn"`, `id="session-tab-gallery"`, `id="session-tabpanel-gallery"`} {
		if strings.Contains(body, control) {
			t.Errorf("without an image profile, found %s", control)
		}
	}
	if _, err := db.CreateBackendProfile(f.db, db.BackendProfile{Name: "image", Kind: "image", BaseURL: "http://example.test"}); err != nil {
		t.Fatal(err)
	}
	body = show()
	for _, control := range []string{`id="generate-image-btn"`, `id="session-tab-gallery"`, `id="session-tabpanel-gallery"`} {
		if !strings.Contains(body, control) {
			t.Errorf("with an image profile, missing %s", control)
		}
	}
}

func TestChatShowUnansweredMessage(t *testing.T) {
	h, id := newReplyTestChat(t, nil)
	session, err := db.GetSession(h.DB, nil, id)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/chat/%d", id), nil)
	r.SetPathValue("id", fmt.Sprint(id))
	w := httptest.NewRecorder()
	h.Show(w, r)
	for _, want := range []string{
		"No reply yet.",
		fmt.Sprintf(`href="/chat/%d?reply=1"`, id),
		fmt.Sprintf(`href="/settings#backend-profile-%d"`, session.BackendProfileID),
	} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Errorf("status %d, missing %q", w.Code, want)
		}
	}

	settings := SettingsHandlers{DB: h.DB}
	w = httptest.NewRecorder()
	settings.List(w, httptest.NewRequest(http.MethodGet, "/settings", nil))
	_, row, found := strings.Cut(w.Body.String(), fmt.Sprintf(`<tr id="backend-profile-%d">`, session.BackendProfileID))
	row, _, _ = strings.Cut(row, "</tr>")
	if w.Code != http.StatusOK || !found || !strings.Contains(row, fmt.Sprintf(`href="/settings/backend-profiles/%d/edit"`, session.BackendProfileID)) {
		t.Fatalf("settings status %d, missing the profile row or its edit link", w.Code)
	}

	r = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/settings/backend-profiles/%d/edit", session.BackendProfileID), nil)
	r.SetPathValue("id", fmt.Sprint(session.BackendProfileID))
	w = httptest.NewRecorder()
	settings.EditForm(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `hx-post="/settings/backend-profiles/test"`) {
		t.Errorf("profile settings status %d, missing Test connection action", w.Code)
	}
}

func TestChatPendingWriter(t *testing.T) {
	for _, tc := range []struct {
		name       string
		characters []string
		lang       string
		want       string
	}{
		{"freeform", nil, "en", "The story continues…"},
		{"single", []string{"Veyra"}, "en", "Veyra is writing…"},
		{"group", []string{"Veyra", "Merlin"}, "fr", "L’histoire continue…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, id := newReplyTestChat(t, nil)
			for index, name := range tc.characters {
				card, err := db.CreateCharacterCard(h.DB, nil, db.CharacterCard{Name: name})
				if err != nil {
					t.Fatal(err)
				}
				if err := db.AttachCharacterToSession(h.DB, id, card, index); err != nil {
					t.Fatal(err)
				}
			}
			r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/chat/%d?reply=1", id), nil)
			r = r.WithContext(i18n.WithLang(r.Context(), tc.lang))
			r.SetPathValue("id", fmt.Sprint(id))
			w := httptest.NewRecorder()
			h.Show(w, r)
			body := w.Body.String()
			if w.Code != http.StatusOK || !strings.Contains(body, `id="reply-placeholder"`) || !strings.Contains(body, tc.want) {
				t.Errorf("status %d, missing pending status %q", w.Code, tc.want)
			}
			hasSpeakerRule := strings.Contains(body, `id="reply-preview" class="message message-character"`)
			if hasSpeakerRule != (len(tc.characters) == 1) {
				t.Errorf("preview speaker rule = %t with %d characters", hasSpeakerRule, len(tc.characters))
			}
		})
	}
}

func TestChatStreamMessageOptionsMatchReload(t *testing.T) {
	h, id := newReplyTestChat(t, func(*http.Request) (*http.Response, error) {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"A reply.\"}}]}\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	request := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/chat/%d", id), nil)
		r.SetPathValue("id", fmt.Sprint(id))
		return r.WithContext(i18n.WithLang(r.Context(), "fr"))
	}
	stream := httptest.NewRecorder()
	h.Stream(stream, request())
	page := httptest.NewRecorder()
	h.Show(page, request())
	want := `aria-label="Options du message — Narrateur, message 2"`
	if !strings.Contains(stream.Body.String(), want) || !strings.Contains(page.Body.String(), want) {
		t.Errorf("stream and reload must both include %s", want)
	}
	if !strings.Contains(page.Body.String(), fmt.Sprintf(`aria-label="Options du message — %s, message 1"`, db.DefaultPersona.Name)) {
		t.Error("the first message must have its own label")
	}
}

func TestDeleteMessageConfirmation(t *testing.T) {
	f := newFixture(t)
	h := ChatHandlers{DB: f.db}
	messages, err := db.ListMessages(f.db, nil, f.session)
	if err != nil {
		t.Fatal(err)
	}
	w := chatMessagePost(h.DeleteMessage, f.session, messages[0].ID, url.Values{})
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "Delete this message?") ||
		!strings.Contains(body, `class="button-danger">Delete</button>`) || strings.Contains(body, "Delete anyway") ||
		!strings.Contains(body, fmt.Sprintf(`href="/chat/%d" role="button" class="secondary" autofocus`, f.session)) {
		t.Fatalf("unexpected confirmation, status %d", w.Code)
	}
	remaining, err := db.ListMessages(f.db, nil, f.session)
	if err != nil || len(remaining) != len(messages) {
		t.Fatalf("unconfirmed deletion changed the conversation: %v, %v", remaining, err)
	}
	w = chatMessagePost(h.DeleteMessage, f.session, messages[0].ID, url.Values{"confirm": {"1"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != fmt.Sprintf("/chat/%d", f.session) {
		t.Fatalf("confirmed deletion returned %d, location %q", w.Code, w.Header().Get("Location"))
	}
	remaining, err = db.ListMessages(f.db, nil, f.session)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("confirmed deletion left messages: %v, %v", remaining, err)
	}
}

func TestChatListDeleteOffersDialogAndFullPageFallback(t *testing.T) {
	f := newFixture(t)
	h := NewChatHandlers(f.db, nil)
	list := get(h.List, "/chat", nil, nil).Body.String()
	for _, want := range []string{
		`data-delete-excerpt="The Quest"`,
		`id="session-delete-dialog"`,
		`<noscript><form method="post" action="` + fmt.Sprintf("/chat/%d/delete", f.session) + `"`,
		"all its messages",
	} {
		if !strings.Contains(list, want) {
			t.Errorf("missing %q in chat list", want)
		}
	}
	r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/chat/%d/delete", f.session), nil)
	r.SetPathValue("id", fmt.Sprint(f.session))
	w := httptest.NewRecorder()
	h.Delete(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "all its messages") {
		t.Errorf("unconfirmed deletion should render the full-page warning, got %d", w.Code)
	}
	if _, err := db.GetSession(f.db, nil, f.session); err != nil {
		t.Fatalf("unconfirmed deletion must leave the session in place: %v", err)
	}
}

func TestChatMessageDeleteOffersPlainTextExcerpt(t *testing.T) {
	f := newFixture(t)
	h := ChatHandlers{DB: f.db}
	content := "<b> Bonjour\n" + strings.Repeat("é", 130)
	id, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "user", Content: content})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/chat", nil)
	r.SetPathValue("id", fmt.Sprint(f.session))
	h.Show(w, r)
	body := w.Body.String()
	for _, want := range []string{
		`id="message-delete-dialog"`,
		fmt.Sprintf(`action="/chat/%d/messages/%d/delete"`, f.session, id),
		`data-delete-excerpt="&lt;b&gt; Bonjour ` + strings.Repeat("é", 107) + `…"`,
		`name="confirm" value="1"`,
		`autofocus`,
		"this message and every message after it",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// A reply in a one-character chat is stored as "narrator" but must keep
// the character's name, as it had while streaming; group chats say Narrator.
func TestDisplayMessages_NarratorNamedInSingleCharacterChat(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	sessionID, err := db.CreateSession(sqlDB, nil, db.Session{Title: "t", BackendProfileID: 1})
	if err != nil {
		t.Fatal(err)
	}
	h := ChatHandlers{DB: sqlDB}
	speaker := func() string {
		out, err := h.displayMessages(t.Context(), nil, db.Session{ID: sessionID}, []db.ChatMessage{{Role: "narrator", Content: "x"}})
		if err != nil {
			t.Fatal(err)
		}
		return out[0].Speaker
	}
	for i, name := range []string{"Veyra", "Maelis"} {
		id, err := db.CreateCharacterCard(sqlDB, nil, db.CharacterCard{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sqlDB.Exec(`INSERT INTO session_characters VALUES (?, ?, ?)`, sessionID, id, i); err != nil {
			t.Fatal(err)
		}
		want := map[int]string{0: "Veyra", 1: ""}[i]
		if got := speaker(); got != want {
			t.Fatalf("%d character(s): speaker = %q, want %q", i+1, got, want)
		}
	}
}

// Streamed tokens arrive already styled: the preview shows *actions* and
// "dialogue" in colour while the reply is still being written.
func TestChatStreamTokensAreStyled(t *testing.T) {
	sse := "data: {\"choices\":[{\"delta\":{\"content\":\"*She nods.* \"}}]}\n\n" +
		"data: {\"choices\":[{\"delta\":{\"content\":\"\\\"Come <in>.\\\"\"}}]}\n\ndata: [DONE]\n\n"
	h, sessionID := newReplyTestChat(t, func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
	})
	r := httptest.NewRequest("GET", "/chat/1/stream", nil)
	r.SetPathValue("id", strconv.FormatInt(sessionID, 10))
	w := httptest.NewRecorder()
	h.Stream(w, r)
	body := w.Body.String()
	for _, want := range []string{
		"event: token\ndata: <span class=\"action\">She nods.</span>",
		`<strong class="dialogue">&#34;Come &lt;in&gt;.&#34;</strong>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	// The saved message's edit box keeps the raw text; only the tokens matter.
	if tokens, _, _ := strings.Cut(body, `id="live"`); strings.Contains(tokens, "*She") {
		t.Errorf("raw asterisks streamed: %s", tokens)
	}
}

func TestNarratorCardPlaceholders(t *testing.T) {
	persona := db.Persona{Name: "Z", Description: "a pilot"}
	cards := []db.CharacterCard{{Name: "Lily and Ember"}, {Name: "Veyra"}, {Name: "Tam"}}
	for count, want := range []string{"", "Lily and Ember", "Lily and Ember and Veyra", "Lily and Ember, Veyra and Tam"} {
		prompt := buildNarratorPrompt("{{User}}/{{persona_name}}; {{user_description}}/{{persona_description}}; [{{CHAR}}]", persona, cards[:count], "", "", db.GameState{}, "en")
		if !strings.HasPrefix(prompt, "Z/Z; a pilot/a pilot; ["+want+"]\n\n") {
			t.Errorf("unexpected prompt with %d cards: %q", count, prompt)
		}
	}
}

func TestLegacyCardMacros(t *testing.T) {
	got := substituteCardMacros("{{User}}, {{CHAR}}, {{Character}}, <user>, <BOT>", "Z", "Veyra")
	if got != "Z, Veyra, Veyra, Z, Veyra" {
		t.Errorf("unexpected expansion: %q", got)
	}
}

func TestAlternateRoles(t *testing.T) {
	in := []llmclient.Message{
		{Role: "system", Content: "sys"},
		{Role: "assistant", Content: "greeting"},
		{Role: "assistant", Content: "more"},
		{Role: "user", Content: "hi"},
		{Role: "user", Content: "again"},
		{Role: "assistant", Content: "reply"},
	}
	want := []llmclient.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: sceneStartPlaceholder},
		{Role: "assistant", Content: "greeting\n\nmore"},
		{Role: "user", Content: "hi\n\nagain"},
		{Role: "assistant", Content: "reply"},
	}
	got := alternateRoles(in)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestModelContextBudget(t *testing.T) {
	for _, tc := range []struct {
		params map[string]float64
		want   int
	}{
		{nil, 24000},
		{map[string]float64{"context_size": 8192}, 20736},
		{map[string]float64{"context_size": 8192, "max_tokens": 2048}, 17664},
		{map[string]float64{"context_size": 512}, 1000},
	} {
		if got := modelContextBudget(tc.params, 24000); got != tc.want {
			t.Errorf("%v: got %d, want %d", tc.params, got, tc.want)
		}
	}
}

func TestNarratorSummaryBudget(t *testing.T) {
	empty := buildNarratorPrompt(db.DefaultSystemPromptTemplate, db.DefaultPersona, nil, "lore", "", db.GameState{}, "en")
	if strings.Contains(empty, "Story so far:") || strings.Contains(empty, "{{summary}}") {
		t.Fatal(empty)
	}
	history := []db.ChatMessage{{Role: "user", Content: "old"}, {Role: "user", Content: "go"}}
	budget := len([]rune(empty)) + 5
	for _, summary := range []string{"", "The queen returned."} {
		msgs, dropped, _ := buildNarratorMessages(db.DefaultSystemPromptTemplate, db.DefaultPersona, nil, "lore", summary, db.GameState{}, history, budget, "en")
		if summary == "" && dropped != 0 || summary != "" && (dropped != 1 || !strings.Contains(msgs[0].Content, "lore\n\nStory so far:\n"+summary)) {
			t.Fatalf("dropped %d, prompt %q", dropped, msgs[0].Content)
		}
	}
}
