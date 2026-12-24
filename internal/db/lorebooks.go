package db

import (
	"database/sql"
	"fmt"
)

// Lorebook is a session's optional "world info" book — at most one per
// session (sessions.lorebook_id), holding many LorebookEntry rows. See
// LorebookEntry for how an entry decides whether it's active on a given
// turn.
type Lorebook struct {
	ID        int64
	Name      string
	ScanDepth int
	// ImagePath mirrors CharacterCard.ImagePath — relative to
	// web/static, "" means no image uploaded.
	ImagePath string
	// EntryCount is populated by ListLorebooks only (a COUNT(*) join,
	// not a stored column) — shown in World's list so "how big is this
	// book" doesn't require opening it.
	EntryCount int
	// ChatCount is populated by ListLorebooks only: how many sessions
	// use this book (and would be deleted along with it).
	ChatCount int
	// VaultedChatCount mirrors CharacterCard.VaultedChatCount.
	VaultedChatCount int
	// IsVaulted mirrors CharacterCard.IsVaulted: hidden from
	// ListLorebooks only, GetLorebook still resolves it.
	IsVaulted bool
}

// LorebookEntry.TriggerStrategy is "constant" (always included whenever
// its lorebook is attached) or "selective" (only included when one of
// Keys is matched in the recent conversation — see
// internal/web/handlers_chat.go's resolveLorebookContent for the matching
// logic). Probability (0-100) is rolled only for an entry that already
// triggered by the rules above — it's a further dampener ("include this
// 30% of the time it would otherwise apply"), not a separate trigger
// path; 100 (the default) always passes. InsertionOrder controls
// concatenation order among entries that are all active at once.
type LorebookEntry struct {
	ID              int64
	LorebookID      int64
	Keys            []string
	Content         string
	TriggerStrategy string
	InsertionOrder  int
	Probability     int
	Enabled         bool
}

// ListLorebooks returns one page of lorebooks, ordered by name. limit < 0
// means "no limit" (SQLite's own LIMIT -1), for callers that need every
// row (name de-duplication on import, the new-session picker).
// Vaulted lorebooks are excluded (see ListVaultedLorebooks).
func ListLorebooks(db *sql.DB, limit, offset int) ([]Lorebook, error) {
	return listLorebooks(db, false, limit, offset)
}

// ListVaultedLorebooks is the vault's own lorebook list.
func ListVaultedLorebooks(db *sql.DB) ([]Lorebook, error) {
	return listLorebooks(db, true, -1, 0)
}

func listLorebooks(db *sql.DB, vaulted bool, limit, offset int) ([]Lorebook, error) {
	rows, err := db.Query(`
		SELECT l.id, l.name, l.scan_depth, l.image_path, COUNT(e.id), (SELECT COUNT(*) FROM sessions s WHERE s.lorebook_id = l.id),
			(SELECT COUNT(*) FROM sessions s WHERE s.lorebook_id = l.id AND s.is_vaulted = 1), l.is_vaulted
		FROM lorebooks l
		LEFT JOIN lorebook_entries e ON e.lorebook_id = l.id
		WHERE l.is_vaulted = ?
		GROUP BY l.id, l.name, l.scan_depth, l.image_path
		ORDER BY l.name, l.id
		LIMIT ? OFFSET ?`, vaulted, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("listing lorebooks: %w", err)
	}
	defer rows.Close()

	var books []Lorebook
	for rows.Next() {
		var l Lorebook
		if err := rows.Scan(&l.ID, &l.Name, &l.ScanDepth, &l.ImagePath, &l.EntryCount, &l.ChatCount, &l.VaultedChatCount, &l.IsVaulted); err != nil {
			return nil, fmt.Errorf("scanning lorebook: %w", err)
		}
		books = append(books, l)
	}
	return books, rows.Err()
}

func CountLorebooks(db *sql.DB) (int, error) {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM lorebooks WHERE is_vaulted = 0`).Scan(&n); err != nil {
		return 0, fmt.Errorf("counting lorebooks: %w", err)
	}
	return n, nil
}

func GetLorebook(db *sql.DB, id int64) (Lorebook, error) {
	var l Lorebook
	err := db.QueryRow(`SELECT id, name, scan_depth, image_path, is_vaulted FROM lorebooks WHERE id = ?`, id).Scan(&l.ID, &l.Name, &l.ScanDepth, &l.ImagePath, &l.IsVaulted)
	if err != nil {
		return Lorebook{}, fmt.Errorf("getting lorebook %d: %w", id, err)
	}
	return l, nil
}

func CreateLorebook(db *sql.DB, l Lorebook) (int64, error) {
	if l.ScanDepth == 0 {
		l.ScanDepth = 4
	}
	res, err := db.Exec(`INSERT INTO lorebooks (name, is_vaulted, scan_depth) VALUES (?, ?, ?)`, l.Name, l.IsVaulted, l.ScanDepth)
	if err != nil {
		return 0, fmt.Errorf("creating lorebook: %w", err)
	}
	return res.LastInsertId()
}

func UpdateLorebook(db *sql.DB, l Lorebook) error {
	_, err := db.Exec(
		`UPDATE lorebooks SET name = ?, scan_depth = COALESCE(NULLIF(?, 0), scan_depth), updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`,
		l.Name, l.ScanDepth, l.ID,
	)
	if err != nil {
		return fmt.Errorf("updating lorebook %d: %w", l.ID, err)
	}
	return nil
}

// DeleteLorebook also deletes every session using it — see
// deleteWithSessions. The web handler confirms with the user first.
// Returns generated-image files now orphaned by that cascade — the
// caller is responsible for removing them from disk.
func DeleteLorebook(db *sql.DB, id int64) ([]string, error) {
	return deleteWithSessions(db, lorebookSessionIDs, "lorebooks", id)
}

// UpdateLorebookImagePath mirrors UpdateCharacterCardImagePath — its own
// multipart upload request, separate from the plain-text rename form.
func UpdateLorebookImagePath(db *sql.DB, id int64, imagePath string) error {
	_, err := db.Exec(`UPDATE lorebooks SET image_path = ? WHERE id = ?`, imagePath, id)
	if err != nil {
		return fmt.Errorf("updating lorebook %d image: %w", id, err)
	}
	return nil
}

// ListLorebookEntries opens a vaulted lorebook's entries with key; without
// it (or with a wrong one) it fails rather than return part of the book.
func ListLorebookEntries(db *sql.DB, key []byte, lorebookID int64) ([]LorebookEntry, error) {
	rows, err := db.Query(
		`SELECT id, lorebook_id, keys, content, trigger_strategy, insertion_order, probability, enabled
		 FROM lorebook_entries WHERE lorebook_id = ? ORDER BY insertion_order, id`,
		lorebookID,
	)
	if err != nil {
		return nil, fmt.Errorf("listing entries for lorebook %d: %w", lorebookID, err)
	}
	defer rows.Close()

	var entries []LorebookEntry
	for rows.Next() {
		var e LorebookEntry
		var keys, content storedText
		var enabled int
		if err := rows.Scan(&e.ID, &e.LorebookID, &keys, &content, &e.TriggerStrategy, &e.InsertionOrder, &e.Probability, &enabled); err != nil {
			return nil, fmt.Errorf("scanning lorebook entry: %w", err)
		}
		if err := e.open(key, keys, content); err != nil {
			return nil, err
		}
		e.Enabled = enabled != 0
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func GetLorebookEntry(db *sql.DB, key []byte, id int64) (LorebookEntry, error) {
	var e LorebookEntry
	var keys, content storedText
	var enabled int
	err := db.QueryRow(
		`SELECT id, lorebook_id, keys, content, trigger_strategy, insertion_order, probability, enabled FROM lorebook_entries WHERE id = ?`, id,
	).Scan(&e.ID, &e.LorebookID, &keys, &content, &e.TriggerStrategy, &e.InsertionOrder, &e.Probability, &enabled)
	if err == nil {
		err = e.open(key, keys, content)
	}
	if err != nil {
		return LorebookEntry{}, fmt.Errorf("getting lorebook entry %d: %w", id, err)
	}
	e.Enabled = enabled != 0
	return e, nil
}

// CreateLorebookEntry seals the entry when its lorebook is vaulted (key
// required, ErrVaultKeyRequired otherwise).
func CreateLorebookEntry(db *sql.DB, key []byte, e LorebookEntry) (int64, error) {
	err := inTx(db, func(tx *sql.Tx) error {
		k, err := rowSealKey(tx, "lorebooks", e.LorebookID, key)
		if err != nil {
			return err
		}
		res, err := tx.Exec(
			`INSERT INTO lorebook_entries (lorebook_id, trigger_strategy, insertion_order, probability, enabled) VALUES (?, ?, ?, ?, ?)`,
			e.LorebookID, e.TriggerStrategy, e.InsertionOrder, e.Probability, boolToInt(e.Enabled),
		)
		if err != nil {
			return err
		}
		if e.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		return writeEntryTexts(tx, k, e)
	})
	if err != nil {
		return 0, fmt.Errorf("creating lorebook entry: %w", err)
	}
	return e.ID, nil
}

// UpdateLorebookEntry seals when the entry's lorebook (as stored, not
// e.LorebookID) is vaulted.
func UpdateLorebookEntry(db *sql.DB, key []byte, e LorebookEntry) error {
	err := inTx(db, func(tx *sql.Tx) error {
		k, err := entrySealKey(tx, e.ID, key)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE lorebook_entries SET trigger_strategy = ?, insertion_order = ?, probability = ?, enabled = ? WHERE id = ?`,
			e.TriggerStrategy, e.InsertionOrder, e.Probability, boolToInt(e.Enabled), e.ID); err != nil {
			return err
		}
		return writeEntryTexts(tx, k, e)
	})
	if err != nil {
		return fmt.Errorf("updating lorebook entry %d: %w", e.ID, err)
	}
	return nil
}

func DeleteLorebookEntry(db *sql.DB, id int64) error {
	_, err := db.Exec(`DELETE FROM lorebook_entries WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("deleting lorebook entry %d: %w", id, err)
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
