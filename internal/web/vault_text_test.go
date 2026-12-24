package web

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

var testVaultKey = bytes.Repeat([]byte{0x42}, vaultEncKeySize)

func vaultTextPost(handler http.HandlerFunc, form string, pathValues map[string]string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/x", strings.NewReader(form))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range pathValues {
		r.SetPathValue(k, v)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

// Unlock seals text waiting in the vault, and refuses a key that does
// not open text already sealed instead of granting it.
func TestUnlockSealsVaultTextAndRejectsForeignKey(t *testing.T) {
	f := newFixture(t)
	if err := db.SetVaultPIN(f.db, "goodhash", "salt", 4); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "user", Content: "waiting-plaintext"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSessionVaulted(f.db, f.session, true); err != nil { // MoveIn without key
		t.Fatal(err)
	}
	h := VaultHandlers{DB: f.db, Gate: NewVaultGate()}

	w := vaultTextPost(h.Unlock, "pin_hash=goodhash&enc_key_hash="+hexKey(testVaultKey), nil, nil)
	if len(w.Result().Cookies()) == 0 {
		t.Fatalf("unlock with the right key: %d %s", w.Code, w.Body)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM messages WHERE content LIKE '%waiting-plaintext%'`); n != 0 {
		t.Fatal("unlock left vaulted text in plaintext")
	}

	foreign := bytes.Repeat([]byte{0x24}, vaultEncKeySize)
	w = vaultTextPost(h.Unlock, "pin_hash=goodhash&enc_key_hash="+hexKey(foreign), nil, nil)
	if len(w.Result().Cookies()) != 0 || !strings.Contains(w.Body.String(), "does not open the vault content") {
		t.Fatalf("foreign key was granted: %d %s", w.Code, w.Body)
	}
	if m, err := db.ListMessages(f.db, testVaultKey, f.session); err != nil || m[len(m)-1].Content != "waiting-plaintext" {
		t.Fatalf("text after refused unlock: %+v, %v", m, err)
	}
}

// MoveOut of a chat decrypts its text with the flag flip, or refuses
// and changes nothing.
func TestMoveOutChatDecryptsOrRefuses(t *testing.T) {
	f := newFixture(t)
	if err := db.SetVaultPIN(f.db, "goodhash", "salt", 4); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSessionVaulted(f.db, f.session, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateMessage(f.db, testVaultKey, db.ChatMessage{SessionID: f.session, Role: "user", Content: "sealed-line"}); err != nil {
		t.Fatal(err)
	}
	h := VaultHandlers{DB: f.db, Gate: NewVaultGate()}
	params := map[string]string{"kind": "chats", "id": fmt.Sprint(f.session)}

	w := vaultTextPost(h.MoveOut, "pin_hash=goodhash", params, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("MoveOut without key: %d %s", w.Code, w.Body)
	}
	if s, _ := db.GetSession(f.db, nil, f.session); !s.IsVaulted {
		t.Fatal("refused MoveOut still took the chat out of the vault")
	}

	w = vaultTextPost(h.MoveOut, "pin_hash=goodhash&enc_key_hash="+hexKey(testVaultKey), params, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("MoveOut with key: %d %s", w.Code, w.Body)
	}
	if m, err := db.ListMessages(f.db, nil, f.session); err != nil || m[len(m)-1].Content != "sealed-line" {
		t.Fatalf("moved-out chat unreadable without key: %+v, %v", m, err)
	}
}

// MoveIn by a browser holding the key seals the chat immediately.
func TestMoveInChatWithKeySealsText(t *testing.T) {
	f := newFixture(t)
	if _, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "user", Content: "about-to-hide"}); err != nil {
		t.Fatal(err)
	}
	gate := NewVaultGate()
	h := VaultHandlers{DB: f.db, Gate: gate}
	vaultTextPost(h.MoveIn, "", map[string]string{"kind": "chats", "id": fmt.Sprint(f.session)}, unlockedCookieWithKey(t, gate, testVaultKey))
	if n := f.count(t, `SELECT COUNT(*) FROM messages WHERE content LIKE '%about-to-hide%'`); n != 0 {
		t.Fatal("MoveIn with key left the chat text in plaintext")
	}
}

// User text that looks like the old in-band ciphertext marker renders
// as typed in a normal chat, with no vault involved.
func TestMarkerLookalikeMessageShowsInNormalChat(t *testing.T) {
	f := newFixture(t)
	if _, err := db.CreateMessage(f.db, nil, db.ChatMessage{SessionID: f.session, Role: "user", Content: "aivenc1:bonjour"}); err != nil {
		t.Fatal(err)
	}
	h := ChatHandlers{DB: f.db, Gate: NewVaultGate()}
	w := get(h.Show, "/chat", map[string]string{"id": fmt.Sprint(f.session)}, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "aivenc1:bonjour") {
		t.Fatalf("normal chat with lookalike text: %d", w.Code)
	}
}

// A browser unlocked without a key gets the unlock pad, not ciphertext
// or an error page, and cannot post into the vaulted chat.
func TestVaultedChatWithoutKeyAsksForUnlock(t *testing.T) {
	f := newFixture(t)
	if err := db.SetSessionVaulted(f.db, f.session, true); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateMessage(f.db, testVaultKey, db.ChatMessage{SessionID: f.session, Role: "user", Content: "sealed-line"}); err != nil {
		t.Fatal(err)
	}
	gate := NewVaultGate()
	h := ChatHandlers{DB: f.db, Gate: gate}
	keyless := unlockedCookie(t, gate)
	params := map[string]string{"id": fmt.Sprint(f.session)}

	w := get(h.ShowVault, "/x", params, keyless)
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "sealed-line") {
		t.Fatalf("keyless show: %d", w.Code)
	}
	before := f.count(t, `SELECT COUNT(*) FROM messages WHERE session_id = ?`, f.session)
	w = vaultTextPost(h.PostMessage, "content=hello", params, keyless)
	if w.Code != http.StatusForbidden {
		t.Fatalf("keyless post: %d %s", w.Code, w.Body)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM messages WHERE session_id = ?`, f.session); n != before {
		t.Fatalf("keyless post wrote a message (%d rows)", n)
	}
	w = get(h.ShowVault, "/x", params, unlockedCookieWithKey(t, gate, testVaultKey))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "sealed-line") {
		t.Fatalf("show with key: %d", w.Code)
	}
}
