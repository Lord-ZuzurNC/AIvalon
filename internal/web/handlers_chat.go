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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

type ChatHandlers struct {
	DB   *sql.DB
	Gate *VaultGate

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
		return fmt.Sprintf(i18n.T(ctx, "chat.activity_days"), int(age/(24*time.Hour)))
	case age >= time.Hour:
		return fmt.Sprintf(i18n.T(ctx, "chat.activity_hours"), int(age/time.Hour))
	case age >= time.Minute:
		return fmt.Sprintf(i18n.T(ctx, "chat.activity_minutes"), int(age/time.Minute))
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

	id, err := db.CreateSession(h.DB, session)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// The first attached character supplies the opening greeting and its alternatives.
	var greetings []string
	var firstCharacterID int64
	for i, idStr := range r.Form["character_ids"] {
		cardID, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			continue
		}
		if err := db.AttachCharacterToSession(h.DB, id, cardID, i); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if firstCharacterID == 0 {
			card, err := db.GetCharacterCard(h.DB, cardID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			firstCharacterID = cardID
			personaName := h.resolvePersona(session).Name
			for _, greeting := range append([]string{card.FirstMessage}, card.AlternateGreetings...) {
				if strings.TrimSpace(greeting) != "" {
					greetings = append(greetings, substituteCardMacros(greeting, personaName, card.Name))
				}
			}
		}
	}
	if len(greetings) > 0 {
		msg := db.ChatMessage{SessionID: id, Role: "character", CharacterCardID: firstCharacterID}
		if err := db.CreateOpeningGreeting(h.DB, msg, greetings); err != nil {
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
	session, _ := db.GetSession(h.DB, id)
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
	if err != nil {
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
	display, err := h.displayMessages(r.Context(), session, messages)
	if err != nil {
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
	bgOptions, err := h.backgroundOptions(r.Context(), session)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	info, err := h.sessionInfo(session)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	imageForm, err := h.imageGenForm()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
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

func (h ChatHandlers) sessionInfo(session db.Session) (SessionInfo, error) {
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
		entries, err := db.ListLorebookEntries(h.DB, session.LorebookID)
		if err != nil {
			return info, err
		}
		for _, e := range entries {
			if e.Enabled {
				info.ActiveLorebookEntries = append(info.ActiveLorebookEntries, e)
			}
		}
	}
	characters, err := db.ListCharacterCardsForSession(h.DB, session.ID)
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

func (h ChatHandlers) backgroundOptions(ctx context.Context, session db.Session) ([]BackgroundOption, error) {
	var opts []BackgroundOption
	if session.LorebookID != 0 {
		book, err := db.GetLorebook(h.DB, session.LorebookID)
		if err != nil {
			return nil, err
		}
		if book.ImagePath != "" {
			opts = append(opts, BackgroundOption{Label: fmt.Sprintf(i18n.T(ctx, "chat.background_world"), book.Name), Path: book.ImagePath})
		}
	}
	characters, err := db.ListCharacterCardsForSession(h.DB, session.ID)
	if err != nil {
		return nil, err
	}
	for _, c := range characters {
		if c.ImagePath != "" {
			opts = append(opts, BackgroundOption{Label: fmt.Sprintf(i18n.T(ctx, "chat.background_character"), c.Name), Path: c.ImagePath})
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
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	session, err := db.GetSession(h.DB, id)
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
		opts, err := h.backgroundOptions(r.Context(), session)
		if err != nil {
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
	saved, err := db.SaveSummary(h.DB, session, summary, until)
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
	session, err := db.GetSession(h.DB, id)
	if err != nil {
		return false, err
	}
	return session.IsVaulted && !h.Gate.Unlocked(r), nil
}

func (h ChatHandlers) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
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
	session, err := db.GetSession(h.DB, id)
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
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	if blocked, err := h.vaultBlocks(r, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	} else if blocked {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	newID, err := db.DuplicateSession(h.DB, id, i18n.T(r.Context(), "chat.copy_suffix"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, h.sessionURL(newID), http.StatusSeeOther)
}

func (h ChatHandlers) PostMessage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	if blocked, err := h.vaultBlocks(r, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	} else if blocked {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	r.ParseForm()
	content := strings.TrimSpace(strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n"))
	if content == "" {
		http.Redirect(w, r, h.sessionURL(id), http.StatusSeeOther)
		return
	}
	if _, err := db.CreateMessage(h.DB, db.ChatMessage{SessionID: id, Role: "user", Content: content}); err != nil {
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
	msg, err := db.GetMessage(h.DB, messageID)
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
	if stripped := stripLeadingLabel(content, []string{"World", "Narrator"}); stripped != content {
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
	messages, err := db.ListMessages(h.DB, sessionID)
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
	current, err := db.GetMessage(h.DB, messageID)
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
		http.Error(w, "invalid id", http.StatusBadRequest)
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
	newSessionID, err := db.BranchSession(h.DB, sessionID, messageID, i18n.T(r.Context(), "chat.branch_suffix"))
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
	message, err := db.GetMessage(h.DB, messageID)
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
		err = db.UpdateMessageContent(h.DB, messageID, content)
	case message.Role == "user" && (mode == "" || mode == "regenerate"):
		var edited bool
		edited, err = db.EditMessageAndDeleteLater(h.DB, sessionID, messageID, content)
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
// moment calls for — see buildNarratorPrompt. The world is explicitly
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
	// since 2023; a cross-site value means some other page initiated
	// this, not the app's own session page — reject that. Missing
	// entirely (old browser, or a non-browser client like curl) is let
	// through, same as CrossOriginProtection's own fallback, since
	// there's no signal to act on either way.
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	session, messages, err := h.loadSession(r)
	if err != nil {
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
		if target == nil {
			failure.messageID = messages[len(messages)-1].ID
			h.setReplyFailure(session.ID, failure)
		}
		emitNotice("reply-error", failure)
	}

	if target == nil && messages[len(messages)-1].Stopped {
		if resetErr := db.SetPromptStopped(h.DB, messages[len(messages)-1], false); resetErr != nil {
			emitError(resetErr)
			return
		}
		h.setReplyFailure(session.ID, chatReplyFailure{})
	}

	if err != nil {
		emitError(err)
		return
	}
	characters, err := db.ListCharacterCardsForSession(h.DB, session.ID)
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
		content := stripLeadingLabel(text, []string{"World", "Narrator"})
		if continuing && replacement != nil {
			content = joinContinuation(replacement.Content, continuationText(text))
		}
		emitRaw(w, flusher, formatMessageContent(r.Context(), content))
	}

	reply, ok := h.streamWorldReply(r.WithContext(generation), w, session, profile, persona, characters, messages, replacement, continuing, emit, emitError)
	if !ok || r.Context().Err() != nil {
		return
	}

	display, err := h.displayMessages(r.Context(), session, []db.ChatMessage{reply})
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
	budget := modelContextBudget(profile.ModelParams, settings.ContextBudgetChars)
	lorebookContent, err := h.narratorLore(session, history, budget)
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
	chatMessages, dropped, stillOverBudget := buildNarratorMessages(settings.SystemPromptTemplate, persona, characters, lorebookContent, session.Summary, session.GameState, history, budget, settings.Language)
	if continuing {
		chatMessages = append(chatMessages, llmclient.Message{Role: "user", Content: instruction})
	}
	chatMessages = alternateRoles(chatMessages)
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
	var raw, content, finishReason string
	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		var full strings.Builder
		var personaLabel, abortedPattern string
		ctx, cancel := context.WithCancel(r.Context())
		finishReason, err = llmclient.StreamChatWithFinishReason(ctx, profile, chatMessages, func(token string) {
			if personaLabel != "" {
				return // a buffered token can still arrive after cancellation
			}
			full.WriteString(token)
			if abortedPattern != "" {
				emit(full.String())
				return
			}
			kept, label := cutAtPersonaLine(full.String(), persona.Name)
			if label != "" {
				personaLabel = label
				raw = kept
				log.Printf("session %d: cut reply at persona speaker label %q", session.ID, label)
				cancel()
				emit(raw)
				return
			}
			emit(full.String())
			if pattern, repeats := repeatedTailRun(lastRunes(full.String(), 600), runawayPeriodMin, runawayPeriodMax, runawayMinRepeats); repeats > 0 {
				abortedPattern = pattern
				log.Printf("session %d: aborting generation — tail repeated %q %dx in a row (context likely overflowed/corrupted)", session.ID, pattern, repeats)
				cancel()
			}
		})
		cancel()
		switch {
		case personaLabel != "":
			finishReason = "stop"
		case abortedPattern != "":
			finishReason = "repetition"
			raw = stripTrailingRepeats(full.String(), abortedPattern)
			var notice strings.Builder
			if rendErr := RunawayRepetitionNotice().Render(r.Context(), &notice); rendErr == nil {
				flusher, _ := w.(http.Flusher)
				emitRaw(w, flusher, notice.String())
			}
		case err != nil && r.Context().Err() == nil:
			emitError(err)
			return db.ChatMessage{}, false
		default:
			raw = full.String()
		}

		content = strings.TrimSpace(stripLeadingLabel(raw, []string{"World", "Narrator"}))
		if personaLabel == "" || attempt == maxAttempts || r.Context().Err() != nil ||
			strings.ContainsFunc(content, func(r rune) bool { return !unicode.IsSpace(r) && !unicode.IsPunct(r) }) {
			break
		}
		emit("")
	}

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
		msg, err = db.ExtendReply(h.DB, *replacement, msg)
	} else if replacement != nil {
		msg, err = db.AppendReplyAlternative(h.DB, *replacement, msg)
	} else {
		msg.ID, err = db.CreateNarratorReply(h.DB, msg, history[len(history)-1])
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
		h.startSuggestions(session.ID)
	}
	if session.SummaryAuto && dropped > 0 && !msg.Stopped {
		h.startSummary(summaryJob{session: session, profile: profile, persona: persona, characters: characters, history: history, dropped: dropped, budget: budget, language: settings.Language})
	}
	return msg, true
}

// Reserve room for output and chat formatting, estimating three characters
// per token to stay conservative for French text.
func modelContextBudget(params map[string]float64, fallback int) int {
	size := int(params["context_size"])
	if size <= 0 {
		return fallback
	}
	output := int(params["max_tokens"])
	if output <= 0 {
		output = 1024
	}
	return max(1000, (size-output-256)*3)
}

// buildNarratorMessages maps the session into the backend API shape: a
// system prompt built from the user-editable template (Settings → System
// prompt; see buildNarratorPrompt) plus history with past "character"
// lines re-prefixed by their speaker's name (characters may be nil for a
// session with none attached — no prefix is added then, there's nothing
// to resolve against) and past "narrator" lines passed through as-is,
// since each already reads as one coherent passage with names naturally
// in the prose.
//
// budgetChars (0 = unlimited) caps the
// total size — see truncateHistoryToBudget. The second return value is
// how many of the oldest history messages were left out to fit.
func buildNarratorMessages(template string, persona db.Persona, characters []db.CharacterCard, lorebookContent, summary string, state db.GameState, history []db.ChatMessage, budgetChars int, language string) ([]llmclient.Message, int, bool) {
	system := llmclient.Message{Role: "system", Content: buildNarratorPrompt(template, persona, characters, lorebookContent, summary, state, language)}
	mapped := make([]llmclient.Message, 0, len(history))
	for _, m := range history {
		if m.Role == "image" {
			continue // a picture the user generated, not something the narrator said
		}
		mapped = append(mapped, llmclient.Message{Role: historyRole(m), Content: namePrefixed(m, characters)})
	}
	kept, dropped, stillOverBudget := truncateHistoryToBudget(mapped, utf8.RuneCountInString(system.Content), budgetChars)
	return append([]llmclient.Message{system}, kept...), dropped, stillOverBudget
}

// sceneStartPlaceholder opens the conversation when it would otherwise
// start with the narrator (the opening greeting, or history trimmed down
// to an assistant turn).
const sceneStartPlaceholder = "[Start of the scene]"

// alternateRoles makes the turns after the system prompt strictly
// user/assistant/user/...: consecutive same-role messages are merged and a
// placeholder user turn goes before a leading assistant one. Strict chat
// templates (Mistral-based models like Rocinante) raise otherwise.
func alternateRoles(msgs []llmclient.Message) []llmclient.Message {
	out := make([]llmclient.Message, 0, len(msgs)+1)
	for _, m := range msgs {
		last := len(out) - 1
		switch {
		case m.Role != "system" && (last < 0 || out[last].Role == "system") && m.Role != "user":
			out = append(out, llmclient.Message{Role: "user", Content: sceneStartPlaceholder}, m)
		case last >= 0 && out[last].Role == m.Role:
			out[last].Content += "\n\n" + m.Content
		default:
			out = append(out, m)
		}
	}
	return out
}

func trimNoticeText(ctx context.Context, dropped int) string {
	if dropped == 0 {
		return ""
	}
	if dropped == 1 {
		return i18n.T(ctx, "chat.trim_notice_one")
	}
	return fmt.Sprintf(i18n.T(ctx, "chat.trim_notice_many"), dropped)
}

// truncateHistoryToBudget drops the OLDEST history messages, one at a
// time, until system prompt + history fits in budgetChars characters
// (runes; ~4 per token — a deliberate approximation, real tokenizers
// differ per backend/model). It works on the already-mapped messages
// so the "Name: " prefixes namePrefixed adds are counted too.
//
//   - budgetChars <= 0: no limit, nothing dropped.
//   - the system prompt is never dropped or cut, even if it alone is
//     over budget — it's curated persona/lorebook/character content,
//     not disposable history (shrinking it is the user's call).
//   - the most recent message (the turn being answered) is always kept,
//     so the model is never sent a prompt with nothing to reply to.
func truncateHistoryToBudget(history []llmclient.Message, systemChars, budgetChars int) ([]llmclient.Message, int, bool) {
	if budgetChars <= 0 {
		return history, 0, false
	}
	total := systemChars
	for _, m := range history {
		total += utf8.RuneCountInString(m.Content)
	}
	dropped := 0
	for total > budgetChars && len(history)-dropped > 1 {
		total -= utf8.RuneCountInString(history[dropped].Content)
		dropped++
	}
	// Even after dropping every message but the last, the system
	// prompt (persona + character cards + lorebook — e.g. a long
	// world/lore card) can alone exceed budgetChars; that's never
	// trimmed (see the doc comment above), so this reports it rather
	// than silently sending an oversized prompt that the LLM backend
	// then has to cope with on its own (commonly by context-shifting,
	// which can corrupt the exchange's structure and degenerate into
	// repetition — Lord: "l'App enchaîne les World: World: World:").
	return history[dropped:], dropped, total > budgetChars
}

// runawayPeriodMin/Max bound the length (in runes) of the repeating
// unit repeatedTailRun looks for; runawayMinRepeats is how many times
// in a row it must repeat, back-to-back with no gap, before streamWorldReply
// cuts the generation off. Picked to catch the observed failure (a short
// phrase like "World: " looping dozens of times after context overflow/
// corruption) without ever tripping on legitimate prose, which doesn't
// repeat an exact short span 8+ times consecutively.
const (
	runawayPeriodMin  = 2
	runawayPeriodMax  = 40
	runawayMinRepeats = 8
)

// lastRunes returns the trailing n runes of s (or all of s if shorter)
// — used to bound repeatedTailRun's input to a fixed-size window so
// it stays cheap to call on every streamed token regardless of how
// long the reply has grown so far.
func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// repeatedTailRun reports whether s ends in some substring of length
// [minPeriod, maxPeriod] runes repeated at least minRepeats times with
// no gap — e.g. "...World: World: World: World: World: World: World:
// World: " for period≈8 ("World: "), repeats=8. Returns ("", 0) if no
// such run is found. Only the tail matters (a runaway loop keeps
// growing from the end), so callers should pass a bounded suffix of
// the full buffer, not the whole thing, to keep this cheap to call on
// every streamed token.
func repeatedTailRun(s string, minPeriod, maxPeriod, minRepeats int) (string, int) {
	r := []rune(s)
	n := len(r)
	for period := minPeriod; period <= maxPeriod; period++ {
		need := period * minRepeats
		if n < need {
			continue
		}
		pattern := string(r[n-period:])
		repeats := 1
		for i := 2; i*period <= n; i++ {
			if string(r[n-i*period:n-(i-1)*period]) != pattern {
				break
			}
			repeats = i
		}
		if repeats >= minRepeats {
			return pattern, repeats
		}
	}
	return "", 0
}

// stripTrailingRepeats removes every trailing exact, back-to-back
// occurrence of pattern from s — used once a generation is cut off
// for repeating, so the saved message keeps the real reply (if any)
// without the garbage loop that triggered the cutoff.
func stripTrailingRepeats(s, pattern string) string {
	for pattern != "" && strings.HasSuffix(s, pattern) {
		s = s[:len(s)-len(pattern)]
	}
	return s
}

// buildNarratorPrompt fills in the user-editable system prompt template
// (Settings → System prompt, stored as AppSettings.SystemPromptTemplate)
// with the live session state. Plain named placeholders, not Go's
// text/template — Lord edits this by hand and isn't a programmer (see
// USER.md), so there's no loop/conditional syntax to get wrong; an
// unrecognized or deleted placeholder just stays literal or disappears,
// it can never fail to render.
//
// {{lorebook}} resolves to whichever of the session's attached
// Lorebook's entries are active this turn (see resolveLorebookContent),
// or "" for a session with none attached. {{summary}} and {{game_state}}
// include their headings only when they have content.
//
// language (AppSettings.Language) prepends languageInstruction ahead
// of the whole template — see that function's own doc comment for why
// it's a preamble rather than a template placeholder.
func buildNarratorPrompt(template string, persona db.Persona, characters []db.CharacterCard, lorebookContent, summary string, state db.GameState, language string) string {
	names := make([]string, 0, len(characters))
	for _, card := range characters {
		names = append(names, card.Name)
	}
	var cast string
	switch len(names) {
	case 0:
	case 1:
		cast = names[0]
	default:
		cast = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	summary = strings.TrimSpace(summary)
	if summary != "" {
		summary = "Story so far:\n" + summary
	}
	values := map[string]string{
		"{{summary}}":    summary,
		"{{game_state}}": renderGameState(state),
		"{{user}}":       persona.Name, "{{persona_name}}": persona.Name,
		"{{user_description}}": persona.Description, "{{persona_description}}": persona.Description,
		"{{char}}":       cast,
		"{{characters}}": renderCharactersBlock(characters, persona.Name),
		"{{lorebook}}":   lorebookContent,
	}
	prompt := db.SystemPromptWithPersonaRule(template)
	return languageInstruction(language) + systemPromptMacros.ReplaceAllStringFunc(prompt, func(token string) string {
		if value, ok := values[strings.ToLower(token)]; ok {
			return value
		}
		return token
	})
}

// languageInstruction is task t_424b1a52 part B: push the backend
// model to actually reply in whichever language the user picked in
// the nav switcher, since nothing about an OpenAI-compatible
// chat/completions call does that on its own — a model left to its
// own devices defaults to whatever language dominates its training
// data (usually English) regardless of AIvalon's own UI language.
//
// A PREAMBLE, not a new {{language}} placeholder inside
// SystemPromptTemplate: Lord's own custom template (and anyone else's,
// written before this feature existed) has no such placeholder and
// was never meant to need one — a preamble applies uniformly whether
// the template is the default or hand-edited, with zero risk of
// silently doing nothing on an old/custom template that's missing a
// placeholder it doesn't know about. Documented as the chosen
// approach (preamble vs. per-language template duplicates) in
// docs/DESIGN.md.
//
// code == "" or "en" returns "" — not just "no-op instruction", an
// actually EMPTY string — so an install that never touches the
// language switcher gets byte-for-byte the same prompt as before this
// feature shipped. The instruction names the language by its own
// display name (internal/i18n's "_name", e.g. "Français"), never a
// hardcoded per-language sentence, so a new web/static/i18n/<code>.json
// dropped in later needs no Go change here either — the N-language
// requirement from the task applies to this too, not just the UI.
func languageInstruction(code string) string {
	if code == "" || code == "en" {
		return ""
	}
	name := code
	for _, l := range i18n.Default().Languages() {
		if l.Code == code {
			name = l.Name
			break
		}
	}
	return fmt.Sprintf(
		"Respond only in %s. All narration, dialogue, and every character's voice must be written in %s — never switch to another language, even if another instruction or piece of context below is itself written in a different one.\n\n",
		name, name,
	)
}

var (
	systemPromptMacros = regexp.MustCompile(`\{\{[a-zA-Z_]+\}\}`)
	cardMacros         = regexp.MustCompile(`(?i)\{\{(?:user|char|character)\}\}|<(?:user|bot)>`)
)

// substituteCardMacros uses the current card's name, even in a group chat.
func substituteCardMacros(text, personaName, charName string) string {
	return cardMacros.ReplaceAllStringFunc(text, func(token string) string {
		if strings.EqualFold(token, "{{user}}") || strings.EqualFold(token, "<user>") {
			return personaName
		}
		return charName
	})
}

// renderCharactersBlock is the only part of the prompt still built in Go
// rather than the editable template — the per-character loop needs real
// code, not a placeholder, and the empty case (act as GM, invent
// characters) only makes sense as a substitute for an actual character
// list, not something to leave as a template edit.
func renderCharactersBlock(characters []db.CharacterCard, personaName string) string {
	if len(characters) == 0 {
		return "No characters are predefined for this session. Act as the game master: " +
			"introduce and voice whichever characters the scene naturally calls for, inventing " +
			"names and personalities as you go, and keep each one consistent once introduced " +
			"rather than reinventing them from one reply to the next."
	}
	macro := func(c db.CharacterCard, text string) string { return substituteCardMacros(text, personaName, c.Name) }
	var b strings.Builder
	b.WriteString("These are the fixed characters who live in this world, as described by their character cards:")
	for _, c := range characters {
		fmt.Fprintf(&b, "\n%s: %s", c.Name, macro(c, c.Description))
		if c.Personality != "" {
			fmt.Fprintf(&b, "\nPersonality: %s", macro(c, c.Personality))
		}
		if c.Scenario != "" {
			fmt.Fprintf(&b, "\nScenario: %s", macro(c, c.Scenario))
		}
		if c.AuthorNote != "" {
			fmt.Fprintf(&b, "\nAuthor's note on how to play %s: %s", c.Name, macro(c, c.AuthorNote))
		}
	}
	return b.String()
}

func historyRole(m db.ChatMessage) string {
	if m.Role == "user" {
		return "user"
	}
	return "assistant"
}

// namePrefixed prefixes a past "character" message with its speaker's
// name (characters may be nil when there's no group context to resolve
// against) so the model can tell whose line was whose; "narrator" and
// other roles pass through unchanged.
func namePrefixed(m db.ChatMessage, characters []db.CharacterCard) string {
	if m.Role != "character" {
		return m.Content
	}
	if name := characterName(characters, m.CharacterCardID); name != "" {
		return name + ": " + m.Content
	}
	return m.Content
}

func characterName(characters []db.CharacterCard, id int64) string {
	for _, c := range characters {
		if c.ID == id {
			return c.Name
		}
	}
	return ""
}

// stripLeadingLabel defends against a known LLM habit: having seen
// "Name:" prefixes in the history we feed it, a model will sometimes echo
// one back at the start of its own reply even when told not to — the
// interface already shows the real speaker, so a leading "Label:"
// matching any of labels (after stray leading whitespace/asterisks, e.g.
// a "***" scene-break the model also likes to add) is stripped before
// persisting.
func stripLeadingLabel(content string, labels []string) string {
	trimmed := strings.TrimLeft(content, " \t\r\n*")
	for _, label := range labels {
		if label == "" {
			continue
		}
		prefix := label + ":"
		if len(trimmed) >= len(prefix) && strings.EqualFold(trimmed[:len(prefix)], prefix) {
			return strings.TrimLeft(trimmed[len(prefix):], " \t")
		}
	}
	return content
}

// displayMessages resolves each stored message into its view-model: the
// speaker's actual name (persona for "user", the matching character for
// an old "character"-role row kept for history, "World" for "narrator")
// and the message content formatted into safe styled HTML.
func (h ChatHandlers) displayMessages(ctx context.Context, session db.Session, messages []db.ChatMessage) ([]DisplayMessage, error) {
	characters, err := db.ListCharacterCardsForSession(h.DB, session.ID)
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
			if name := characterName(characters, m.CharacterCardID); name != "" {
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
		return db.Session{}, nil, fmt.Errorf("invalid session id")
	}
	session, err := db.GetSession(h.DB, id)
	if err != nil {
		return db.Session{}, nil, err
	}
	messages, err := db.ListMessages(h.DB, id)
	if err != nil {
		return db.Session{}, nil, err
	}
	return session, messages, nil
}

func (h ChatHandlers) narratorLore(session db.Session, history []db.ChatMessage, budget int) (string, error) {
	var lorebookContent string
	if session.LorebookID != 0 {
		book, err := db.GetLorebook(h.DB, session.LorebookID)
		if err != nil {
			return "", err
		}
		entries, err := db.ListLorebookEntries(h.DB, session.LorebookID)
		if err != nil {
			return "", err
		}
		lorebookContent = resolveLorebookContent(entries, history, book.ScanDepth, budget, defaultProbabilityRoll)
	}
	return lorebookContent, nil
}
