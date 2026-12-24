package web

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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

// Sealed text left anywhere (here a non-vaulted row) keeps the secret.
func TestVaultResetKeepsSecretWhenSealedTextRemains(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	gate := NewVaultGate()
	key := newPassphraseVault(t, f)
	if _, err := f.db.Exec(`UPDATE messages SET content = X'00' WHERE session_id = ?`, f.session); err != nil {
		t.Fatal(err)
	}

	vh := VaultHandlers{DB: f.db, Gate: gate}
	w := httptest.NewRecorder()
	req := vaultKeyPost("/vault/reset", "127.0.0.1:5000", key, nil)
	vh.Reset(w, req.WithContext(i18n.WithLang(req.Context(), "fr")))
	if w.Code != http.StatusConflict {
		t.Fatalf("got %d, want 409", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Réinitialisation du coffre incomplète") {
		t.Fatalf("French reset should be localized, got %q", w.Body.String())
	}
	if _, err := db.GetVaultPIN(f.db); err != nil {
		t.Fatalf("vault secret must be kept while sealed text remains: %v", err)
	}
}
