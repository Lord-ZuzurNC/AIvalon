package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

// A plain (non-htmx) POST /vault/unlock renders the list in the same
// response, before the browser holds the new cookie: sealed chat titles
// must open with the key just verified, not show up blank.
func TestPlainUnlockListShowsSealedSessionTitle(t *testing.T) {
	f := newFixture(t)
	if err := db.SetVaultPIN(f.db, "goodhash", "salt", 4); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSessionVaulted(f.db, f.session, true); err != nil {
		t.Fatal(err)
	}
	if err := db.SealVaultedText(f.db, testVaultKey); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT COUNT(*) FROM sessions WHERE typeof(title) = 'blob'`); n != 1 {
		t.Fatalf("title not sealed before unlock: %d", n)
	}
	h := VaultHandlers{DB: f.db, Gate: NewVaultGate()}

	w := vaultTextPost(h.Unlock, "pin_hash=goodhash&enc_key_hash="+hexKey(testVaultKey), nil, nil)
	if w.Code != http.StatusOK || len(w.Result().Cookies()) == 0 {
		t.Fatalf("unlock: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), "The Quest") {
		t.Fatal("vault list after plain unlock is missing the sealed session title")
	}
}
