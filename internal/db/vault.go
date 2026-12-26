package db

import (
	"database/sql"
	"errors"
	"fmt"
)

// VaultPIN is the vault's one PIN record (singleton row, id=1).
// PINHash/PINSalt let the app verify a PIN without ever storing it in
// the clear — see internal/web/vault_gate.go for the hashing itself,
// this package only persists the result.
type VaultPIN struct {
	PINHash string
	PINSalt string
	Digits  int
}

// ErrVaultNotConfigured means no PIN has been set yet — the caller
// should show a setup form instead of an unlock form.
var ErrVaultNotConfigured = errors.New("vault PIN not configured")

func GetVaultPIN(db *sql.DB) (VaultPIN, error) {
	var v VaultPIN
	err := db.QueryRow(`SELECT pin_hash, pin_salt, digits FROM vault WHERE id = 1`).Scan(&v.PINHash, &v.PINSalt, &v.Digits)
	if err == sql.ErrNoRows {
		return VaultPIN{}, ErrVaultNotConfigured
	}
	if err != nil {
		return VaultPIN{}, fmt.Errorf("getting vault PIN: %w", err)
	}
	return v, nil
}

// ErrVaultAlreadyConfigured means a PIN row already exists; SetVaultPIN
// refused to touch it.
var ErrVaultAlreadyConfigured = errors.New("vault PIN already configured")

// SetVaultPIN creates the singleton row and never overwrites an existing
// one: vaulted files are encrypted with a key derived from the PIN, so
// replacing it would lock their owner out. The single INSERT ... DO
// NOTHING makes concurrent setups race-free — exactly one wins.
func SetVaultPIN(db *sql.DB, hash, salt string, digits int) error {
	res, err := db.Exec(
		`INSERT INTO vault (id, pin_hash, pin_salt, digits) VALUES (1, ?, ?, ?)
		 ON CONFLICT (id) DO NOTHING`,
		hash, salt, digits,
	)
	if err != nil {
		return fmt.Errorf("setting vault PIN: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("setting vault PIN: %w", err)
	} else if n == 0 {
		return ErrVaultAlreadyConfigured
	}
	return nil
}

// DeleteVault removes the singleton PIN row — the vault goes back to
// "not configured" (Show renders the Setup form again). Callers
// (VaultHandlers.Reset) are responsible for deleting the vaulted
// content itself first; this alone doesn't touch sessions/characters/
// lorebooks at all.
func DeleteVault(db *sql.DB) error {
	if _, err := db.Exec(`DELETE FROM vault WHERE id = 1`); err != nil {
		return fmt.Errorf("deleting vault PIN: %w", err)
	}
	return nil
}

// DeleteVaultIfEmpty drops exactly the secret row stored, in one statement,
// only once nothing hidden or sealed is left: an item hidden or text sealed
// meanwhile (MoveIn needs no secret) keeps it, and so does a row replaced
// since stored was read. ok reports whether the row went away.
func DeleteVaultIfEmpty(db *sql.DB, stored VaultPIN) (bool, error) {
	res, err := db.Exec(`DELETE FROM vault WHERE id = 1 AND pin_hash = ? AND pin_salt = ?
		AND NOT EXISTS (SELECT 1 FROM sessions WHERE is_vaulted = 1 OR typeof(title) = 'blob' OR typeof(summary) = 'blob')
		AND NOT EXISTS (SELECT 1 FROM character_cards WHERE is_vaulted = 1
			OR 'blob' IN (typeof(description), typeof(personality), typeof(scenario), typeof(first_message),
				typeof(alternate_greetings), typeof(example_messages), typeof(author_note), typeof(raw_json)))
		AND NOT EXISTS (SELECT 1 FROM lorebooks WHERE is_vaulted = 1)
		AND NOT EXISTS (SELECT 1 FROM lorebook_entries WHERE typeof(keys) = 'blob' OR typeof(content) = 'blob')
		AND NOT EXISTS (SELECT 1 FROM messages WHERE typeof(content) = 'blob')
		AND NOT EXISTS (SELECT 1 FROM message_alternatives WHERE typeof(content) = 'blob')`,
		stored.PINHash, stored.PINSalt)
	if err != nil {
		return false, fmt.Errorf("deleting vault secret: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("deleting vault secret: %w", err)
	}
	return n == 1, nil
}

// VaultSharedWithVisibleSessions reports whether a session outside the
// vault uses a vaulted character or lorebook: deleting that one would
// cascade into the visible session too.
func VaultSharedWithVisibleSessions(db *sql.DB) (bool, error) {
	var shared bool
	err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sessions s WHERE s.is_vaulted = 0 AND (
		s.lorebook_id IN (SELECT id FROM lorebooks WHERE is_vaulted = 1)
		OR s.id IN (SELECT sc.session_id FROM session_characters sc
			JOIN character_cards c ON c.id = sc.character_card_id WHERE c.is_vaulted = 1)))`).Scan(&shared)
	if err != nil {
		return false, fmt.Errorf("checking vault items shared with visible sessions: %w", err)
	}
	return shared, nil
}

func SetSessionVaulted(db *sql.DB, sessionID int64, vaulted bool) error {
	_, err := db.Exec(`UPDATE sessions SET is_vaulted = ? WHERE id = ?`, vaulted, sessionID)
	if err != nil {
		return fmt.Errorf("setting session %d vaulted=%v: %w", sessionID, vaulted, err)
	}
	return nil
}

func SetCharacterCardVaulted(db *sql.DB, id int64, vaulted bool) error {
	_, err := db.Exec(`UPDATE character_cards SET is_vaulted = ? WHERE id = ?`, vaulted, id)
	if err != nil {
		return fmt.Errorf("setting character card %d vaulted=%v: %w", id, vaulted, err)
	}
	return nil
}

func SetLorebookVaulted(db *sql.DB, id int64, vaulted bool) error {
	_, err := db.Exec(`UPDATE lorebooks SET is_vaulted = ? WHERE id = ?`, vaulted, id)
	if err != nil {
		return fmt.Errorf("setting lorebook %d vaulted=%v: %w", id, vaulted, err)
	}
	return nil
}

// ListVaultedSessions is the vault's own session list — the mirror of
// ListSessions' "WHERE is_vaulted = 0" filter.
func ListVaultedSessions(db *sql.DB) ([]Session, error) {
	// Titles may be sealed; this list carries ids only, never ciphertext.
	rows, err := db.Query(`SELECT id, CASE WHEN typeof(title) = 'blob' THEN '' ELSE title END, backend_profile_id, COALESCE(persona_id, 0), COALESCE(lorebook_id, 0), is_vaulted FROM sessions WHERE is_vaulted = 1 ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("listing vaulted sessions: %w", err)
	}
	defer rows.Close()

	var sessions []Session
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.ID, &s.Title, &s.BackendProfileID, &s.PersonaID, &s.LorebookID, &s.IsVaulted); err != nil {
			return nil, fmt.Errorf("scanning vaulted session: %w", err)
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}
