package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

// Cards and lorebooks follow the chat rules: MoveIn with a key seals,
// MoveOut decrypts with the flag flip or refuses and changes nothing,
// and a keyless browser gets the unlock pad, never the text.
func TestVaultLibraryMoveInOutAndKeylessRefusal(t *testing.T) {
	f := newFixture(t)
	if err := db.SetVaultPIN(f.db, "goodhash", "salt", 4); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateCharacterCard(f.db, nil, db.CharacterCard{ID: f.cardA, Name: "Merlin", Description: "card-secret"}); err != nil {
		t.Fatal(err)
	}
	entryID, err := db.CreateLorebookEntry(f.db, nil, db.LorebookEntry{LorebookID: f.lorebook, Keys: []string{"lore-key"}, Content: "lore-secret", TriggerStrategy: "constant", Probability: 100, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	gate := NewVaultGate()
	vh := VaultHandlers{DB: f.db, Gate: gate}
	withKey := unlockedCookieWithKey(t, gate, testVaultKey)
	plaintext := func() int {
		return f.count(t, `SELECT COUNT(*) FROM character_cards WHERE id = ? AND (typeof(description) = 'text' OR typeof(raw_json) = 'text')`, f.cardA) +
			f.count(t, `SELECT COUNT(*) FROM lorebook_entries WHERE lorebook_id = ? AND (typeof(content) = 'text' OR typeof(keys) = 'text')`, f.lorebook)
	}
	for _, kind := range []struct {
		name string
		id   int64
	}{{"characters", f.cardA}, {"worlds", f.lorebook}} {
		params := map[string]string{"kind": kind.name, "id": fmt.Sprint(kind.id)}
		if w := vaultTextPost(vh.MoveIn, "", params, withKey); w.Code != http.StatusSeeOther {
			t.Fatalf("MoveIn %s: %d", kind.name, w.Code)
		}
	}
	if n := plaintext(); n != 0 {
		t.Fatalf("MoveIn with key left %d plaintext rows", n)
	}

	// Unlocked without a key: refused, no text in the response.
	keyless := unlockedCookie(t, gate)
	ch := CharacterHandlers{DB: f.db, Gate: gate}
	wh := WorldHandlers{DB: f.db, Gate: gate}
	entryPath := map[string]string{"id": fmt.Sprint(f.lorebook), "entryID": fmt.Sprint(entryID)}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"character edit": get(ch.EditForm, "/x", map[string]string{"id": fmt.Sprint(f.cardA)}, keyless),
		"lorebook show":  get(wh.Show, "/x", map[string]string{"id": fmt.Sprint(f.lorebook)}, keyless),
		"entry edit":     get(wh.EntryEditForm, "/x", entryPath, keyless),
		"entry update":   vaultTextPost(wh.EntryUpdate, "content=overwrite&keys=x", entryPath, keyless),
	} {
		if body := w.Body.String(); w.Code != http.StatusForbidden || strings.Contains(body, "card-secret") || strings.Contains(body, "lore-secret") {
			t.Errorf("%s keyless: %d", name, w.Code)
		}
	}
	if w := get(ch.EditForm, "/x", map[string]string{"id": fmt.Sprint(f.cardA)}, withKey); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "card-secret") {
		t.Errorf("edit form with key: %d", w.Code)
	}
	if w := get(wh.EntryEditForm, "/x", entryPath, withKey); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "lore-secret") {
		t.Errorf("entry edit with key: %d", w.Code)
	}
	if e, err := db.GetLorebookEntry(f.db, testVaultKey, entryID); err != nil || e.Content != "lore-secret" {
		t.Fatalf("keyless update touched the entry: %+v, %v", e, err)
	}

	for _, kind := range []struct {
		name string
		id   int64
	}{{"characters", f.cardA}, {"worlds", f.lorebook}} {
		params := map[string]string{"kind": kind.name, "id": fmt.Sprint(kind.id)}
		if w := vaultTextPost(vh.MoveOut, "pin_hash=goodhash", params, nil); w.Code != http.StatusConflict {
			t.Fatalf("MoveOut %s without key: %d %s", kind.name, w.Code, w.Body)
		}
	}
	if c, _ := db.GetCharacterCard(f.db, testVaultKey, f.cardA); !c.IsVaulted || plaintext() != 0 {
		t.Fatal("refused MoveOut changed the card or lorebook")
	}
	for _, kind := range []struct {
		name string
		id   int64
	}{{"characters", f.cardA}, {"worlds", f.lorebook}} {
		params := map[string]string{"kind": kind.name, "id": fmt.Sprint(kind.id)}
		if w := vaultTextPost(vh.MoveOut, "pin_hash=goodhash&enc_key_hash="+hexKey(testVaultKey), params, nil); w.Code != http.StatusSeeOther {
			t.Fatalf("MoveOut %s with key: %d %s", kind.name, w.Code, w.Body)
		}
	}
	if c, err := db.GetCharacterCard(f.db, nil, f.cardA); err != nil || c.IsVaulted || c.Description != "card-secret" {
		t.Fatalf("moved-out card: %+v, %v", c, err)
	}
	if e, err := db.GetLorebookEntry(f.db, nil, entryID); err != nil || e.Content != "lore-secret" || e.Keys[0] != "lore-key" {
		t.Fatalf("moved-out entry: %+v, %v", e, err)
	}
}

// Unlock seals cards and lorebooks moved in without a key.
func TestUnlockSealsVaultLibrary(t *testing.T) {
	f := newFixture(t)
	if err := db.SetVaultPIN(f.db, "goodhash", "salt", 4); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateLorebookEntry(f.db, nil, db.LorebookEntry{LorebookID: f.lorebook, Content: "waiting-lore"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetCharacterCardVaulted(f.db, f.cardA, true); err != nil {
		t.Fatal(err)
	}
	if err := db.SetLorebookVaulted(f.db, f.lorebook, true); err != nil {
		t.Fatal(err)
	}
	h := VaultHandlers{DB: f.db, Gate: NewVaultGate()}
	if w := vaultTextPost(h.Unlock, "pin_hash=goodhash&enc_key_hash="+hexKey(testVaultKey), nil, nil); len(w.Result().Cookies()) == 0 {
		t.Fatalf("unlock: %d %s", w.Code, w.Body)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM character_cards WHERE id = ? AND typeof(raw_json) = 'text'`, f.cardA) +
		f.count(t, `SELECT COUNT(*) FROM lorebook_entries WHERE content LIKE '%waiting-lore%'`); n != 0 {
		t.Fatal("unlock left vaulted card or lorebook text in plaintext")
	}
}
