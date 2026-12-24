package web

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imageclient"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
	"github.com/Lord-ZuzurNC/AIvalon/internal/prompt"
)

type ChatHandlers struct {
	DB    *sql.DB
	Gate  *VaultGate
	Comfy interface {
		Ensure(context.Context) (string, error)
		Touch()
		RemoveOutput(imageclient.Output) error
		SweepOutputs() error
	}

	replyFailures *chatReplyFailures
	activeReplies *sync.Map // session ID to activeReply
}

type chatReplyFailure struct {
	messageID    int64
	regenerateID int64
	continuing   bool
	key          string
	profile      string
	detail       string
}

type chatReplyFailures struct {
	mu        sync.Mutex
	bySession map[int64]chatReplyFailure
}

func NewChatHandlers(sqlDB *sql.DB, gate *VaultGate) ChatHandlers {
	return ChatHandlers{DB: sqlDB, Gate: gate, activeReplies: &sync.Map{}, replyFailures: &chatReplyFailures{
		bySession: make(map[int64]chatReplyFailure),
	}}
}

func (h ChatHandlers) lastReplyFailure(sessionID, messageID int64) chatReplyFailure {
	if failures := h.replyFailures; failures != nil {
		failures.mu.Lock()
		failure := failures.bySession[sessionID]
		failures.mu.Unlock()
		if failure.messageID == messageID {
			return failure
		}
	}
	return chatReplyFailure{key: "chat.no_reply_yet"}
}

func (h ChatHandlers) setReplyFailure(sessionID int64, failure chatReplyFailure) {
	if failures := h.replyFailures; failures != nil {
		failures.mu.Lock()
		defer failures.mu.Unlock()
		if failure.key == "" {
			delete(failures.bySession, sessionID)
			return
		}
		failures.bySession[sessionID] = failure
	}
}

// DisplayMessage is the view-model for one rendered chat line: who's
// speaking (persona name for "user", "World" for the narrator), the raw
// content (needed verbatim for the Edit textarea and the Copy button —
// ContentHTML is already escaped/styled, not a round-trippable source),
// and the message already run through formatMessageContent into safe,
// styled HTML.
type DisplayMessage struct {
	ID               int64
	Role             string
	Speaker          string
	Content          string
	ContentHTML      string
	ImagePath        string // "image" role only — relative to web/static
	AlternativeIndex int
	AlternativeCount int
	OpeningGreeting  bool
	Stopped          bool
}

func (h ChatHandlers) List(w http.ResponseWriter, r *http.Request) {
	total, err := db.CountSessions(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	pager := newPager(r, "/chat", total, listPageSize)
	sessions, err := db.ListSessions(h.DB, pager.Size, pager.Offset())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	profiles, err := db.ListBackendProfiles(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Chat's own picker is LLM-only: an "image" kind backend (A1111/
	// Forge) doesn't speak the chat-completions shape a session needs
	// to talk — see imageGenForm's mirror-image filter for the image
	// side, and Create's Kind check for the server-side half of this.
	llmProfiles := make([]db.BackendProfile, 0, len(profiles))
	for _, p := range profiles {
		if p.Kind == "llm" {
			llmProfiles = append(llmProfiles, p)
		}
	}
	personas, err := db.ListPersonas(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	characters, err := db.ListCharacterCards(h.DB, -1, 0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	lorebooks, err := db.ListLorebooks(h.DB, -1, 0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	presets, err := db.ListImagePresets(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	render(w, r, ChatListPage(sessions, pager, llmProfiles, personas, characters, lorebooks, presets, len(imageProfiles(profiles)) > 0))
}

func chatExcerpt(content string) string {
	text := strings.Join(strings.Fields(strings.ReplaceAll(content, "*", "")), " ")
	runes := []rune(text)
	if len(runes) > 120 {
		return strings.TrimSpace(string(runes[:119])) + "…"
	}
	return text
}

func relativeChatTime(ctx context.Context, timestamp string, now time.Time) string {
	created, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return ""
	}
	age := now.Sub(created)
	switch {
	case age >= 24*time.Hour:
		return i18n.T(ctx, "chat.activity_days", "count", strconv.Itoa(int(age/(24*time.Hour))))
	case age >= time.Hour:
		return i18n.T(ctx, "chat.activity_hours", "count", strconv.Itoa(int(age/time.Hour)))
	case age >= time.Minute:
		return i18n.T(ctx, "chat.activity_minutes", "count", strconv.Itoa(int(age/time.Minute)))
	default:
		return i18n.T(ctx, "chat.activity_now")
	}
}

func isAIMessage(role string) bool {
	return role == "narrator" || role == "character"
}

func (h ChatHandlers) Create(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	profileID, err := strconv.ParseInt(r.FormValue("backend_profile_id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "chat.model_required"), http.StatusBadRequest)
		return
	}
	// A session's backend must be able to chat — reject anything that
	// isn't Kind "llm" (an "image" profile picked here is exactly the
	// bug the picker filter above also exists to prevent at the UI
	// level; this is the server-side half, same shape as GenerateImage's
	// own Kind check for the image side).
	if profile, err := db.GetBackendProfile(h.DB, profileID); err != nil || profile.Kind != "llm" {
		http.Error(w, i18n.T(r.Context(), "chat.model_invalid"), http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = i18n.T(r.Context(), "chat.title_placeholder")
	}
	// vault=1: the Vault's Chats-tab "+" — see CharacterHandlers.Create.
	session := db.Session{Title: title, BackendProfileID: profileID, IsVaulted: r.FormValue("vault") == "1"}
	if personaID, err := strconv.ParseInt(r.FormValue("persona_id"), 10, 64); err == nil {
		session.PersonaID = personaID
	}
	if lorebookID, err := strconv.ParseInt(r.FormValue("lorebook_id"), 10, 64); err == nil {
		session.LorebookID = lorebookID
	}
	// Default image preset (optional) — same validation SetImagePreset
	// already applies: a 0/empty value is left unset (defaultImageParams),
	// anything else must actually exist.
	if presetID, err := strconv.ParseInt(r.FormValue("image_preset_id"), 10, 64); err == nil && presetID != 0 {
		if _, err := db.GetImagePreset(h.DB, presetID); err != nil {
			http.Error(w, "no such image preset", http.StatusBadRequest)
			return
		}
		session.ImagePresetID = presetID
	}

	// The first attached character supplies the opening greeting and its
	// alternatives. It is read before the session exists, so a vaulted card
	// the request cannot open refuses the whole creation.
	var greetings []string
	var firstCharacterID int64
	for _, idStr := range r.Form["character_ids"] {
		cardID, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			continue
		}
		card, err := db.GetCharacterCard(h.DB, h.textKey(r), cardID)
		if vaultTextRefused(w, r, h.DB, err) {
			return
		} else if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		firstCharacterID = cardID
		personaName := h.resolvePersona(session).Name
		for _, greeting := range append([]string{card.FirstMessage}, card.AlternateGreetings...) {
			if strings.TrimSpace(greeting) != "" {
				greetings = append(greetings, prompt.SubstituteCardMacros(greeting, personaName, card.Name))
			}
		}
		break
	}

	id, err := db.CreateSession(h.DB, h.textKey(r), session)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	for i, idStr := range r.Form["character_ids"] {
		cardID, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			continue
		}
		if err := db.AttachCharacterToSession(h.DB, id, cardID, i); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if len(greetings) > 0 {
		msg := db.ChatMessage{SessionID: id, Role: "character", CharacterCardID: firstCharacterID}
		if err := db.CreateOpeningGreeting(h.DB, h.textKey(r), msg, greetings); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	http.Redirect(w, r, chatURL(id, session.IsVaulted), http.StatusSeeOther)
}

func chatURL(id int64, vaulted bool) string {
	if vaulted {
		return fmt.Sprintf("/vault/chat/%d", id)
	}
	return fmt.Sprintf("/chat/%d", id)
}

func (h ChatHandlers) sessionURL(id int64) string {
	session, _ := db.GetSession(h.DB, nil, id)
	return chatURL(id, session.IsVaulted)
}

func (h ChatHandlers) ShowVault(w http.ResponseWriter, r *http.Request) {
	if !h.Gate.Unlocked(r) {
		renderVaultLocked(w, r, h.DB)
		return
	}
	h.show(w, r, true)
}

func (h ChatHandlers) Show(w http.ResponseWriter, r *http.Request) {
	h.show(w, r, false)
}

func (h ChatHandlers) show(w http.ResponseWriter, r *http.Request, vaultRoute bool) {
	session, messages, err := h.loadSession(r)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if vaultRoute && !session.IsVaulted {
		http.NotFound(w, r)
		return
	}
	// A vaulted session's direct URL must refuse an unlocked-vault-less
	// browser the same way the vault's own list would — otherwise
	// hiding it from /chat's list is cosmetic, not real: anyone who
	// knows or bookmarks /chat/{id} could still open it straight away.
	if session.IsVaulted && !h.Gate.Unlocked(r) {
		renderVaultLocked(w, r, h.DB)
		return
	}
	display, err := h.displayMessages(r.Context(), h.textKey(r), session, messages)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var failure chatReplyFailure
	if len(messages) > 0 && messages[len(messages)-1].Role == "user" {
		last := messages[len(messages)-1]
		if last.Stopped {
			failure.key = "chat.reply_stopped_before_start"
		} else {
			failure = h.lastReplyFailure(session.ID, last.ID)
		}
	}
	bgOptions, err := h.backgroundOptions(r.Context(), h.textKey(r), session)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	info, err := h.sessionInfo(h.textKey(r), session)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	imageForm, err := h.imageGenForm()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	imageForm.BusyKey = h.imageBusyKey(session.ID)
	if len(imageForm.Profiles) > 0 && !DemoMode {
		profile, _ := db.GetBackendProfile(h.DB, session.BackendProfileID)
		imageForm.VRAMWarning = imageVRAMWarning(profile)
		if progress, _ := imagegen.Status(); progress.SessionID == session.ID && imageJobRunning(progress.Step) {
			imageForm.Progress = progress
		}
	}
	action, target := requestedReplyAction(r, messages)
	var streamURL string
	var previousID int64
	replacePrevious := false
	if target != nil || (len(messages) > 0 && messages[len(messages)-1].Role == "user" && r.URL.Query().Get("reply") == "1") {
		streamURL = fmt.Sprintf("/chat/%d/stream?token=%s", session.ID, rand.Text())
		if target != nil {
			previousID = target.ID
			replacePrevious = action == "regenerate" || replyLooksCut(*target)
			streamURL += fmt.Sprintf("&%s=%d", action, previousID)
		}
	} else if len(messages) > 0 && messages[len(messages)-1].Role == "user" && failure.key == "" {
		failure = chatReplyFailure{key: "chat.no_reply_yet", profile: info.BackendProfileName}
	}
	notice := chatActionNotice(r.URL.Query().Get("notice"))
	render(w, r, ChatPage(session, display, failure, streamURL, previousID, replacePrevious, action == "continue", notice, resolveSessionCover(session.ID, info.Characters), bgOptions, info, imageForm))
}

// SessionInfo is the right-hand panel's "what's attached to this
// session" summary — one query per related table, each optional
// (PersonaID/LorebookID are 0 until set; Characters can be empty for a
// freeform chat). ActiveLorebookEntries is filtered to Enabled==true
// only: "active" here means "this entry's own on/off switch in World",
// not "triggered by the last message" — that's a per-turn, per-message
// computation (see formatMessageContent's lorebook injection) that
// doesn't have a single stable answer to show in a static panel.
type SessionInfo struct {
	BackendProfileName    string
	Persona               db.Persona
	LorebookName          string
	ActiveLorebookEntries []db.LorebookEntry
	Characters            []db.CharacterCard
}

func (h ChatHandlers) sessionInfo(key []byte, session db.Session) (SessionInfo, error) {
	info := SessionInfo{Persona: db.DefaultPersona}
	if session.BackendProfileID != 0 {
		profile, err := db.GetBackendProfile(h.DB, session.BackendProfileID)
		if err != nil {
			return info, err
		}
		info.BackendProfileName = profile.Name
	}
	if session.PersonaID != 0 {
		persona, err := db.GetPersona(h.DB, session.PersonaID)
		if err != nil {
			return info, err
		}
		info.Persona = persona
	}
	if session.LorebookID != 0 {
		book, err := db.GetLorebook(h.DB, session.LorebookID)
		if err != nil {
			return info, err
		}
		info.LorebookName = book.Name
		entries, err := db.ListLorebookEntries(h.DB, key, session.LorebookID)
		if err != nil {
			return info, err
		}
		for _, e := range entries {
			if e.Enabled {
				info.ActiveLorebookEntries = append(info.ActiveLorebookEntries, e)
			}
		}
	}
	characters, err := db.ListCharacterCardsForSession(h.DB, key, session.ID)
	if err != nil {
		return info, err
	}
	info.Characters = characters
	return info, nil
}

// BackgroundOption is one entry in the "use this as wallpaper" picker —
// always sourced from an image the session already has access to
// (its Lorebook's cover, or an attached Character's portrait), never
// an arbitrary upload of its own; see SetBackground for why that
// matters.
type BackgroundOption struct {
	Label string
	Path  string
}

func (h ChatHandlers) backgroundOptions(ctx context.Context, key []byte, session db.Session) ([]BackgroundOption, error) {
	var opts []BackgroundOption
	if session.LorebookID != 0 {
		book, err := db.GetLorebook(h.DB, session.LorebookID)
		if err != nil {
			return nil, err
		}
		if book.ImagePath != "" {
			opts = append(opts, BackgroundOption{Label: i18n.T(ctx, "chat.background_world", "name", book.Name), Path: book.ImagePath})
		}
	}
	characters, err := db.ListCharacterCardsForSession(h.DB, key, session.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range characters {
		if c.ImagePath != "" {
			opts = append(opts, BackgroundOption{Label: i18n.T(ctx, "chat.background_character", "name", c.Name), Path: c.ImagePath})
		}
	}
	return opts, nil
}

// SetBackground only ever accepts a path that's currently one of this
// session's own backgroundOptions (or "" to clear) — never whatever a
// POST body happens to contain. A free-text path here would land raw
// inside a CSS url(...) in ChatPage's style attribute; restricting it
// to known, already-uploaded, MIME-sniffed image paths closes that off
// at the source instead of trying to sanitize arbitrary CSS later.
func (h ChatHandlers) SetBackground(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	session, err := db.GetSession(h.DB, nil, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if session.IsVaulted && !h.Gate.Unlocked(r) {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	_, hasFit := r.Form["background_fit"]
	fit := r.Form.Get("background_fit")
	if hasFit {
		switch fit {
		case "fill", "fit", "stretch", "tile":
		default:
			http.Error(w, "invalid background fit", http.StatusBadRequest)
			return
		}
	}
	path := r.Form.Get("background_image_path")
	if path != "" {
		opts, err := h.backgroundOptions(r.Context(), h.textKey(r), session)
		if vaultTextRefused(w, r, h.DB, err) {
			return
		} else if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		valid := false
		for _, o := range opts {
			if o.Path == path {
				valid = true
				break
			}
		}
		if !valid {
			http.Error(w, "not one of this session's available images", http.StatusBadRequest)
			return
		}
	}
	if _, hasPath := r.Form["background_image_path"]; hasPath {
		if err := db.UpdateSessionBackground(h.DB, id, path); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if hasFit {
		if err := db.UpdateSessionBackgroundFit(h.DB, id, fit); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if r.Header.Get("Accept") == "application/json" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, chatURL(id, session.IsVaulted), http.StatusSeeOther)
}

func (h ChatHandlers) SetSummary(w http.ResponseWriter, r *http.Request) {
	session, ok := h.summarySession(w, r)
	if !ok {
		return
	}
	id := session.ID
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	summary := r.Form.Get("summary")
	if utf8.RuneCountInString(summary) > 8000 {
		http.Error(w, "summary too long", http.StatusBadRequest)
		return
	}
	until, err := strconv.ParseInt(r.PostForm.Get("summary_until_id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid summary cutoff", 400)
		return
	}
	session.SummaryUntilID = until
	saved, err := db.SaveSummary(h.DB, h.textKey(r), session, summary, until)
	if err == nil && !saved {
		http.Error(w, i18n.T(r.Context(), "chat.summary_stale"), 409)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if r.Header.Get("Accept") == "application/json" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, chatURL(id, session.IsVaulted), http.StatusSeeOther)
}

type sessionCover struct {
	Image   string
	Initial string
	Variant int
}

var placeholderCoverImages = [...]string{
	"/static/placeholders/lorebook-1.svg",
	"/static/placeholders/lorebook-2.svg",
	"/static/placeholders/lorebook-3.svg",
	"/static/placeholders/lorebook-4.svg",
}

func resolveSessionCover(sessionID int64, characters []db.CharacterCard) sessionCover {
	if len(characters) > 0 && characters[0].ImagePath != "" {
		return sessionCover{Image: imageSrc(characters[0].ImagePath)}
	}
	variant := int(sessionID % int64(len(placeholderCoverImages)))
	if len(characters) == 1 {
		for _, initial := range strings.TrimSpace(characters[0].Name) {
			return sessionCover{Initial: string(initial), Variant: variant}
		}
	}
	return sessionCover{Image: placeholderCoverImages[variant]}
}

// vaultBlocks loads session id and reports whether it's vaulted and
// this browser hasn't unlocked the vault — every /chat/{id}/* route
// that can read or mutate a session (not just Show/Stream) needs this
// check, or hiding a session from the list is purely cosmetic: its
// direct URL, its Duplicate/Branch copies, and its message edits would
// all still go through untouched.
func (h ChatHandlers) vaultBlocks(r *http.Request, id int64) (bool, error) {
	session, err := db.GetSession(h.DB, nil, id)
	if err != nil {
		return false, err
	}
	return session.IsVaulted && !h.Gate.Unlocked(r), nil
}

func (h ChatHandlers) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if blocked, err := h.vaultBlocks(r, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	} else if blocked {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	// Collected before the delete, checked after: a Branch/Duplicate
	// copy can point at the same file from a DIFFERENT session (see
	// deleteWithSessions' own comment), so a path is only safe to
	// remove from disk once nothing anywhere still references it.
	session, err := db.GetSession(h.DB, h.textKey(r), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if r.FormValue("confirm") != "1" {
		render(w, r, DeleteConfirmPage("chats", session.Title, fmt.Sprintf("/chat/%d/delete", id), vaultHome("chats", session.IsVaulted), nil, "chat.delete_session_warning"))
		return
	}
	candidates, err := db.ImagePathsForSession(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := db.DeleteSession(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.setReplyFailure(id, chatReplyFailure{})
	if orphaned, err := db.OrphanedImagePaths(h.DB, candidates); err == nil {
		for _, p := range orphaned {
			removeUploadedFile(p)
		}
	}
	http.Redirect(w, r, vaultHome("chats", session.IsVaulted), http.StatusSeeOther)
}

// Duplicate clones a whole session (see db.DuplicateSession) and
// redirects into the copy — unlike Branch, there's no cutoff message to
// pick: this is a full clone, reachable straight from the session list.
func (h ChatHandlers) Duplicate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if blocked, err := h.vaultBlocks(r, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	} else if blocked {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	newID, err := db.DuplicateSession(h.DB, h.textKey(r), id, i18n.T(r.Context(), "chat.copy_suffix"))
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, h.sessionURL(newID), http.StatusSeeOther)
}

func (h ChatHandlers) PostMessage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	session, err := db.GetSession(h.DB, nil, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if session.IsVaulted && !h.Gate.Unlocked(r) {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	r.ParseForm()
	content := strings.TrimSpace(strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n"))
	if content == "" {
		http.Redirect(w, r, h.sessionURL(id), http.StatusSeeOther)
		return
	}
	profile, err := db.GetBackendProfile(h.DB, session.BackendProfileID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if db.IsBundledLlama(profile) {
		release, ok := gpulock.TryShared()
		if !ok {
			http.Error(w, i18n.T(r.Context(), "chat.image_in_progress"), http.StatusConflict)
			return
		}
		defer release()
	}
	if _, err := db.CreateMessage(h.DB, h.textKey(r), db.ChatMessage{SessionID: id, Role: "user", Content: content}); vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	location := h.sessionURL(id) + "?reply=1"
	if r.FormValue("composer") == "1" {
		location += "&sent=1"
	}
	http.Redirect(w, r, location, http.StatusSeeOther)
}

// messageIDs pulls {id} and {messageID} out of the route, checks the
// message actually belongs to that session (without that check, a
// crafted request could edit/delete/regenerate/branch a message that
// lives in someone else's chat, since the two path params aren't
// otherwise linked), and refuses the whole thing if the session is
// vaulted and this browser hasn't unlocked it — Regenerate/Branch/Edit/
// DeleteMessage all share this one gate.
func (h ChatHandlers) messageIDs(r *http.Request) (sessionID, messageID int64, err error) {
	sessionID, err = strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid session id")
	}
	messageID, err = strconv.ParseInt(r.PathValue("messageID"), 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid message id")
	}
	if blocked, err := h.vaultBlocks(r, sessionID); err != nil {
		return 0, 0, err
	} else if blocked {
		return 0, 0, fmt.Errorf("session %d is locked", sessionID)
	}
	msg, err := db.GetMessage(h.DB, h.textKey(r), messageID)
	if err != nil {
		return 0, 0, err
	}
	if msg.SessionID != sessionID {
		return 0, 0, fmt.Errorf("message %d does not belong to session %d", messageID, sessionID)
	}
	return sessionID, messageID, nil
}

func chatActionNotice(key string) string {
	switch key {
	case "chat.action_invalid_message", "chat.action_failed", "chat.regenerate_latest_only",
		"chat.edit_invalid_message", "chat.edit_content_required", "chat.edit_regenerate_latest_user_only",
		"chat.edit_invalid_mode", "chat.alternative_unavailable":
		return key
	}
	return ""
}

func (h ChatHandlers) chatActionError(w http.ResponseWriter, r *http.Request, key string, status int) {
	if id, err := strconv.ParseInt(r.PathValue("id"), 10, 64); err == nil && r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, h.sessionURL(id)+"?notice="+key, http.StatusSeeOther)
		return
	}
	http.Error(w, i18n.T(r.Context(), key), status)
}

func replyActionQuery(id int64, continuing bool) string {
	if continuing {
		return fmt.Sprintf("continue=%d", id)
	}
	return fmt.Sprintf("regenerate=%d", id)
}

// The character's first line is authored on the card. Generated lines
// use the narrator role, or the character role in older conversations.
func isOpeningGreeting(index int, m db.ChatMessage) bool {
	return index == 0 && m.Role == "character"
}

func canRegenerateReply(index int, m db.ChatMessage) bool {
	return isAIMessage(m.Role) && !isOpeningGreeting(index, m)
}

func requestedReplyAction(r *http.Request, messages []db.ChatMessage) (string, *db.ChatMessage) {
	for _, action := range []string{"regenerate", "continue"} {
		id, err := strconv.ParseInt(r.URL.Query().Get(action), 10, 64)
		if err == nil && len(messages) > 0 {
			last := &messages[len(messages)-1]
			if last.ID == id && canRegenerateReply(len(messages)-1, *last) {
				return action, last
			}
		}
	}
	return "", nil
}

func replyLooksCut(reply db.ChatMessage) bool {
	if reply.Stopped || reply.FinishReason == "length" || reply.FinishReason == "repetition" {
		return true
	}
	if reply.FinishReason == "stop" {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(strings.TrimSpace(reply.Content))
	return last != utf8.RuneError && !strings.ContainsRune(`.!?…"”»’*`, last)
}

// joinContinuation drops the longest matching suffix at a word boundary.
// Preserve the model's leading whitespace (or lack of it for a split word).
func continuationText(content string) string {
	// Preserve the spacing in an unlabelled answer, especially when
	// the continuation completes a word that was cut in half.
	if stripped := prompt.StripLeadingLabel(content, []string{"World", "Narrator"}); stripped != content {
		return " " + stripped
	}
	return content
}

func joinContinuation(previous, continuation string) string {
	extra := strings.TrimLeftFunc(continuation, unicode.IsSpace)
	for maxOverlap := min(len(previous), len(extra)); maxOverlap >= 4; maxOverlap-- {
		start := len(previous) - maxOverlap
		if start > 0 {
			before, _ := utf8.DecodeLastRuneInString(previous[:start])
			first, _ := utf8.DecodeRuneInString(previous[start:])
			if !utf8.RuneStart(previous[start]) || (unicode.IsLetter(before) && unicode.IsLetter(first)) {
				continue
			}
		}
		if strings.HasPrefix(extra, previous[start:]) {
			return previous + extra[maxOverlap:]
		}
	}
	return previous + continuation
}

func (h ChatHandlers) RegenerateMessage(w http.ResponseWriter, r *http.Request) {
	sessionID, messageID, err := h.messageIDs(r)
	if err != nil {
		h.chatActionError(w, r, "chat.action_invalid_message", http.StatusBadRequest)
		return
	}
	messages, err := db.ListMessages(h.DB, h.textKey(r), sessionID)
	if err != nil {
		h.chatActionError(w, r, "chat.action_failed", http.StatusInternalServerError)
		return
	}
	if len(messages) == 0 || messages[len(messages)-1].ID != messageID || !canRegenerateReply(len(messages)-1, messages[len(messages)-1]) {
		h.chatActionError(w, r, "chat.regenerate_latest_only", http.StatusBadRequest)
		return
	}
	query := replyActionQuery(messageID, r.PostFormValue("mode") == "continue")
	http.Redirect(w, r, h.sessionURL(sessionID)+"?"+query, http.StatusSeeOther)
}

func (h ChatHandlers) SelectAlternative(w http.ResponseWriter, r *http.Request) {
	sessionID, messageID, err := h.messageIDs(r)
	if err != nil {
		h.chatActionError(w, r, "chat.action_invalid_message", http.StatusBadRequest)
		return
	}
	index, err := strconv.Atoi(r.FormValue("index"))
	if err != nil || index < 0 {
		h.chatActionError(w, r, "chat.alternative_unavailable", http.StatusBadRequest)
		return
	}
	current, err := db.GetMessage(h.DB, h.textKey(r), messageID)
	if err != nil {
		h.chatActionError(w, r, "chat.action_failed", http.StatusInternalServerError)
		return
	}
	err = db.SelectReplyAlternative(h.DB, current, index)
	if errors.Is(err, db.ErrReplyChanged) {
		h.chatActionError(w, r, "chat.alternative_unavailable", http.StatusBadRequest)
		return
	}
	if err != nil {
		h.chatActionError(w, r, "chat.action_failed", http.StatusInternalServerError)
		return
	}
	focus := "alt-next"
	if index < current.AlternativeIndex {
		focus = "alt-prev"
	}
	http.Redirect(w, r, fmt.Sprintf("%s?focus=%s#%s", h.sessionURL(sessionID), focus, focus), http.StatusSeeOther)
}

var errReplyStopped = errors.New("reply stopped by user")

type activeReply struct {
	token  string
	cancel context.CancelCauseFunc
}

func (h ChatHandlers) StopReply(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if h.activeReplies != nil {
		if value, ok := h.activeReplies.Load(id); ok {
			reply := value.(activeReply)
			if reply.token != "" && reply.token == r.FormValue("token") {
				reply.cancel(errReplyStopped)
			}
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// BranchMessage forks the conversation up to and including messageID
// into a new session and redirects straight into it — see
// db.BranchSession for what "fork" copies.
func (h ChatHandlers) BranchMessage(w http.ResponseWriter, r *http.Request) {
	sessionID, messageID, err := h.messageIDs(r)
	if err != nil {
		h.chatActionError(w, r, "chat.action_invalid_message", http.StatusBadRequest)
		return
	}
	newSessionID, err := db.BranchSession(h.DB, h.textKey(r), sessionID, messageID, i18n.T(r.Context(), "chat.branch_suffix"))
	if err != nil {
		h.chatActionError(w, r, "chat.action_failed", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, h.sessionURL(newSessionID), http.StatusSeeOther)
}

// EditMessage saves a user or AI line. Regeneration also removes the later turns.
func (h ChatHandlers) EditMessage(w http.ResponseWriter, r *http.Request) {
	sessionID, messageID, err := h.messageIDs(r)
	if err != nil {
		h.chatActionError(w, r, "chat.action_invalid_message", http.StatusBadRequest)
		return
	}
	message, err := db.GetMessage(h.DB, h.textKey(r), messageID)
	if err != nil || (message.Role != "user" && !isAIMessage(message.Role)) {
		h.chatActionError(w, r, "chat.edit_invalid_message", http.StatusBadRequest)
		return
	}
	content := strings.TrimSpace(r.FormValue("content"))
	if content == "" {
		h.chatActionError(w, r, "chat.edit_content_required", http.StatusBadRequest)
		return
	}
	location := h.sessionURL(sessionID)
	mode := r.FormValue("mode")
	switch {
	case mode == "save":
		err = db.UpdateMessageContent(h.DB, h.textKey(r), messageID, content)
	case message.Role == "user" && (mode == "" || mode == "regenerate"):
		var edited bool
		edited, err = db.EditMessageAndDeleteLater(h.DB, h.textKey(r), sessionID, messageID, content)
		if err == nil && !edited {
			h.chatActionError(w, r, "chat.edit_regenerate_latest_user_only", http.StatusBadRequest)
			return
		}
		location += "?reply=1"
	default:
		h.chatActionError(w, r, "chat.edit_invalid_mode", http.StatusBadRequest)
		return
	}
	if err != nil {
		h.chatActionError(w, r, "chat.action_failed", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, location, http.StatusSeeOther)
}

// DeleteMessage removes a message and, per Lord's call, everything
// that came after it too.
func (h ChatHandlers) DeleteMessage(w http.ResponseWriter, r *http.Request) {
	sessionID, messageID, err := h.messageIDs(r)
	if err != nil {
		h.chatActionError(w, r, "chat.action_invalid_message", http.StatusBadRequest)
		return
	}
	if r.FormValue("confirm") != "1" {
		render(w, r, deleteConfirmDialog("chats", "", i18n.T(r.Context(), "chat.delete_message_title"),
			fmt.Sprintf("/chat/%d/messages/%d/delete", sessionID, messageID), h.sessionURL(sessionID), nil, "chat.delete_message_warning"))
		return
	}
	if err := db.DeleteMessagesFrom(h.DB, sessionID, messageID); err != nil {
		h.chatActionError(w, r, "chat.action_failed", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, h.sessionURL(sessionID), http.StatusSeeOther)
}

// Stream is the SSE endpoint. Every session is answered by the world, not
// by one fixed character's voice — Lord's call, after hitting the natural
// limit of the previous "one character replies" designs: no fixed
// per-character slot can express "ask Merlin, have him relay to
// Merlinette, and report back what she said" in one exchange, and that
// turned out to be a common, not rare, request. The world sees every
// attached character card and is free to narrate whichever of them (or,
// with none attached, characters it invents on the spot, GM-style) the
// moment calls for — see prompt.BuildNarratorPrompt. The world is explicitly
// forbidden from speaking or acting for the player.
//
// This replaced two earlier designs in the same build: forced
// round-robin (every character replies every round — caused identity
// crossover) and addressee classification (one LLM call decides who's
// being spoken to, then only they reply — fixed crossover but couldn't
// do relays). Both, and their tests, were deleted rather than left lying
// around unused.
//
// Live tokens are streamed as plain escaped text for immediate feedback;
// once the reply is complete and persisted, a final SSE event carries an
// out-of-band swap that replaces the live div with the same styled
// rendering (speaker name + quote/action formatting) a page reload would
// show — so the display ends up consistent with history instead of
// staying as flat streamed text.
//
// The model uses a child of the SSE request context. Both disconnecting
// and posting Stop cancel generation. Stop keeps the SSE connection open
// so it can receive the saved message or restore Retry if no text arrived.
func (h ChatHandlers) Stream(w http.ResponseWriter, r *http.Request) {
	// http.CrossOriginProtection (wired in cmd/aivalon's newHandler)
	// explicitly treats GET as a "safe" method and never blocks it —
	// correct for a handler that only reads, wrong for this one: it
	// triggers a real LLM call (billed, on whatever backend the user
	// configured) and writes the reply to the DB, so a hostile page
	// doing nothing more than <img src="http://127.0.0.1:4140/chat/1/
	// stream"> would make this app spend the user's API credits and
	// pollute their session. Sec-Fetch-Site is sent by every browser
	// since 2023. Only the app's own page (same-origin) or a user typing
	// the URL (none) pass; same-site counts as hostile too, since another
	// port on 127.0.0.1/localhost is same-site. Missing entirely (old
	// browser, or a non-browser client like curl) is let through, same
	// as CrossOriginProtection's own fallback.
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	session, messages, err := h.loadSession(r)
	if vaultTextRefused(w, r, h.DB, err) {
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if session.IsVaulted && !h.Gate.Unlocked(r) {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	action, target := requestedReplyAction(r, messages)
	continuing := action == "continue"
	var replacement *db.ChatMessage
	var targetID int64
	if target != nil {
		targetID = target.ID
		if !continuing || replyLooksCut(*target) {
			replacement = target
		}
		if !continuing {
			messages = messages[:len(messages)-1]
		}
	} else if r.URL.Query().Has("regenerate") || r.URL.Query().Has("continue") ||
		len(messages) == 0 || messages[len(messages)-1].Role != "user" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	generation, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	if h.activeReplies != nil {
		if _, running := h.activeReplies.LoadOrStore(session.ID, activeReply{r.URL.Query().Get("token"), cancel}); running {
			w.WriteHeader(http.StatusConflict)
			return
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, _ := w.(http.Flusher)
	defer func() {
		if h.activeReplies != nil {
			h.activeReplies.Delete(session.ID)
		}
		fmt.Fprint(w, "event: done\ndata: \n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}()
	if flusher != nil {
		flusher.Flush()
	}

	emitNotice := func(event string, failure chatReplyFailure) {
		var payload strings.Builder
		if err := replyFailure(session, failure, true).Render(r.Context(), &payload); err != nil {
			log.Printf("rendering chat stream notice: %v", err)
			return
		}
		fmt.Fprintf(w, "event: %s\n", event)
		emitRaw(w, flusher, payload.String())
	}
	profile, err := db.GetBackendProfile(h.DB, session.BackendProfileID)
	emitError := func(err error) {
		if r.Context().Err() != nil {
			return
		}
		if errors.Is(err, errReplyStopped) {
			err = nil
			if target == nil {
				err = db.SetPromptStopped(h.DB, messages[len(messages)-1], true)
			}
			if err == nil {
				emitNotice("reply-stopped", chatReplyFailure{key: "chat.reply_stopped_before_start", regenerateID: targetID, continuing: continuing})
				return
			}
		}
		failure := chatReplyFailure{
			regenerateID: targetID, continuing: continuing,
			key:     "chat.reply_failed",
			profile: profile.Name,
			detail:  err.Error(),
		}
		if profile.BaseURL != "" {
			failure.detail = strings.TrimRight(profile.BaseURL, "/") + "/chat/completions\n" + failure.detail
		}
		var networkError net.Error
		if profile.Name != "" && (errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, context.DeadlineExceeded) ||
			(errors.As(err, &networkError) && networkError.Timeout())) {
			failure.key = "chat.model_unreachable"
		}
		if errors.Is(err, db.ErrVaultKeyRequired) || errors.Is(err, db.ErrVaultKeyMismatch) {
			failure.key, failure.detail = "vault.text_key_required", ""
		}
		if target == nil {
			failure.messageID = messages[len(messages)-1].ID
			h.setReplyFailure(session.ID, failure)
		}
		emitNotice("reply-error", failure)
	}

	if err != nil {
		emitError(err)
		return
	}
	if db.IsBundledLlama(profile) {
		release, ok := gpulock.TryShared()
		if !ok {
			emitNotice("reply-error", chatReplyFailure{key: "chat.image_in_progress", regenerateID: targetID, continuing: continuing})
			return
		}
		defer release()
	}
	if target == nil && messages[len(messages)-1].Stopped {
		if resetErr := db.SetPromptStopped(h.DB, messages[len(messages)-1], false); resetErr != nil {
			emitError(resetErr)
			return
		}
		h.setReplyFailure(session.ID, chatReplyFailure{})
	}

	characters, err := db.ListCharacterCardsForSession(h.DB, h.textKey(r), session.ID)
	if err != nil {
		emitError(err)
		return
	}
	persona := h.resolvePersona(session)
	// Each token re-sends the whole reply so far, already styled, and the
	// preview swaps it in: *actions* and "dialogue" get their colours while
	// the reply is still streaming, not only once it is saved.
	emit := func(text string) {
		fmt.Fprint(w, "event: token\n")
		content := prompt.StripLeadingLabel(text, []string{"World", "Narrator"})
		if continuing && replacement != nil {
			content = joinContinuation(replacement.Content, continuationText(text))
		}
		emitRaw(w, flusher, formatMessageContent(r.Context(), content))
	}

	reply, ok := h.streamWorldReply(r.WithContext(generation), w, session, profile, persona, characters, messages, replacement, continuing, emit, emitError)
	if !ok || r.Context().Err() != nil {
		return
	}

	display, err := h.displayMessages(r.Context(), h.textKey(r), session, []db.ChatMessage{reply})
	if err != nil {
		emitError(err)
		return
	}
	var final strings.Builder
	final.WriteString(`<div id="live" hx-swap-oob="true" data-saved-reply>`)
	position := len(messages) + 1
	if continuing && replacement != nil {
		position--
	}
	for _, d := range display {
		if err := MessageBlock(session.ID, d, position, true, false).Render(r.Context(), &final); err != nil {
			emitError(err)
			return
		}
	}
	final.WriteString(`</div>`)
	// SSE's framing is line-based: each physical line of an event's
	// payload needs its own "data:" prefix, or a bare newline inside it
	// is read as "end of this event" instead of literal content (per
	// the spec's multi-line data convention). MessageBlock's own markup
	// never contains one (templ drops insignificant whitespace between
	// tags), but its data-content attribute carries the message's raw
	// text verbatim — and a multi-paragraph narrator reply legitimately
	// contains '\n'. emitRaw splits on that so the final swap survives
	// unscathed instead of silently truncating at the first blank line.
	emitRaw(w, flusher, final.String())
}

// emitRaw writes payload as one SSE event, prefixing every line with
// "data: " per the spec's documented way to send multi-line data.
// Normalizes \r\n/\r to \n first for the same reason as emit above: a
// bare \r is its own SSE line terminator per spec, and MessageBlock's
// data-content attribute carries a message's raw text verbatim, which
// can legitimately contain \r\n.
func emitRaw(w http.ResponseWriter, flusher http.Flusher, payload string) {
	payload = strings.ReplaceAll(strings.ReplaceAll(payload, "\r\n", "\n"), "\r", "\n")
	for _, line := range strings.Split(payload, "\n") {
		fmt.Fprintf(w, "data: %s\n", line)
	}
	fmt.Fprint(w, "\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// streamWorldReply is the one and only reply path: a single completion,
// voiced as the world rather than any character, free to narrate whoever
// the moment calls for.
func (h ChatHandlers) streamWorldReply(r *http.Request, w http.ResponseWriter, session db.Session, profile db.BackendProfile, persona db.Persona, characters []db.CharacterCard, history []db.ChatMessage, replacement *db.ChatMessage, continuing bool, emit func(string), emitError func(error)) (db.ChatMessage, bool) {
	settings, err := db.GetAppSettings(h.DB)
	if err != nil {
		emitError(err)
		return db.ChatMessage{}, false
	}
	budget := prompt.ModelContextBudget(profile.ModelParams, settings.ContextBudgetChars)
	lorebookContent, err := h.narratorLore(h.textKey(r), session, history, budget)
	if err != nil {
		emitError(err)
		return db.ChatMessage{}, false
	}
	var instruction string
	if continuing {
		instruction = "Advance the scene with a new narrator reply through the world and its other characters. Leave the player's persona to the player."
		if replacement != nil {
			instruction = "Continue the previous reply exactly where it was cut, even mid-word. Output only the missing continuation, including any needed leading space. Do not repeat any of the existing reply."
		}
		if budget > 0 {
			budget = max(1, budget-utf8.RuneCountInString(instruction))
		}
	}
	chatMessages, dropped, stillOverBudget := prompt.BuildNarratorMessages(settings.SystemPromptTemplate, persona, characters, lorebookContent, session.Summary, session.GameState, history, budget, settings.Language)
	if continuing {
		chatMessages = append(chatMessages, llmclient.Message{Role: "user", Content: instruction})
	}
	chatMessages = prompt.AlternateRoles(chatMessages)
	if dropped > 0 || stillOverBudget {
		// Never silent: logged server-side, and shown on the chat page
		// via an out-of-band swap into its #context-trim-notice live
		// region (same SSE+OOB mechanism as Stream's final swap, through
		// emitRaw so newlines can't break the event framing).
		if stillOverBudget {
			log.Printf("session %d: system prompt alone exceeds the %d-char context budget even after dropping %d message(s) — sending it oversized anyway", session.ID, budget, dropped)
		} else {
			log.Printf("session %d: left %d oldest message(s) out of the prompt to fit the %d-char context budget", session.ID, dropped, budget)
		}
		var notice strings.Builder
		if err := ContextTrimNotice(dropped, stillOverBudget, session.SummaryAuto).Render(r.Context(), &notice); err == nil {
			flusher, _ := w.(http.Flusher)
			emitRaw(w, flusher, notice.String())
		}
	}
	reply, err := prompt.StreamReply(r.Context(), profile, chatMessages, persona.Name, fmt.Sprintf("session %d", session.ID), emit, func() {
		var notice strings.Builder
		if rendErr := RunawayRepetitionNotice().Render(r.Context(), &notice); rendErr == nil {
			flusher, _ := w.(http.Flusher)
			emitRaw(w, flusher, notice.String())
		}
	})
	if err != nil {
		emitError(err)
		return db.ChatMessage{}, false
	}
	raw, content, finishReason := reply.Raw, reply.Content, reply.FinishReason
	if content == "" {
		if errors.Is(context.Cause(r.Context()), errReplyStopped) {
			emitError(errReplyStopped)
		} else if r.Context().Err() == nil {
			emitError(errors.New("backend returned an empty reply"))
		}
		return db.ChatMessage{}, false
	}
	msg := db.ChatMessage{
		SessionID:    session.ID,
		Role:         "narrator",
		Content:      content,
		Stopped:      r.Context().Err() != nil,
		FinishReason: finishReason,
	}
	if continuing && replacement != nil {
		msg.Content = strings.TrimRightFunc(joinContinuation(replacement.Content, continuationText(raw)), unicode.IsSpace)
		if msg.Content == replacement.Content {
			emitError(errors.New("backend repeated the existing reply without continuing"))
			return db.ChatMessage{}, false
		}
		msg, err = db.ExtendReply(h.DB, h.textKey(r), *replacement, msg)
	} else if replacement != nil {
		msg, err = db.AppendReplyAlternative(h.DB, h.textKey(r), *replacement, msg)
	} else {
		msg.ID, err = db.CreateNarratorReply(h.DB, h.textKey(r), msg, history[len(history)-1])
	}
	if err != nil {
		if r.Context().Err() != nil {
			log.Printf("session %d: saving interrupted reply: %v", session.ID, err)
		}
		emitError(err)
		return db.ChatMessage{}, false
	}
	h.setReplyFailure(session.ID, chatReplyFailure{})
	if session.GameStateSuggest && !msg.Stopped {
		h.startSuggestions(session.ID, h.textKey(r))
	}
	if session.SummaryAuto && dropped > 0 && !msg.Stopped {
		h.startSummary(summaryJob{session: session, profile: profile, persona: persona, characters: characters, history: history, dropped: dropped, budget: budget, language: settings.Language, key: h.textKey(r)})
	}
	return msg, true
}

// displayMessages resolves each stored message into its view-model: the
// speaker's actual name (persona for "user", the matching character for
// an old "character"-role row kept for history, "World" for "narrator")
// and the message content formatted into safe styled HTML.
func (h ChatHandlers) displayMessages(ctx context.Context, key []byte, session db.Session, messages []db.ChatMessage) ([]DisplayMessage, error) {
	characters, err := db.ListCharacterCardsForSession(h.DB, key, session.ID)
	if err != nil {
		return nil, err
	}
	persona := h.resolvePersona(session)

	out := make([]DisplayMessage, 0, len(messages))
	for index, m := range messages {
		speaker := "AI"
		switch m.Role {
		case "user":
			speaker = persona.Name
		case "character":
			if name := prompt.CharacterName(characters, m.CharacterCardID); name != "" {
				speaker = name
			}
		case "narrator":
			speaker = ""
			// One character: the reply is theirs, same name as while it streamed.
			if len(characters) == 1 {
				speaker = characters[0].Name
			}
		case "system":
			speaker = "System"
		case "image":
			speaker = ""
		}
		var alternativeCount int
		if index == len(messages)-1 && isAIMessage(m.Role) {
			alternativeCount, err = db.CountReplyAlternatives(h.DB, m.ID)
			if err != nil {
				return nil, err
			}
		}
		out = append(out, DisplayMessage{ID: m.ID, Role: m.Role, Speaker: speaker, Content: m.Content, ContentHTML: formatMessageContent(ctx, m.Content), ImagePath: m.ImagePath,
			AlternativeIndex: m.AlternativeIndex, AlternativeCount: alternativeCount, OpeningGreeting: isOpeningGreeting(index, m), Stopped: m.Stopped})
	}
	return out, nil
}

func (h ChatHandlers) resolvePersona(session db.Session) db.Persona {
	if session.PersonaID != 0 {
		if p, err := db.GetPersona(h.DB, session.PersonaID); err == nil {
			return p
		}
	}
	return db.DefaultPersona
}

func (h ChatHandlers) loadSession(r *http.Request) (db.Session, []db.ChatMessage, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return db.Session{}, nil, errors.New(i18n.T(r.Context(), "common.invalid_id"))
	}
	session, err := db.GetSession(h.DB, h.textKey(r), id)
	if err != nil {
		return db.Session{}, nil, err
	}
	messages, err := db.ListMessages(h.DB, h.textKey(r), id)
	if err != nil {
		return db.Session{}, nil, err
	}
	return session, messages, nil
}

func (h ChatHandlers) narratorLore(key []byte, session db.Session, history []db.ChatMessage, budget int) (string, error) {
	var lorebookContent string
	if session.LorebookID != 0 {
		book, err := db.GetLorebook(h.DB, session.LorebookID)
		if err != nil {
			return "", err
		}
		entries, err := db.ListLorebookEntries(h.DB, key, session.LorebookID)
		if err != nil {
			return "", err
		}
		lorebookContent = prompt.ResolveLorebookContent(entries, history, book.ScanDepth, budget, prompt.DefaultProbabilityRoll)
	}
	return lorebookContent, nil
}
