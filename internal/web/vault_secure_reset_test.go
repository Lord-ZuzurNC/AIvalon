package web

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

// newPassphraseVault configures a passphrase vault and returns its key.
func newPassphraseVault(t *testing.T, f fixture) []byte {
	t.Helper()
	salt, err := newVaultSalt()
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, vaultEncKeySize)
	rand.Read(key)
	if err := db.SetVaultPIN(f.db, vaultVerifier(key), salt, 0); err != nil {
		t.Fatal(err)
	}
	return key
}

func vaultKeyPost(path, addr string, key []byte, cookie *http.Cookie) *http.Request {
	body := url.Values{"enc_key_hash": {hex.EncodeToString(key)}}.Encode()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = addr
	if cookie != nil {
		r.AddCookie(cookie)
	}
	return r
}

// A passphrase vault's key must not be accepted over plain LAN HTTP by
// Unlock, Reset or MoveOut, even when correct, and such attempts must
// not feed the lockout counter.
func TestVaultPassphraseActionsRequireSecureRequest(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	gate := NewVaultGate()
	key := newPassphraseVault(t, f)
	if err := db.SetSessionVaulted(f.db, f.session, true); err != nil {
		t.Fatal(err)
	}
	vh := VaultHandlers{DB: f.db, Gate: gate}
	const lan = "192.168.1.20:5000"

	for range vaultLockoutThreshold + 1 {
		w := httptest.NewRecorder()
		vh.Unlock(w, vaultKeyPost("/vault/unlock", lan, key, nil))
		if len(w.Result().Cookies()) != 0 {
			t.Fatal("LAN unlock must not grant a cookie")
		}
	}
	if locked, _ := gate.lockedOut(); locked {
		t.Fatal("insecure attempts must not count as wrong guesses")
	}

	cookie := unlockedCookieWithKey(t, gate, key)
	w := httptest.NewRecorder()
	r := vaultKeyPost("/vault/chats/1/out", lan, key, cookie)
	r.SetPathValue("kind", "chats")
	r.SetPathValue("id", "1")
	vh.MoveOut(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("LAN MoveOut: got %d, want 403", w.Code)
	}
	if s, err := db.GetSession(f.db, key, f.session); err != nil || !s.IsVaulted {
		t.Fatalf("session must stay vaulted after LAN MoveOut: %v", err)
	}

	w = httptest.NewRecorder()
	vh.Reset(w, vaultKeyPost("/vault/reset", lan, key, cookie))
	if w.Code != http.StatusForbidden {
		t.Fatalf("LAN Reset: got %d, want 403", w.Code)
	}
	if _, err := db.GetVaultPIN(f.db); err != nil {
		t.Fatalf("vault secret must survive a LAN reset: %v", err)
	}
	if _, err := db.GetSession(f.db, key, f.session); err != nil {
		t.Fatalf("session must survive a LAN reset: %v", err)
	}

	// The same key over loopback works.
	w = httptest.NewRecorder()
	vh.Unlock(w, vaultKeyPost("/vault/unlock", "127.0.0.1:5000", key, nil))
	if len(w.Result().Cookies()) == 0 {
		t.Fatalf("loopback unlock should grant a cookie: %d %s", w.Code, w.Body.String())
	}
}

// Reset revokes every token, not just the caller's.
func TestVaultResetRevokesAllTokens(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	gate := NewVaultGate()
	key := newPassphraseVault(t, f)
	mine := unlockedCookieWithKey(t, gate, key)
	otherTab := unlockedCookieWithKey(t, gate, key)

	vh := VaultHandlers{DB: f.db, Gate: gate}
	w := httptest.NewRecorder()
	vh.Reset(w, vaultKeyPost("/vault/reset", "127.0.0.1:5000", key, mine))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("reset: got %d %s", w.Code, w.Body.String())
	}
	for name, c := range map[string]*http.Cookie{"caller": mine, "other tab": otherTab} {
		r := httptest.NewRequest("GET", "/vault", nil)
		r.AddCookie(c)
		if gate.Unlocked(r) {
			t.Fatalf("%s token still unlocked after reset", name)
		}
	}
	if _, err := db.GetVaultPIN(f.db); err != db.ErrVaultNotConfigured {
		t.Fatalf("clean reset should drop the secret, got %v", err)
	}
}

// A file that cannot be removed keeps the vault secret.
func TestVaultResetKeepsSecretWhenDeletionFails(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	gate := NewVaultGate()
	key := newPassphraseVault(t, f)
	// A non-empty directory where the image should be: os.Remove fails.
	stuck := filepath.Join("web", "static", "uploads", "stuck.png")
	if err := os.MkdirAll(stuck, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stuck, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateLorebookImagePath(f.db, f.unusedBook, "uploads/stuck.png"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetLorebookVaulted(f.db, f.unusedBook, true); err != nil {
		t.Fatal(err)
	}
	otherTab := unlockedCookieWithKey(t, gate, key)

	vh := VaultHandlers{DB: f.db, Gate: gate}
	w := httptest.NewRecorder()
	vh.Reset(w, vaultKeyPost("/vault/reset", "127.0.0.1:5000", key, nil))
	if w.Code == http.StatusSeeOther {
		t.Fatal("a failed deletion must not report success")
	}
	if want := i18n.T(t.Context(), "vault.reset_incomplete"); !strings.Contains(w.Body.String(), want) || want == "vault.reset_incomplete" {
		t.Fatalf("body %q, want the localized reset_incomplete message", w.Body.String())
	}
	if _, err := db.GetVaultPIN(f.db); err != nil {
		t.Fatalf("vault secret must be kept after a failed deletion: %v", err)
	}
	r := httptest.NewRequest("GET", "/vault", nil)
	r.AddCookie(otherTab)
	if gate.Unlocked(r) {
		t.Fatal("tokens must be revoked even when the reset stops")
	}
}

// Sealed text left anywhere (here non-vaulted rows: a message, a card
// column, a lorebook entry) keeps the secret, for passphrase and PIN vaults.
func TestVaultResetKeepsSecretWhenSealedTextRemains(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"message", `UPDATE messages SET content = X'00'`},
		{"card", `UPDATE character_cards SET author_note = X'00'`},
		{"entry", `UPDATE lorebook_entries SET keys = X'00'`},
	} {
		for _, legacy := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/passphrase", true: "/pin"}[legacy], func(t *testing.T) {
				f := newFixture(t)
				t.Chdir(t.TempDir())
				gate := NewVaultGate()
				var req *http.Request
				if legacy {
					if err := db.SetVaultPIN(f.db, "pin-hash", "pin-salt", 4); err != nil {
						t.Fatal(err)
					}
					req = httptest.NewRequest("POST", "/vault/reset", strings.NewReader("pin_hash=pin-hash"))
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				} else {
					req = vaultKeyPost("/vault/reset", "127.0.0.1:5000", newPassphraseVault(t, f), nil)
				}
				if _, err := db.CreateLorebookEntry(f.db, nil, db.LorebookEntry{LorebookID: f.lorebook, Keys: []string{"k"}, Content: "c"}); err != nil {
					t.Fatal(err)
				}
				if _, err := f.db.Exec(tc.sql); err != nil {
					t.Fatal(err)
				}

				vh := VaultHandlers{DB: f.db, Gate: gate}
				w := httptest.NewRecorder()
				vh.Reset(w, req.WithContext(i18n.WithLang(req.Context(), "fr")))
				// A sealed card outside the vault already fails listing (500).
				if w.Code < 400 {
					t.Fatalf("got %d, want a refusal", w.Code)
				}
				if w.Code == http.StatusConflict && !strings.Contains(w.Body.String(), "Réinitialisation du coffre incomplète") {
					t.Fatalf("French reset should be localized, got %q", w.Body.String())
				}
				if _, err := db.GetVaultPIN(f.db); err != nil {
					t.Fatalf("vault secret must be kept while sealed text remains: %v", err)
				}
			})
		}
	}
}

// Reset after cards and lorebooks were sealed by MoveIn: everything
// hidden is deleted, no ciphertext is left behind, and only then is the
// secret dropped.
func TestVaultResetDeletesSealedLibrary(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	gate := NewVaultGate()
	key := newPassphraseVault(t, f)
	cookie := unlockedCookieWithKey(t, gate, key)
	if _, err := db.CreateLorebookEntry(f.db, nil, db.LorebookEntry{LorebookID: f.lorebook, Keys: []string{"k"}, Content: "secret"}); err != nil {
		t.Fatal(err)
	}
	vh := VaultHandlers{DB: f.db, Gate: gate}
	for kind, id := range map[string]int64{"characters": f.cardA, "worlds": f.lorebook} {
		if w := postVaultForm(vh.MoveIn, nil, cookie, map[string]string{"kind": kind, "id": strconv.FormatInt(id, 10)}); w.Code != http.StatusSeeOther {
			t.Fatalf("MoveIn %s: %d", kind, w.Code)
		}
	}
	count := func(query string, args ...any) int {
		var n int
		if err := f.db.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(`SELECT (SELECT COUNT(*) FROM character_cards WHERE typeof(description) = 'blob') + (SELECT COUNT(*) FROM lorebook_entries WHERE typeof(content) = 'blob')`); n != 2 {
		t.Fatalf("MoveIn with key sealed %d rows, want 2", n)
	}

	w := httptest.NewRecorder()
	vh.Reset(w, vaultKeyPost("/vault/reset", "127.0.0.1:5000", key, nil))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("Reset: %d %s", w.Code, w.Body)
	}
	if _, err := db.GetVaultPIN(f.db); err != db.ErrVaultNotConfigured {
		t.Fatalf("secret should be dropped once nothing sealed remains: %v", err)
	}
	if n := count(`SELECT (SELECT COUNT(*) FROM character_cards WHERE id = ?) + (SELECT COUNT(*) FROM lorebook_entries)`, f.cardA); n != 0 {
		t.Fatal("hidden card or lorebook entries survived the reset")
	}
}
