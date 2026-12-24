package db

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func secretCard(name string, vaulted bool) CharacterCard {
	return CharacterCard{
		Name: name, IsVaulted: vaulted,
		Description: "secret-desc", Personality: "secret-pers", Scenario: "secret-scen",
		FirstMessage: "secret-first", AlternateGreetings: []string{"secret-alt-1", "secret-alt-2"},
		ExampleMessages: "secret-examples", AuthorNote: "secret-note",
	}
}

func sameCardText(a, b CharacterCard) bool {
	return a.Description == b.Description && a.Personality == b.Personality && a.Scenario == b.Scenario &&
		a.FirstMessage == b.FirstMessage && slices.Equal(a.AlternateGreetings, b.AlternateGreetings) &&
		a.ExampleMessages == b.ExampleMessages && a.AuthorNote == b.AuthorNote
}

// libraryStorage is every stored card and entry text value, quoted (a
// sealed BLOB shows as X'..'), plus the vault flags: equal snapshots mean
// nothing changed.
func libraryStorage(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	var s string
	err := sqlDB.QueryRow(`SELECT
		COALESCE((SELECT group_concat(id || quote(description) || quote(personality) || quote(scenario) || quote(first_message) || quote(alternate_greetings) || quote(example_messages) || quote(author_note) || quote(raw_json) || is_vaulted, '|') FROM character_cards), '') || '#' ||
		COALESCE((SELECT group_concat(id || quote(keys) || quote(content), '|') FROM lorebook_entries), '') || '#' ||
		COALESCE((SELECT group_concat(id || is_vaulted, '|') FROM lorebooks), '')`).Scan(&s)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sealedCardColumns(t *testing.T, sqlDB *sql.DB, id int64) int {
	t.Helper()
	var n int
	if err := sqlDB.QueryRow(`SELECT (typeof(description) = 'blob') + (typeof(personality) = 'blob') + (typeof(scenario) = 'blob') + (typeof(first_message) = 'blob') +
		(typeof(alternate_greetings) = 'blob') + (typeof(example_messages) = 'blob') + (typeof(author_note) = 'blob') + (typeof(raw_json) = 'blob')
		FROM character_cards WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func plainLibraryText(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	var s string
	if err := sqlDB.QueryRow(`SELECT
		COALESCE((SELECT group_concat(description || personality || scenario || first_message || alternate_greetings || example_messages || author_note || raw_json) FROM character_cards
			WHERE typeof(description) = 'text' AND typeof(raw_json) = 'text'), '') ||
		COALESCE((SELECT group_concat(keys || content) FROM lorebook_entries WHERE typeof(content) = 'text' AND typeof(keys) = 'text'), '')`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newVaultedBook(t *testing.T, sqlDB *sql.DB, key []byte) (bookID, entryID int64) {
	t.Helper()
	bookID, err := CreateLorebook(sqlDB, Lorebook{Name: "Hidden isle", IsVaulted: true})
	if err != nil {
		t.Fatal(err)
	}
	entryID, err = CreateLorebookEntry(sqlDB, key, LorebookEntry{LorebookID: bookID, Keys: []string{"secret-key"}, Content: "secret-lore", TriggerStrategy: "selective", Probability: 100, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return bookID, entryID
}

func TestVaultedLibraryRoundtrip(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	want := secretCard("Hidden mage", true)
	cardID, err := CreateCharacterCard(sqlDB, textKey, want)
	if err != nil {
		t.Fatal(err)
	}
	bookID, entryID := newVaultedBook(t, sqlDB, textKey)
	plainID, err := CreateCharacterCard(sqlDB, nil, secretCard("Plain mage", false))
	if err != nil {
		t.Fatal(err)
	}
	if n := sealedCardColumns(t, sqlDB, cardID); n != len(cardTextColumns) {
		t.Fatalf("%d of %d card columns sealed", n, len(cardTextColumns))
	}
	if sealedCardColumns(t, sqlDB, plainID) != 0 {
		t.Fatal("a card outside the vault was sealed")
	}
	if strings.Contains(plainLibraryText(t, sqlDB), "secret-lore") || strings.Count(plainLibraryText(t, sqlDB), "secret-desc") != 2 { // plain card: column + raw_json
		t.Fatal("vaulted text stored in plaintext")
	}

	got, err := GetCharacterCard(sqlDB, textKey, cardID)
	if err != nil || !sameCardText(got, want) || got.Name != "Hidden mage" || !got.IsVaulted {
		t.Fatalf("get: %+v, %v", got, err)
	}
	listed, err := ListVaultedCharacterCards(sqlDB, textKey)
	if err != nil || len(listed) != 1 || !sameCardText(listed[0], want) {
		t.Fatalf("vault list: %+v, %v", listed, err)
	}
	sessionID, err := CreateSession(sqlDB, nil, Session{Title: "plain chat", BackendProfileID: profileID, LorebookID: bookID})
	if err != nil {
		t.Fatal(err)
	}
	if err := AttachCharacterToSession(sqlDB, sessionID, cardID, 0); err != nil {
		t.Fatal(err)
	}
	inSession, err := ListCharacterCardsForSession(sqlDB, textKey, sessionID)
	if err != nil || len(inSession) != 1 || !sameCardText(inSession[0], want) {
		t.Fatalf("session characters: %+v, %v", inSession, err)
	}

	want.Description, want.AlternateGreetings = "secret-desc-2", []string{"secret-alt-3"}
	want.ID = cardID
	if err := UpdateCharacterCard(sqlDB, textKey, want); err != nil {
		t.Fatal(err)
	}
	if got, err := GetCharacterCard(sqlDB, textKey, cardID); err != nil || !sameCardText(got, want) || sealedCardColumns(t, sqlDB, cardID) != len(cardTextColumns) {
		t.Fatalf("updated: %+v, %v", got, err)
	}

	entries, err := ListLorebookEntries(sqlDB, textKey, bookID)
	if err != nil || len(entries) != 1 || entries[0].Content != "secret-lore" || !slices.Equal(entries[0].Keys, []string{"secret-key"}) {
		t.Fatalf("entries: %+v, %v", entries, err)
	}
	entry := entries[0]
	entry.Content, entry.Keys, entry.Enabled = "secret-lore-2", []string{"secret-key-2"}, false
	if err := UpdateLorebookEntry(sqlDB, textKey, entry); err != nil {
		t.Fatal(err)
	}
	if e, err := GetLorebookEntry(sqlDB, textKey, entryID); err != nil || e.Content != "secret-lore-2" || e.Keys[0] != "secret-key-2" || e.Enabled {
		t.Fatalf("updated entry: %+v, %v", e, err)
	}
	if strings.Contains(plainLibraryText(t, sqlDB), "secret-lore") {
		t.Fatal("updated entry stored in plaintext")
	}
}

func TestVaultedLibraryRefusedWithoutKey(t *testing.T) {
	sqlDB, profileID := openTextTestDB(t)
	cardID, err := CreateCharacterCard(sqlDB, textKey, secretCard("Hidden mage", true))
	if err != nil {
		t.Fatal(err)
	}
	bookID, entryID := newVaultedBook(t, sqlDB, textKey)
	sessionID, err := CreateSession(sqlDB, nil, Session{Title: "plain chat", BackendProfileID: profileID})
	if err != nil {
		t.Fatal(err)
	}
	if err := AttachCharacterToSession(sqlDB, sessionID, cardID, 0); err != nil {
		t.Fatal(err)
	}
	before := libraryStorage(t, sqlDB)

	for _, c := range []struct {
		key  []byte
		want error
	}{{nil, ErrVaultKeyRequired}, {otherKey, ErrVaultKeyMismatch}} {
		reads := map[string]error{}
		_, reads["get card"] = GetCharacterCard(sqlDB, c.key, cardID)
		_, reads["session cards"] = ListCharacterCardsForSession(sqlDB, c.key, sessionID)
		_, reads["entries"] = ListLorebookEntries(sqlDB, c.key, bookID)
		_, reads["entry"] = GetLorebookEntry(sqlDB, c.key, entryID)
		for name, err := range reads {
			if !errors.Is(err, c.want) {
				t.Errorf("%s with key %v: %v, want %v", name, c.key != nil, err, c.want)
			}
		}
	}
	// The vault list without a key keeps names but blanks sealed text; a
	// wrong key fails it.
	if listed, err := ListVaultedCharacterCards(sqlDB, nil); err != nil || len(listed) != 1 || listed[0].Name != "Hidden mage" || listed[0].Description != "" {
		t.Fatalf("keyless vault list: %+v, %v", listed, err)
	}
	if _, err := ListVaultedCharacterCards(sqlDB, otherKey); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("wrong-key vault list: %v", err)
	}

	writes := map[string]error{}
	_, writes["create card"] = CreateCharacterCard(sqlDB, nil, secretCard("Leak", true))
	writes["update card"] = UpdateCharacterCard(sqlDB, nil, CharacterCard{ID: cardID, Name: "Hidden mage", Description: "leak"})
	_, writes["create entry"] = CreateLorebookEntry(sqlDB, nil, LorebookEntry{LorebookID: bookID, Content: "leak"})
	writes["update entry"] = UpdateLorebookEntry(sqlDB, nil, LorebookEntry{ID: entryID, LorebookID: bookID, Content: "leak"})
	for name, err := range writes {
		if !errors.Is(err, ErrVaultKeyRequired) {
			t.Errorf("%s without key: %v", name, err)
		}
	}
	if libraryStorage(t, sqlDB) != before {
		t.Fatal("a refused operation changed storage")
	}
}

func TestVaultedLibraryCorruptionAndRowBinding(t *testing.T) {
	sqlDB, _ := openTextTestDB(t)
	cardID, err := CreateCharacterCard(sqlDB, textKey, secretCard("Hidden mage", true))
	if err != nil {
		t.Fatal(err)
	}
	otherCard, err := CreateCharacterCard(sqlDB, textKey, secretCard("Other mage", true))
	if err != nil {
		t.Fatal(err)
	}
	bookID, entryID := newVaultedBook(t, sqlDB, textKey)
	secondEntry, err := CreateLorebookEntry(sqlDB, textKey, LorebookEntry{LorebookID: bookID, Keys: []string{"k2"}, Content: "secret-lore-b"})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}

	// A ciphertext moved to another column or row fails to open.
	exec(`UPDATE character_cards SET personality = description WHERE id = ?`, cardID)
	if _, err := GetCharacterCard(sqlDB, textKey, cardID); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("column swap: %v", err)
	}
	exec(`UPDATE character_cards SET description = (SELECT description FROM character_cards WHERE id = ?) WHERE id = ?`, cardID, otherCard)
	if _, err := GetCharacterCard(sqlDB, textKey, otherCard); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("row swap: %v", err)
	}
	exec(`UPDATE lorebook_entries SET content = (SELECT content FROM lorebook_entries WHERE id = ?) WHERE id = ?`, entryID, secondEntry)
	if _, err := ListLorebookEntries(sqlDB, textKey, bookID); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("entry swap: %v", err)
	}
	// A flipped byte or a truncated value fails too.
	exec(`UPDATE lorebook_entries SET content = substr(content, 1, 5) WHERE id = ?`, secondEntry)
	if _, err := GetLorebookEntry(sqlDB, textKey, secondEntry); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("truncated entry: %v", err)
	}
	exec(`UPDATE lorebook_entries SET keys = CAST(X'00' || substr(keys, 2) AS BLOB) WHERE id = ?`, entryID)
	if _, err := GetLorebookEntry(sqlDB, textKey, entryID); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("flipped entry keys: %v", err)
	}

	// Moving a corrupted item out aborts with nothing changed.
	before := libraryStorage(t, sqlDB)
	if err := MoveCharacterCardOutOfVault(sqlDB, textKey, cardID); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("move out corrupted card: %v", err)
	}
	if err := MoveLorebookOutOfVault(sqlDB, textKey, bookID); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("move out corrupted lorebook: %v", err)
	}
	if libraryStorage(t, sqlDB) != before {
		t.Fatal("a failed move out changed storage")
	}
}

func TestSealVaultedTextMigratesLibrary(t *testing.T) {
	sqlDB, _ := openTextTestDB(t)
	cardID, err := CreateCharacterCard(sqlDB, nil, secretCard("Old mage", false))
	if err != nil {
		t.Fatal(err)
	}
	plainID, err := CreateCharacterCard(sqlDB, nil, CharacterCard{Name: "Visible", Description: "visible-desc"})
	if err != nil {
		t.Fatal(err)
	}
	bookID, err := CreateLorebook(sqlDB, Lorebook{Name: "Old isle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateLorebookEntry(sqlDB, nil, LorebookEntry{LorebookID: bookID, Keys: []string{"secret-key"}, Content: "secret-lore"}); err != nil {
		t.Fatal(err)
	}
	// MoveIn without a key: flags flip, text stays plaintext and readable.
	if err := SetCharacterCardVaulted(sqlDB, cardID, true); err != nil {
		t.Fatal(err)
	}
	if err := SetLorebookVaulted(sqlDB, bookID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := GetCharacterCard(sqlDB, nil, cardID); err != nil {
		t.Fatalf("pre-encryption card must stay readable: %v", err)
	}

	// Text already sealed under textKey: another key must not seal anything.
	if _, err := CreateCharacterCard(sqlDB, textKey, secretCard("Sealed mage", true)); err != nil {
		t.Fatal(err)
	}
	before := libraryStorage(t, sqlDB)
	if err := SealVaultedText(sqlDB, otherKey); !errors.Is(err, ErrVaultKeyMismatch) {
		t.Fatalf("foreign key: %v", err)
	}
	if libraryStorage(t, sqlDB) != before {
		t.Fatal("a foreign key sealed something")
	}

	for range 2 {
		if err := SealVaultedText(sqlDB, textKey); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(plainLibraryText(t, sqlDB), "secret-") || !strings.Contains(plainLibraryText(t, sqlDB), "visible-desc") {
		t.Fatal("migration left vaulted text plaintext or touched a card outside the vault")
	}
	if sealedCardColumns(t, sqlDB, cardID) != len(cardTextColumns) || sealedCardColumns(t, sqlDB, plainID) != 0 {
		t.Fatal("wrong card columns sealed")
	}
	if got, err := GetCharacterCard(sqlDB, textKey, cardID); err != nil || !sameCardText(got, secretCard("", false)) {
		t.Fatalf("migrated card: %+v, %v", got, err)
	}
	if e, err := ListLorebookEntries(sqlDB, textKey, bookID); err != nil || e[0].Content != "secret-lore" || e[0].Keys[0] != "secret-key" {
		t.Fatalf("migrated entries: %+v, %v", e, err)
	}
}

func TestMoveLibraryOutOfVaultIsLossless(t *testing.T) {
	sqlDB, _ := openTextTestDB(t)
	want := secretCard("Hidden mage", true)
	cardID, err := CreateCharacterCard(sqlDB, textKey, want)
	if err != nil {
		t.Fatal(err)
	}
	bookID, _ := newVaultedBook(t, sqlDB, textKey)
	before := libraryStorage(t, sqlDB)
	for _, key := range [][]byte{nil, otherKey} {
		if err := MoveCharacterCardOutOfVault(sqlDB, key, cardID); !errors.Is(err, ErrVaultKeyRequired) && !errors.Is(err, ErrVaultKeyMismatch) {
			t.Fatalf("card move out with key %v: %v", key != nil, err)
		}
		if err := MoveLorebookOutOfVault(sqlDB, key, bookID); !errors.Is(err, ErrVaultKeyRequired) && !errors.Is(err, ErrVaultKeyMismatch) {
			t.Fatalf("lorebook move out with key %v: %v", key != nil, err)
		}
		if libraryStorage(t, sqlDB) != before {
			t.Fatal("a refused move out changed storage")
		}
	}
	if err := MoveCharacterCardOutOfVault(sqlDB, textKey, cardID); err != nil {
		t.Fatal(err)
	}
	if err := MoveLorebookOutOfVault(sqlDB, textKey, bookID); err != nil {
		t.Fatal(err)
	}
	got, err := GetCharacterCard(sqlDB, nil, cardID)
	if err != nil || got.IsVaulted || !sameCardText(got, want) || sealedCardColumns(t, sqlDB, cardID) != 0 {
		t.Fatalf("moved out card: %+v, %v", got, err)
	}
	var rawJSON string
	if err := sqlDB.QueryRow(`SELECT raw_json FROM character_cards WHERE id = ?`, cardID).Scan(&rawJSON); err != nil || !strings.Contains(rawJSON, "secret-examples") {
		t.Fatalf("raw_json after move out: %q, %v", rawJSON, err)
	}
	if book, err := GetLorebook(sqlDB, bookID); err != nil || book.IsVaulted {
		t.Fatalf("moved out lorebook: %+v, %v", book, err)
	}
	if e, err := ListLorebookEntries(sqlDB, nil, bookID); err != nil || e[0].Content != "secret-lore" || e[0].Keys[0] != "secret-key" {
		t.Fatalf("moved out entries: %+v, %v", e, err)
	}
}

// The database file itself keeps no copy of card or entry text the
// migration sealed (secure_delete zeroes the freed pages).
func TestSealedLibraryLeavesNoPlaintextInFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	sqlDB, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	card := secretCard("File mage", false)
	card.Description = strings.Repeat("file-card-marker ", 50)
	cardID, err := CreateCharacterCard(sqlDB, nil, card)
	if err != nil {
		t.Fatal(err)
	}
	bookID, err := CreateLorebook(sqlDB, Lorebook{Name: "File isle"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateLorebookEntry(sqlDB, nil, LorebookEntry{LorebookID: bookID, Keys: []string{"file-key-marker"}, Content: strings.Repeat("file-lore-marker ", 50)}); err != nil {
		t.Fatal(err)
	}
	if err := SetCharacterCardVaulted(sqlDB, cardID, true); err != nil {
		t.Fatal(err)
	}
	if err := SetLorebookVaulted(sqlDB, bookID, true); err != nil {
		t.Fatal(err)
	}
	if err := SealVaultedText(sqlDB, textKey); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"file-card-marker", "file-lore-marker", "file-key-marker", "secret-examples"} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Errorf("%q still in the database file after sealing", marker)
		}
	}
}
