package db

// vault_text.go: at-rest encryption of vaulted text: a session's
// message contents and their alternatives, summary and title, plus the
// character card and lorebook texts of vault_library.go.
// Same primitive as the vault's files (AES-256-GCM, fresh random
// nonce), plus additional data naming the row the value belongs to, so
// a ciphertext copied into another row or column fails to open.
//
// The key is the vault's in-memory EncKey, passed explicitly by the
// caller for one operation. This package never stores it. Rules:
//   - writes to a vaulted row seal; without a key they fail with
//     ErrVaultKeyRequired instead of writing plaintext;
//   - reads open sealed values; without a key they fail the same way;
//   - plaintext values (data written before this existed, or a session
//     moved in without a key) stay readable and are sealed by
//     SealVaultedText on the next real unlock.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strconv"
)

var (
	// ErrVaultKeyRequired: the operation touches vaulted text and the
	// request holds no decrypt key (vault locked or unlocked without one).
	ErrVaultKeyRequired = errors.New("vault key required for encrypted text")
	// ErrVaultKeyMismatch: the key cannot open text already sealed in the
	// database. Nothing is written with such a key.
	ErrVaultKeyMismatch = errors.New("vault key does not match the encrypted text")
)

// storedText is a text column as stored. Plaintext is a TEXT value;
// ciphertext is a BLOB (nonce || sealed bytes). The storage class is
// the marker, so no user text, old or new, can be mistaken for
// ciphertext, and SQL tells them apart with typeof(col) = 'blob'.
type storedText struct{ v any } // string or []byte

func plainStored(s string) storedText { return storedText{s} }

func (s *storedText) Scan(src any) error {
	switch x := src.(type) {
	case string:
		s.v = x
	case []byte:
		s.v = append([]byte{}, x...)
	default:
		return fmt.Errorf("stored text: unexpected %T", src)
	}
	return nil
}

// Value binds plaintext as TEXT and ciphertext as BLOB.
func (s storedText) Value() (driver.Value, error) {
	if s.v == nil {
		return "", nil
	}
	return s.v, nil
}

func (s storedText) sealed() bool { _, ok := s.v.([]byte); return ok }

func textAAD(field string, id int64) []byte {
	return []byte("aivalon/vault-text/v1/" + field + "/" + strconv.FormatInt(id, 10))
}

func vaultGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, ErrVaultKeyRequired
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealText(key []byte, field string, id int64, plain string) (storedText, error) {
	gcm, err := vaultGCM(key)
	if err != nil {
		return storedText{}, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return storedText{}, fmt.Errorf("generating nonce: %w", err)
	}
	return storedText{gcm.Seal(nonce, nonce, []byte(plain), textAAD(field, id))}, nil
}

// openText returns plaintext values unchanged and opens sealed ones.
func openText(key []byte, field string, id int64, stored storedText) (string, error) {
	data, ok := stored.v.([]byte)
	if !ok {
		s, _ := stored.v.(string)
		return s, nil
	}
	gcm, err := vaultGCM(key)
	if err != nil {
		return "", err
	}
	if len(data) < gcm.NonceSize() {
		return "", ErrVaultKeyMismatch
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], textAAD(field, id))
	if err != nil {
		return "", ErrVaultKeyMismatch
	}
	return string(plain), nil
}

// sealIf seals plain when key is set (the session is vaulted) and
// returns it as plaintext otherwise.
func sealIf(key []byte, field string, id int64, plain string) (storedText, error) {
	if key == nil {
		return plainStored(plain), nil
	}
	return sealText(key, field, id, plain)
}

const (
	fieldMessage = "messages.content" // also message_alternatives.content, keyed by message_id
	fieldSummary = "sessions.summary"
	fieldTitle   = "sessions.title"
)

type querier interface {
	Exec(string, ...any) (sql.Result, error)
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

// rowSealKey takes SQLite's write lock (a no-op UPDATE) before reading
// table's is_vaulted, so a concurrent MoveIn/MoveOut cannot flip the
// flag between this check and the caller's write. It returns the key to
// seal with, or nil for a row outside the vault. table is a constant
// from this package, never user input.
func rowSealKey(tx querier, table string, id int64, key []byte) ([]byte, error) {
	var vaulted bool
	err := tx.QueryRow(`UPDATE `+table+` SET is_vaulted = is_vaulted WHERE id = ? RETURNING is_vaulted`, id).Scan(&vaulted)
	if err != nil {
		return nil, fmt.Errorf("checking %s %d vault state: %w", table, id, err)
	}
	if !vaulted {
		return nil, nil
	}
	if len(key) != 32 {
		return nil, ErrVaultKeyRequired
	}
	return key, nil
}

func sessionSealKey(tx querier, sessionID int64, key []byte) ([]byte, error) {
	return rowSealKey(tx, "sessions", sessionID, key)
}

// textConverter seals (toSealed) or opens every text value of one row
// and its children, inside tx.
type textConverter func(tx querier, id int64, key []byte, toSealed bool) error

// vaultTextTables lists every vaultable table and how its text converts.
var vaultTextTables = []struct {
	table   string
	convert textConverter
}{
	{"sessions", convertSessionText},
	{"character_cards", convertCardText},
	{"lorebooks", convertLorebookText},
}

// SealVaultedText checks key against text already sealed, then seals
// every plaintext value of every vaulted session (title, summary,
// messages, alternatives), character card and lorebook (entries) in one
// transaction: either all of it is sealed or nothing changes. Run on
// each real unlock.
func SealVaultedText(db *sql.DB, key []byte) error {
	if _, err := vaultGCM(key); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE vault SET id = id WHERE id = 1`); err != nil { // write lock first
		return err
	}
	if err := checkTextKey(tx, key); err != nil {
		return err
	}
	for _, t := range vaultTextTables {
		ids, err := queryIDs(tx, `SELECT id FROM `+t.table+` WHERE is_vaulted = 1`)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := t.convert(tx, id, key, true); err != nil {
				return fmt.Errorf("%s %d: %w", t.table, id, err)
			}
		}
	}
	return tx.Commit()
}

// SealSessionText seals one vaulted session's remaining plaintext, for a
// session just moved in by a browser that holds the key.
func SealSessionText(db *sql.DB, key []byte, sessionID int64) error {
	return sealRowText(db, "sessions", convertSessionText, key, sessionID)
}

// SealCharacterCardText is SealSessionText for a character card.
func SealCharacterCardText(db *sql.DB, key []byte, id int64) error {
	return sealRowText(db, "character_cards", convertCardText, key, id)
}

// SealLorebookText is SealSessionText for a lorebook's entries.
func SealLorebookText(db *sql.DB, key []byte, id int64) error {
	return sealRowText(db, "lorebooks", convertLorebookText, key, id)
}

func sealRowText(db *sql.DB, table string, convert textConverter, key []byte, id int64) error {
	return inTx(db, func(tx *sql.Tx) error {
		k, err := rowSealKey(tx, table, id, key)
		if err != nil || k == nil {
			return err
		}
		if err := checkTextKey(tx, k); err != nil {
			return err
		}
		return convert(tx, id, k, true)
	})
}

// MoveSessionOutOfVault decrypts every sealed value of the session and
// clears is_vaulted in the same transaction. Any value that fails to
// open (no key, wrong key, corrupted row) aborts the whole move, so the
// session never ends up visible outside the vault with text nobody can
// read there.
func MoveSessionOutOfVault(db *sql.DB, key []byte, sessionID int64) error {
	return moveRowOutOfVault(db, "sessions", convertSessionText, key, sessionID)
}

// MoveCharacterCardOutOfVault is MoveSessionOutOfVault for a card.
func MoveCharacterCardOutOfVault(db *sql.DB, key []byte, id int64) error {
	return moveRowOutOfVault(db, "character_cards", convertCardText, key, id)
}

// MoveLorebookOutOfVault is MoveSessionOutOfVault for a lorebook.
func MoveLorebookOutOfVault(db *sql.DB, key []byte, id int64) error {
	return moveRowOutOfVault(db, "lorebooks", convertLorebookText, key, id)
}

func moveRowOutOfVault(db *sql.DB, table string, convert textConverter, key []byte, id int64) error {
	return inTx(db, func(tx *sql.Tx) error {
		if _, err := rowSealKey(tx, table, id, key); err != nil && !errors.Is(err, ErrVaultKeyRequired) {
			return err
		}
		if err := convert(tx, id, key, false); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE `+table+` SET is_vaulted = 0 WHERE id = ?`, id)
		return err
	})
}

// checkTextKey opens one already-sealed value; a key that cannot must
// never seal anything, or the vault would hold text under two keys.
func checkTextKey(tx querier, key []byte) error {
	var field string
	var id int64
	var stored storedText
	err := tx.QueryRow(`
		SELECT 'm', id, content FROM messages WHERE typeof(content) = 'blob'
		UNION ALL SELECT 's', id, summary FROM sessions WHERE typeof(summary) = 'blob'
		UNION ALL SELECT 't', id, title FROM sessions WHERE typeof(title) = 'blob'
		UNION ALL SELECT 'c', id, description FROM character_cards WHERE typeof(description) = 'blob'
		UNION ALL SELECT 'e', id, content FROM lorebook_entries WHERE typeof(content) = 'blob'
		LIMIT 1`).Scan(&field, &id, &stored)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = openText(key, map[string]string{"m": fieldMessage, "s": fieldSummary, "t": fieldTitle, "c": cardField("description"), "e": fieldEntryContent}[field], id, stored)
	return err
}

// convertSessionText seals (toSealed) every plaintext value of one
// session, or opens every sealed one back to plaintext.
func convertSessionText(tx querier, sessionID int64, key []byte, toSealed bool) error {
	convert := func(field string, id int64, stored storedText) (storedText, bool, error) {
		return convertStored(key, field, id, stored, toSealed)
	}
	var title, summary storedText
	if err := tx.QueryRow(`SELECT title, summary FROM sessions WHERE id = ?`, sessionID).Scan(&title, &summary); err != nil {
		return err
	}
	newTitle, changedTitle, err := convert(fieldTitle, sessionID, title)
	if err != nil {
		return err
	}
	newSummary, changedSummary, err := convert(fieldSummary, sessionID, summary)
	if err != nil {
		return err
	}
	if changedTitle || changedSummary {
		if _, err := tx.Exec(`UPDATE sessions SET title = ?, summary = ? WHERE id = ?`, newTitle, newSummary, sessionID); err != nil {
			return err
		}
	}

	type row struct {
		messageID int64
		idx       int64
		content   storedText
	}
	collect := func(query string) ([]row, error) {
		rows, err := tx.Query(query, sessionID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.messageID, &r.idx, &r.content); err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, rows.Err()
	}
	messages, err := collect(`SELECT id, 0, content FROM messages WHERE session_id = ?`)
	if err != nil {
		return err
	}
	for _, m := range messages {
		content, changed, err := convert(fieldMessage, m.messageID, m.content)
		if err != nil {
			return fmt.Errorf("message %d: %w", m.messageID, err)
		}
		if changed {
			if _, err := tx.Exec(`UPDATE messages SET content = ? WHERE id = ?`, content, m.messageID); err != nil {
				return err
			}
		}
	}
	alternatives, err := collect(`SELECT a.message_id, a.idx, a.content FROM message_alternatives a JOIN messages m ON m.id = a.message_id WHERE m.session_id = ?`)
	if err != nil {
		return err
	}
	for _, a := range alternatives {
		content, changed, err := convert(fieldMessage, a.messageID, a.content)
		if err != nil {
			return fmt.Errorf("message %d alternative %d: %w", a.messageID, a.idx, err)
		}
		if changed {
			if _, err := tx.Exec(`UPDATE message_alternatives SET content = ? WHERE message_id = ? AND idx = ?`, content, a.messageID, a.idx); err != nil {
				return err
			}
		}
	}
	return nil
}

// convertStored seals a plaintext value (toSealed) or opens a sealed
// one, and reports whether the value changed.
func convertStored(key []byte, field string, id int64, stored storedText, toSealed bool) (storedText, bool, error) {
	if stored.sealed() == toSealed {
		return stored, false, nil
	}
	if toSealed {
		s, err := sealText(key, field, id, stored.v.(string))
		return s, true, err
	}
	s, err := openText(key, field, id, stored)
	return plainStored(s), true, err
}

func queryIDs(q querier, query string, args ...any) ([]int64, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
