package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// CharacterCard follows the Character Card V2/V3 field shape (see
// docs/DESIGN.md) so cards from the wider ecosystem map cleanly. Cards
// created by hand in AIvalon (no import pipeline yet) get a RawJSON that
// just mirrors these fields; a real V2/V3 import later overwrites RawJSON
// with whatever the source card actually carried, including fields not
// listed here — that's what the column exists for.
//
// AuthorNote mirrors the spec's "creator_notes" — a note from whoever
// wrote the card (tips on running it, intended model, etc), not a
// per-session SillyTavern-style "Author's Note" injected at some depth
// in the chat (AIvalon doesn't have that feature).
type CharacterCard struct {
	ID                 int64
	Name               string
	Description        string
	Personality        string
	Scenario           string
	FirstMessage       string
	AlternateGreetings []string
	ExampleMessages    string
	AuthorNote         string
	// ImagePath is relative to web/static (e.g. "uploads/characters/3.png"),
	// served by the existing GET /static/ route — "" means no image was
	// uploaded, which the UI treats as a placeholder case, not an error.
	ImagePath string
	// ChatCount is populated by ListCharacterCards only: how many
	// sessions include this card (and would be deleted along with it).
	ChatCount int
	// VaultedChatCount is the vaulted subset of ChatCount (also
	// ListCharacterCards only) — the vignette shows the two halves
	// separately.
	VaultedChatCount int
	// IsVaulted hides the card from ListCharacterCards (browsing) only —
	// GetCharacterCard and ListCharacterCardsForSession still return it,
	// so a chat already using it keeps working.
	IsVaulted bool
}

// ListCharacterCards returns one page of non-vaulted cards, ordered by
// name. limit < 0 means "no limit" — see ListLorebooks.
func ListCharacterCards(db *sql.DB, limit, offset int) ([]CharacterCard, error) {
	return listCharacterCards(db, nil, false, limit, offset)
}

// ListVaultedCharacterCards is the vault's own character list. key opens
// the cards' text; without it sealed text is left blank (names, images
// and counts stay), and a wrong key or corrupted value fails the list.
func ListVaultedCharacterCards(db *sql.DB, key []byte) ([]CharacterCard, error) {
	return listCharacterCards(db, key, true, -1, 0)
}

func listCharacterCards(db *sql.DB, key []byte, vaulted bool, limit, offset int) ([]CharacterCard, error) {
	rows, err := db.Query(`
		SELECT cc.id, cc.name, `+cardTextSelect+`, COALESCE(cci.image_path, ''),
			(SELECT COUNT(*) FROM session_characters sc WHERE sc.character_card_id = cc.id),
			(SELECT COUNT(*) FROM session_characters sc JOIN sessions s ON s.id = sc.session_id WHERE sc.character_card_id = cc.id AND s.is_vaulted = 1),
			cc.is_vaulted
		FROM character_cards cc
		LEFT JOIN character_card_images cci ON cci.id = cc.primary_image_id
		WHERE cc.is_vaulted = ?
		ORDER BY cc.name, cc.id
		LIMIT ? OFFSET ?`, vaulted, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("listing character cards: %w", err)
	}
	defer rows.Close()

	var cards []CharacterCard
	for rows.Next() {
		var c CharacterCard
		var t cardTexts
		dest := append(append([]any{&c.ID, &c.Name}, t.dest()...), &c.ImagePath, &c.ChatCount, &c.VaultedChatCount, &c.IsVaulted)
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scanning character card: %w", err)
		}
		if err := c.open(key, &t); err != nil {
			if !vaulted || !errors.Is(err, ErrVaultKeyRequired) {
				return nil, err
			}
			c.Description, c.Personality, c.Scenario, c.FirstMessage, c.ExampleMessages, c.AuthorNote = "", "", "", "", "", ""
		}
		cards = append(cards, c)
	}
	return cards, rows.Err()
}

func CountCharacterCards(db *sql.DB) (int, error) {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM character_cards WHERE is_vaulted = 0`).Scan(&n); err != nil {
		return 0, fmt.Errorf("counting character cards: %w", err)
	}
	return n, nil
}

// GetCharacterCard opens a vaulted card's text with key. Without the key
// (or with a wrong one) it fails rather than return a partial card.
func GetCharacterCard(db *sql.DB, key []byte, id int64) (CharacterCard, error) {
	var c CharacterCard
	var t cardTexts
	dest := append(append([]any{&c.ID, &c.Name}, t.dest()...), &c.ImagePath, &c.IsVaulted)
	err := db.QueryRow(`
		SELECT cc.id, cc.name, `+cardTextSelect+`, COALESCE(cci.image_path, ''), cc.is_vaulted
		FROM character_cards cc
		LEFT JOIN character_card_images cci ON cci.id = cc.primary_image_id
		WHERE cc.id = ?`, id,
	).Scan(dest...)
	if err == nil {
		err = c.open(key, &t)
	}
	if err != nil {
		return CharacterCard{}, fmt.Errorf("getting character card %d: %w", id, err)
	}
	return c, nil
}

func cleanCardGreetings(greetings []string) []string {
	cleaned := make([]string, 0, len(greetings))
	for _, greeting := range greetings {
		if strings.TrimSpace(greeting) != "" {
			cleaned = append(cleaned, greeting)
		}
	}
	return cleaned
}

// CreateCharacterCard seals a vaulted card's text with key, and refuses
// (ErrVaultKeyRequired) to create one without it. The row is inserted
// with empty text first because the seal binds the card id.
func CreateCharacterCard(db *sql.DB, key []byte, c CharacterCard) (int64, error) {
	if c.IsVaulted && len(key) != 32 {
		return 0, fmt.Errorf("creating character card: %w", ErrVaultKeyRequired)
	}
	plain, err := cardPlainTexts(c)
	if err != nil {
		return 0, err
	}
	var id int64
	err = inTx(db, func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO character_cards (name, raw_json, is_vaulted) VALUES (?, '', ?)`, c.Name, c.IsVaulted)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		var k []byte
		if c.IsVaulted {
			k = key
		}
		return writeCardTexts(tx, k, id, plain)
	})
	if err != nil {
		return 0, fmt.Errorf("creating character card: %w", err)
	}
	return id, nil
}

// UpdateCharacterCard seals when the card is vaulted (key required).
func UpdateCharacterCard(db *sql.DB, key []byte, c CharacterCard) error {
	plain, err := cardPlainTexts(c)
	if err != nil {
		return err
	}
	err = inTx(db, func(tx *sql.Tx) error {
		k, err := rowSealKey(tx, "character_cards", c.ID, key)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE character_cards SET name = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, c.Name, c.ID); err != nil {
			return err
		}
		return writeCardTexts(tx, k, c.ID, plain)
	})
	if err != nil {
		return fmt.Errorf("updating character card %d: %w", c.ID, err)
	}
	return nil
}

// DeleteCharacterCard also deletes every session including it — the
// WHOLE session, even a group chat with other characters still in it
// (Lord's explicit call). See deleteWithSessions; the web handler
// confirms with the user first. Returns generated-image files now
// orphaned by that cascade — the caller is responsible for removing
// them from disk.
func DeleteCharacterCard(db *sql.DB, id int64) ([]string, error) {
	return deleteWithSessions(db, characterSessionIDs, "character_cards", id)
}

// ListCharacterCardsForSession returns the characters attached to a
// session, in turn_order. A vaulted card's text needs key, even in a
// session outside the vault: without it the call fails, never returns
// a card with its text missing.
func ListCharacterCardsForSession(db *sql.DB, key []byte, sessionID int64) ([]CharacterCard, error) {
	rows, err := db.Query(`
		SELECT cc.id, cc.name, `+cardTextSelect+`, COALESCE(cci.image_path, '')
		FROM character_cards cc
		LEFT JOIN character_card_images cci ON cci.id = cc.primary_image_id
		JOIN session_characters sc ON sc.character_card_id = cc.id
		WHERE sc.session_id = ?
		ORDER BY sc.turn_order`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("listing characters for session %d: %w", sessionID, err)
	}
	defer rows.Close()

	var cards []CharacterCard
	for rows.Next() {
		var c CharacterCard
		var t cardTexts
		if err := rows.Scan(append(append([]any{&c.ID, &c.Name}, t.dest()...), &c.ImagePath)...); err != nil {
			return nil, fmt.Errorf("scanning character card: %w", err)
		}
		if err := c.open(key, &t); err != nil {
			return nil, fmt.Errorf("listing characters for session %d: %w", sessionID, err)
		}
		cards = append(cards, c)
	}
	return cards, rows.Err()
}

func AttachCharacterToSession(db *sql.DB, sessionID, characterCardID int64, turnOrder int) error {
	_, err := db.Exec(
		`INSERT INTO session_characters (session_id, character_card_id, turn_order) VALUES (?, ?, ?)`,
		sessionID, characterCardID, turnOrder,
	)
	if err != nil {
		return fmt.Errorf("attaching character %d to session %d: %w", characterCardID, sessionID, err)
	}
	return nil
}
