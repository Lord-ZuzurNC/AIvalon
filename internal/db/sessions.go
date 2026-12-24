package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// Session.PersonaID/LorebookID are 0 (unset) until the user picks one;
// CharacterCards are attached separately via session_characters (a
// many-to-many join, since a session can be a group chat) — see
// ListCharacterCardsForSession / AttachCharacterToSession in
// character_cards.go.
type Session struct {
	GameState            GameState
	GameStateSuggest     bool
	GameStateSuggestions []StateChange

	// Keep the exact stored JSON for optimistic updates during review.
	gameStateJSON   string
	suggestionsJSON string
	// storedSummary is the summary as stored (maybe sealed, see
	// vault_text.go), for SaveSummary's optimistic check; hasStored marks
	// a Session read from the database.
	storedSummary storedText
	hasStored     bool

	Summary             string
	SummaryUntilID      int64
	SummaryAuto         bool
	ID                  int64
	Title               string
	BackendProfileID    int64
	PersonaID           int64
	LorebookID          int64
	IsVaulted           bool
	BackgroundImagePath string
	BackgroundFit       string
	ImagePresetID       int64 // 0 = none chosen (defaultImageParams)
}

// ChatMessage.Role follows docs/DESIGN.md's vocabulary: "user" | "character" | "narrator" | "system" | "image".
// CharacterCardID is 0 (unset) for "user"/"system" messages, and for a
// "character" reply before any character is attached to the session.
// ImagePath is set only on "image" messages (a generated picture; Content
// then holds the prompt it came from) — relative to web/static, same as
// every other image_path column.
type ChatMessage struct {
	ID               int64
	SessionID        int64
	Role             string
	CharacterCardID  int64
	Content          string
	ImagePath        string
	AlternativeIndex int
	Stopped          bool
	FinishReason     string

	// stored is Content as stored (maybe sealed). The optimistic
	// "content = ?" checks compare it, not the plaintext.
	stored    storedText
	hasStored bool
}

func (m ChatMessage) storedContent() storedText {
	if m.hasStored {
		return m.stored
	}
	return plainStored(m.Content)
}

func (s Session) storedSummaryText() storedText {
	if s.hasStored {
		return s.storedSummary
	}
	return plainStored(s.Summary)
}

// open fills Content from the stored value scanned into m.stored.
func (m *ChatMessage) open(key []byte) error {
	m.hasStored = true
	content, err := openText(key, fieldMessage, m.ID, m.stored)
	m.Content = content
	return err
}

// SessionPreview contains the list metadata for a session.
type SessionPreview struct {
	Session
	CharacterName  string
	CharacterImage string
	LastMessage    string
	LastMessageAt  string
}

// ListSessions returns one page of non-vaulted sessions by latest activity.
// Sessions without messages use their creation time. A negative limit returns all rows.
func ListSessions(db *sql.DB, limit, offset int) ([]SessionPreview, error) {
	return listSessionPreviews(db, nil, false, limit, offset)
}

// ListVaultedSessionPreviews opens titles and last messages with key. A
// value it cannot open for lack of a key is shown empty; a wrong key or
// a corrupted value fails the list.
func ListVaultedSessionPreviews(db *sql.DB, key []byte) ([]SessionPreview, error) {
	return listSessionPreviews(db, key, true, -1, 0)
}

func listSessionPreviews(db *sql.DB, key []byte, vaulted bool, limit, offset int) ([]SessionPreview, error) {
	rows, err := db.Query(`
		SELECT s.id, s.title, s.backend_profile_id, COALESCE(s.persona_id, 0), COALESCE(s.lorebook_id, 0), s.is_vaulted,
			COALESCE(cc.name, ''), COALESCE(cci.image_path, ''), COALESCE(m.id, 0), COALESCE(m.content, ''), COALESCE(m.created_at, '')
		FROM sessions s
		LEFT JOIN messages m ON m.id = (
			SELECT id FROM messages WHERE session_id = s.id ORDER BY created_at DESC, id DESC LIMIT 1
		)
		LEFT JOIN character_cards cc ON cc.id = (
			SELECT character_card_id FROM session_characters WHERE session_id = s.id ORDER BY turn_order, character_card_id LIMIT 1
		)
		LEFT JOIN character_card_images cci ON cci.id = cc.primary_image_id
		WHERE s.is_vaulted = ?
		ORDER BY COALESCE(m.created_at, s.created_at) DESC, s.id DESC
		LIMIT ? OFFSET ?`, vaulted, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("listing sessions: %w", err)
	}
	defer rows.Close()

	var sessions []SessionPreview
	for rows.Next() {
		var s SessionPreview
		var lastID int64
		var title, last storedText
		if err := rows.Scan(&s.ID, &title, &s.BackendProfileID, &s.PersonaID, &s.LorebookID, &s.IsVaulted, &s.CharacterName, &s.CharacterImage, &lastID, &last, &s.LastMessageAt); err != nil {
			return nil, fmt.Errorf("scanning session: %w", err)
		}
		var err error
		if s.Title, err = openText(key, fieldTitle, s.ID, title); err != nil && !errors.Is(err, ErrVaultKeyRequired) {
			return nil, fmt.Errorf("opening session %d title: %w", s.ID, err)
		}
		if s.LastMessage, err = openText(key, fieldMessage, lastID, last); err != nil && !errors.Is(err, ErrVaultKeyRequired) {
			return nil, fmt.Errorf("opening message %d: %w", lastID, err)
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// CountSessions counts what ListSessions pages over (vaulted ones excluded).
func CountSessions(db *sql.DB) (int, error) {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE is_vaulted = 0`).Scan(&n); err != nil {
		return 0, fmt.Errorf("counting sessions: %w", err)
	}
	return n, nil
}

// GetSession opens a vaulted session's title and summary with key.
// Without a key, sealed fields are left empty (the flags and ids that
// vault checks need stay available); a wrong key is an error.
func GetSession(db *sql.DB, key []byte, id int64) (Session, error) {
	var s Session
	var title storedText
	err := db.QueryRow(`SELECT id, title, backend_profile_id, COALESCE(persona_id, 0), COALESCE(lorebook_id, 0), is_vaulted, background_image_path, background_fit, COALESCE(image_preset_id, 0), summary, summary_until_id, summary_auto, game_state, game_state_suggest, game_state_suggestions FROM sessions WHERE id = ?`, id).
		Scan(&s.ID, &title, &s.BackendProfileID, &s.PersonaID, &s.LorebookID, &s.IsVaulted, &s.BackgroundImagePath, &s.BackgroundFit, &s.ImagePresetID, &s.storedSummary, &s.SummaryUntilID, &s.SummaryAuto, &s.gameStateJSON, &s.GameStateSuggest, &s.suggestionsJSON)
	if err == nil {
		err = s.parseGameState()
	}
	if err == nil {
		s.hasStored = true
		if s.Title, err = openText(key, fieldTitle, s.ID, title); errors.Is(err, ErrVaultKeyRequired) {
			err = nil
		}
	}
	if err == nil {
		if s.Summary, err = openText(key, fieldSummary, s.ID, s.storedSummary); errors.Is(err, ErrVaultKeyRequired) {
			err = nil
		}
	}
	if err != nil {
		return Session{}, fmt.Errorf("getting session %d: %w", id, err)
	}
	return s, nil
}

func UpdateSessionSummary(db *sql.DB, key []byte, id int64, text string) error {
	err := inTx(db, func(tx *sql.Tx) error {
		k, err := sessionSealKey(tx, id, key)
		if err != nil {
			return err
		}
		stored, err := sealIf(k, fieldSummary, id, text)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE sessions SET summary = ? WHERE id = ?`, stored, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("updating session %d summary: %w", id, err)
	}
	return nil
}

func inTx(db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateSessionBackground sets (or clears, with "") the wallpaper shown
// behind this session's chat — see handlers_chat.go's SetBackground for
// why the path is always one of the session's own Lorebook/Character
// images rather than arbitrary input.
func UpdateSessionBackground(db *sql.DB, id int64, path string) error {
	_, err := db.Exec(`UPDATE sessions SET background_image_path = ? WHERE id = ?`, path, id)
	if err != nil {
		return fmt.Errorf("updating session %d background: %w", id, err)
	}
	return nil
}

func UpdateSessionBackgroundFit(db *sql.DB, id int64, fit string) error {
	_, err := db.Exec(`UPDATE sessions SET background_fit = ? WHERE id = ?`, fit, id)
	if err != nil {
		return fmt.Errorf("updating session %d background fit: %w", id, err)
	}
	return nil
}

// SetSessionImagePreset picks the preset GenerateImage uses for this
// session; presetID 0 clears it (stored as NULL, like PersonaID).
func SetSessionImagePreset(db *sql.DB, sessionID, presetID int64) error {
	_, err := db.Exec(`UPDATE sessions SET image_preset_id = ? WHERE id = ?`, nullID(presetID), sessionID)
	if err != nil {
		return fmt.Errorf("setting session %d image preset: %w", sessionID, err)
	}
	return nil
}

// nullID maps the Go-side "0 = unset" convention onto SQL NULL.
func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// CreateSession seals a vaulted session's title and summary with key,
// and refuses (ErrVaultKeyRequired) to create one without it.
func CreateSession(db *sql.DB, key []byte, s Session) (int64, error) {
	var personaID, lorebookID any
	if s.PersonaID != 0 {
		personaID = s.PersonaID
	}
	if s.LorebookID != 0 {
		lorebookID = s.LorebookID
	}
	if s.IsVaulted && len(key) != 32 {
		return 0, fmt.Errorf("creating session: %w", ErrVaultKeyRequired)
	}
	title, summary := s.Title, s.Summary
	if s.IsVaulted {
		title, summary = "", "" // sealed below once the id exists, so plaintext never reaches the file
	}
	var id int64
	err := inTx(db, func(tx *sql.Tx) error {
		res, err := tx.Exec(
			`INSERT INTO sessions (title, backend_profile_id, persona_id, lorebook_id, is_vaulted, image_preset_id, summary, game_state, game_state_suggest) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			title, s.BackendProfileID, personaID, lorebookID, s.IsVaulted, nullID(s.ImagePresetID), summary, s.GameState.stored(), s.GameStateSuggest,
		)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil || !s.IsVaulted {
			return err
		}
		sealedTitle, err := sealText(key, fieldTitle, id, s.Title)
		if err != nil {
			return err
		}
		sealedSummary, err := sealText(key, fieldSummary, id, s.Summary)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE sessions SET title = ?, summary = ? WHERE id = ?`, sealedTitle, sealedSummary, id)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("creating session: %w", err)
	}
	return id, nil
}

// DeleteSession relies on the schema's ON DELETE CASCADE (messages,
// session_characters both reference sessions(id) that way — see
// 00001_init.sql) plus the foreign_keys pragma Open sets on every
// connection, so this one DELETE is enough; it does not need to clean up
// either table itself.
func DeleteSession(db *sql.DB, id int64) error {
	_, err := db.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting session %d: %w", id, err)
	}
	return nil
}

// ListMessages opens sealed contents with key; without it (or with a
// wrong one) it fails rather than return ciphertext.
func ListMessages(db *sql.DB, key []byte, sessionID int64) ([]ChatMessage, error) {
	rows, err := db.Query(
		`SELECT id, session_id, role, COALESCE(character_card_id, 0), content, COALESCE(image_path, ''), alternative_idx, stopped, finish_reason FROM messages WHERE session_id = ? ORDER BY created_at, id`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("listing messages for session %d: %w", sessionID, err)
	}
	defer rows.Close()

	var messages []ChatMessage
	for rows.Next() {
		var m ChatMessage
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.CharacterCardID, &m.stored, &m.ImagePath, &m.AlternativeIndex, &m.Stopped, &m.FinishReason); err != nil {
			return nil, fmt.Errorf("scanning message: %w", err)
		}
		if err := m.open(key); err != nil {
			return nil, fmt.Errorf("listing messages for session %d: %w", sessionID, err)
		}
		messages = append(messages, m)
	}
	return messages, rows.Err()
}

// CreateMessage seals the content when the session is vaulted (key
// required, ErrVaultKeyRequired otherwise).
func CreateMessage(db *sql.DB, key []byte, m ChatMessage) (int64, error) {
	var id int64
	err := inTx(db, func(tx *sql.Tx) error {
		k, err := sessionSealKey(tx, m.SessionID, key)
		if err != nil {
			return err
		}
		id, err = insertMessage(tx, k, m)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("creating message: %w", err)
	}
	return id, nil
}

// insertMessage writes m, sealed under k when k is set. The row is
// inserted empty first because the seal binds the message id.
func insertMessage(tx querier, k []byte, m ChatMessage) (int64, error) {
	var characterCardID, imagePath any
	if m.CharacterCardID != 0 {
		characterCardID = m.CharacterCardID
	}
	if m.ImagePath != "" {
		imagePath = m.ImagePath
	}
	content := m.Content
	if k != nil {
		content = ""
	}
	res, err := tx.Exec(
		`INSERT INTO messages (session_id, role, character_card_id, content, image_path, stopped, finish_reason) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		m.SessionID, m.Role, characterCardID, content, imagePath, m.Stopped, m.FinishReason,
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil || k == nil {
		return id, err
	}
	return id, sealMessageContent(tx, k, id, m.Content)
}

func sealMessageContent(tx querier, k []byte, id int64, plain string) error {
	sealed, err := sealText(k, fieldMessage, id, plain)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE messages SET content = ? WHERE id = ?`, sealed, id)
	return err
}

// CreateNarratorReply saves a reply only while its prompt is still the latest
// message. A concurrent send, edit, or reply may have superseded the stream.
func CreateNarratorReply(db *sql.DB, key []byte, reply, prompt ChatMessage) (int64, error) {
	var id int64
	err := inTx(db, func(tx *sql.Tx) error {
		k, err := sessionSealKey(tx, reply.SessionID, key)
		if err != nil {
			return err
		}
		content := reply.Content
		if k != nil {
			content = ""
		}
		res, err := tx.Exec(`
		INSERT INTO messages (session_id, role, content, stopped, finish_reason)
		SELECT session_id, 'narrator', ?, ?, ? FROM messages
		WHERE id = ? AND session_id = ? AND role = ? AND content = ? AND alternative_idx = ?
		  AND id = (SELECT id FROM messages WHERE session_id = ? ORDER BY created_at DESC, id DESC LIMIT 1)`,
			content, reply.Stopped, reply.FinishReason, prompt.ID, reply.SessionID, prompt.Role, prompt.storedContent(), prompt.AlternativeIndex, reply.SessionID,
		)
		if err != nil {
			return fmt.Errorf("saving narrator reply: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("the conversation changed during generation")
		}
		if id, err = res.LastInsertId(); err != nil || k == nil {
			return err
		}
		return sealMessageContent(tx, k, id, reply.Content)
	})
	return id, err
}

// SetPromptStopped records whether the current unanswered turn was stopped.
func SetPromptStopped(db *sql.DB, prompt ChatMessage, stopped bool) error {
	_, err := db.Exec(`UPDATE messages SET stopped = ?
		WHERE id = ? AND session_id = ? AND role = 'user' AND content = ?
		  AND id = (SELECT id FROM messages WHERE session_id = ? ORDER BY created_at DESC, id DESC LIMIT 1)`,
		stopped, prompt.ID, prompt.SessionID, prompt.storedContent(), prompt.SessionID)
	return err
}

// EditMessageAndDeleteLater edits the latest user turn and clears its replies atomically.
func EditMessageAndDeleteLater(db *sql.DB, key []byte, sessionID, messageID int64, content string) (bool, error) {
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	k, err := sessionSealKey(tx, sessionID, key)
	if err != nil {
		return false, err
	}
	stored, err := sealIf(k, fieldMessage, messageID, content)
	if err != nil {
		return false, err
	}
	var createdAt string
	err = tx.QueryRow(`UPDATE messages AS target SET content = ?, stopped = 0
		WHERE id = ? AND session_id = ? AND role = 'user' AND NOT EXISTS (
			SELECT 1 FROM messages AS later
			WHERE later.session_id = target.session_id AND later.role = 'user'
			  AND (later.created_at, later.id) > (target.created_at, target.id)
		)
		RETURNING created_at`, stored, messageID, sessionID).Scan(&createdAt)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM messages WHERE session_id = ? AND (created_at, id) > (?, ?)`, sessionID, createdAt, messageID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func GetMessage(db *sql.DB, key []byte, id int64) (ChatMessage, error) {
	var m ChatMessage
	err := db.QueryRow(
		`SELECT id, session_id, role, COALESCE(character_card_id, 0), content, COALESCE(image_path, ''), alternative_idx, stopped, finish_reason FROM messages WHERE id = ?`, id,
	).Scan(&m.ID, &m.SessionID, &m.Role, &m.CharacterCardID, &m.stored, &m.ImagePath, &m.AlternativeIndex, &m.Stopped, &m.FinishReason)
	if err == nil {
		err = m.open(key)
	}
	if err != nil {
		return ChatMessage{}, fmt.Errorf("getting message %d: %w", id, err)
	}
	return m, nil
}

// UpdateMessageContent is Edit's write — see DeleteMessagesFrom for the
// "and everything that followed is now stale" half of Edit.
func UpdateMessageContent(db *sql.DB, key []byte, id int64, content string) error {
	err := inTx(db, func(tx *sql.Tx) error {
		var sessionID int64
		if err := tx.QueryRow(`SELECT session_id FROM messages WHERE id = ?`, id).Scan(&sessionID); err != nil {
			return err
		}
		k, err := sessionSealKey(tx, sessionID, key)
		if err != nil {
			return err
		}
		stored, err := sealIf(k, fieldMessage, id, content)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE messages SET content = ?, stopped = CASE WHEN role = 'user' THEN 0 ELSE stopped END, finish_reason = '' WHERE id = ?`, stored, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("updating message %d: %w", id, err)
	}
	return nil
}

// SetMessageImagePath attaches a saved image to message id — a separate
// write because the file is named after the message's own ID, which
// only exists once the row does.
func SetMessageImagePath(db *sql.DB, id int64, path string) error {
	if _, err := db.Exec(`UPDATE messages SET image_path = ? WHERE id = ?`, path, id); err != nil {
		return fmt.Errorf("setting image path on message %d: %w", id, err)
	}
	return nil
}

// DeleteMessage removes exactly one message — the rollback for an image
// message whose file failed to save (DeleteMessagesFrom is the
// user-facing "this and everything after" delete).
func DeleteMessage(db *sql.DB, id int64) error {
	if _, err := db.Exec(`DELETE FROM messages WHERE id = ?`, id); err != nil {
		return fmt.Errorf("deleting message %d: %w", id, err)
	}
	return nil
}

// DeleteMessagesFrom deletes fromMessageID and every message in the same
// session that came after it. IDs are assigned in strict insertion order
// (SQLite AUTOINCREMENT) and a session's own messages are always
// inserted in conversation order, so "id >= fromMessageID within this
// session" is exactly "this message onward" — no separate timestamp
// comparison needed.
func DeleteMessagesFrom(db *sql.DB, sessionID, fromMessageID int64) error {
	_, err := db.Exec(`DELETE FROM messages WHERE session_id = ? AND id >= ?`, sessionID, fromMessageID)
	if err != nil {
		return fmt.Errorf("deleting messages from %d in session %d: %w", fromMessageID, sessionID, err)
	}
	return nil
}

// BranchSession is Branch's write: a new session, same backend
// profile/persona/lorebook/characters as the original, carrying a copy
// of every message up to and including uptoMessageID — never the
// original session's messages reused by reference, since further edits
// in either session must not leak into the other. Returns the new
// session's id so the handler can redirect straight into it. A vaulted
// session's copy is re-sealed under the new rows' ids, so key is
// required for it (ErrVaultKeyRequired otherwise).
func BranchSession(db *sql.DB, key []byte, sessionID, uptoMessageID int64, suffix string) (int64, error) {
	original, err := GetSession(db, key, sessionID)
	if err != nil {
		return 0, err
	}
	if original.IsVaulted && len(key) != 32 {
		return 0, ErrVaultKeyRequired
	}
	if uptoMessageID != 0 && original.SummaryUntilID >= uptoMessageID {
		original.Summary = ""
		original.SummaryUntilID = 0
	}
	messages, err := ListMessages(db, key, sessionID)
	if err != nil {
		return 0, fmt.Errorf("listing messages to branch: %w", err)
	}
	newSessionID, err := copySessionShell(db, key, original, suffix)
	if err != nil {
		return 0, err
	}

	var until int64
	for _, m := range messages {
		copiedID, err := CreateMessage(db, key, ChatMessage{
			SessionID:       newSessionID,
			Role:            m.Role,
			CharacterCardID: m.CharacterCardID,
			Content:         m.Content,
			ImagePath:       m.ImagePath,
			Stopped:         m.Stopped,
			FinishReason:    m.FinishReason,
		})
		if err != nil {
			return 0, fmt.Errorf("copying message %d into branch: %w", m.ID, err)
		}
		if m.ID <= original.SummaryUntilID {
			until = copiedID
		}
		if m.ID == uptoMessageID {
			break
		}
	}

	if _, err := db.Exec("UPDATE sessions SET summary_until_id=?, summary_auto=? WHERE id=?", until, original.SummaryAuto, newSessionID); err != nil {
		return 0, err
	}
	return newSessionID, nil
}

// DuplicateSession is Duplicate's write: same as BranchSession but
// copies every message in the session, not just up to a cutoff — a
// plain full clone to branch off from (or just keep as a backup before
// trying something risky in the original) rather than a specific-point
// fork.
func DuplicateSession(db *sql.DB, key []byte, sessionID int64, suffix string) (int64, error) {
	return BranchSession(db, key, sessionID, 0, suffix)
}

func copySessionShell(db *sql.DB, key []byte, original Session, suffix string) (int64, error) {
	sessionID := original.ID
	newSessionID, err := CreateSession(db, key, Session{
		// Even an earlier branch gets the latest state. There is no per-message state history.
		GameState:        original.GameState,
		GameStateSuggest: original.GameStateSuggest,
		Summary:          original.Summary,
		Title:            fmt.Sprintf("%s (%s)", original.Title, suffix),
		BackendProfileID: original.BackendProfileID,
		PersonaID:        original.PersonaID,
		LorebookID:       original.LorebookID,
		IsVaulted:        original.IsVaulted,
		ImagePresetID:    original.ImagePresetID,
	})
	if err != nil {
		return 0, fmt.Errorf("creating %s session: %w", suffix, err)
	}

	characters, err := ListCharacterCardsForSession(db, key, sessionID)
	if err != nil {
		return 0, fmt.Errorf("listing characters to copy: %w", err)
	}
	for i, c := range characters {
		if err := AttachCharacterToSession(db, newSessionID, c.ID, i); err != nil {
			return 0, fmt.Errorf("attaching copied character %d: %w", c.ID, err)
		}
	}

	return newSessionID, nil
}

// SaveSummary checks both fields because a manual edit keeps the same
// cutoff. It seals text when the session is vaulted (key required).
func SaveSummary(db *sql.DB, key []byte, previous Session, text string, until int64) (bool, error) {
	var saved bool
	err := inTx(db, func(tx *sql.Tx) error {
		k, err := sessionSealKey(tx, previous.ID, key)
		if err != nil {
			return err
		}
		stored, err := sealIf(k, fieldSummary, previous.ID, text)
		if err != nil {
			return err
		}
		result, err := tx.Exec("UPDATE sessions SET summary=?, summary_until_id=? WHERE id=? AND summary=? AND summary_until_id=?", stored, until, previous.ID, previous.storedSummaryText(), previous.SummaryUntilID)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		saved = n == 1
		return err
	})
	return saved, err
}

func SetSummaryAuto(db *sql.DB, id int64, auto bool) error {
	_, err := db.Exec("UPDATE sessions SET summary_auto=? WHERE id=?", auto, id)
	return err
}
