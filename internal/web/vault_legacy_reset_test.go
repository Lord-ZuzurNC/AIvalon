package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

const loopback = "127.0.0.1:4141"

// seedLegacyPINVault stores a row exactly as the retired PIN setup did.
func seedLegacyPINVault(t *testing.T, f fixture) db.VaultPIN {
	t.Helper()
	v := db.VaultPIN{PINHash: strings.Repeat("ab", 32), PINSalt: strings.Repeat("0f", 16), Digits: 6}
	if err := db.SetVaultPIN(f.db, v.PINHash, v.PINSalt, v.Digits); err != nil {
		t.Fatal(err)
	}
	return v
}

func vaultGet(vh VaultHandlers) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/vault", nil)
	r.RemoteAddr = loopback
	w := httptest.NewRecorder()
	vh.Show(w, r)
	return w
}

func legacyPost(path, pinHash string) *http.Request {
	body := url.Values{"pin_hash": {pinHash}, "enc_key_hash": {strings.Repeat("cd", 32)}}.Encode()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.RemoteAddr = loopback
	return r
}

// hasVaultMsg reports whether body shows key's message as rendered.
func hasVaultMsg(body, key string) bool {
	return strings.Contains(body, html.EscapeString(i18n.T(context.Background(), key)))
}

// A locked direct URL never resets an old or unknown vault; it points to
// /vault, which owns that decision.
func TestLockedDirectURLWithoutPassphraseSaltLinksToVault(t *testing.T) {
	for _, c := range []struct {
		name string
		seed func(*testing.T, fixture)
	}{
		{"legacy PIN", func(t *testing.T, f fixture) { seedLegacyPINVault(t, f) }},
		{"unknown format", func(t *testing.T, f fixture) {
			if err := db.SetVaultPIN(f.db, "goodhash", "salt", 4); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.seed(t, f)
			if err := db.SetCharacterCardVaulted(f.db, f.cardA, true); err != nil {
				t.Fatal(err)
			}
			ch := CharacterHandlers{DB: f.db, Gate: NewVaultGate()}
			vals := map[string]string{"id": fmt.Sprint(f.cardA)}
			w := get(ch.EditForm, "/x", vals, nil)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `<a href="/vault">`) {
				t.Fatalf("status %d, want 403 with a /vault link:\n%s", w.Code, w.Body.String())
			}
			r := httptest.NewRequest("GET", "/x", nil)
			r.Header.Set("HX-Request", "true")
			r.SetPathValue("id", fmt.Sprint(f.cardA))
			hw := httptest.NewRecorder()
			ch.EditForm(hw, r)
			if hw.Code != http.StatusForbidden || hw.Header().Get("HX-Redirect") != "/vault" {
				t.Fatalf("htmx: status %d, HX-Redirect %q", hw.Code, hw.Header().Get("HX-Redirect"))
			}
			if !vaultRowExists(t, f) || f.count(t, `SELECT COUNT(*) FROM character_cards WHERE id = ?`, f.cardA) != 1 {
				t.Fatal("direct URL deleted vault data")
			}
		})
	}
}

func vaultRowExists(t *testing.T, f fixture) bool {
	return f.count(t, `SELECT COUNT(*) FROM vault`) == 1
}

func TestVaultIsLegacyPIN(t *testing.T) {
	salt, hash := strings.Repeat("0f", 16), strings.Repeat("ab", 32)
	passphrase, err := newVaultSalt()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		v    db.VaultPIN
		want bool
	}{
		{db.VaultPIN{PINHash: hash, PINSalt: salt, Digits: 4}, true},
		{db.VaultPIN{PINHash: hash, PINSalt: salt, Digits: 8}, true},
		{db.VaultPIN{PINHash: hash, PINSalt: salt, Digits: 5}, false},
		{db.VaultPIN{PINHash: hash, PINSalt: salt, Digits: 0}, false},
		{db.VaultPIN{PINHash: hash, PINSalt: strings.ToUpper(salt), Digits: 4}, false},
		{db.VaultPIN{PINHash: hash, PINSalt: salt + "00", Digits: 4}, false},
		{db.VaultPIN{PINHash: hash[:62], PINSalt: salt, Digits: 4}, false},
		{db.VaultPIN{PINHash: "goodhash", PINSalt: "salt", Digits: 4}, false},
		{db.VaultPIN{PINHash: hash, PINSalt: passphrase, Digits: 4}, false},
	} {
		if got := vaultIsLegacyPIN(c.v); got != c.want {
			t.Errorf("vaultIsLegacyPIN(%+v) = %v, want %v", c.v, got, c.want)
		}
	}
}

// A recognized PIN vault is reset on first read: hidden items go, visible
// ones stay, every unlock token is dropped, and setup follows.
func TestLegacyPINVaultResetsToPassphraseSetup(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	seedLegacyPINVault(t, f)
	db.SetCharacterCardVaulted(f.db, f.unusedCard, true)
	db.SetLorebookVaulted(f.db, f.unusedBook, true)
	db.SetSessionVaulted(f.db, f.session, true)
	gate := NewVaultGate()
	cookie := unlockedCookieWithKey(t, gate, make([]byte, vaultEncKeySize))

	w := vaultGet(VaultHandlers{DB: f.db, Gate: gate})
	if w.Code != http.StatusOK || !hasVaultMsg(w.Body.String(), "vault.legacy_pin_reset") {
		t.Fatalf("GET /vault: %d, want setup page with the reset notice\n%s", w.Code, w.Body.String())
	}
	if vaultRowExists(t, f) {
		t.Fatal("legacy secret must be gone")
	}
	if n := f.count(t, `SELECT COUNT(*) FROM character_cards WHERE id = ?`, f.unusedCard) +
		f.count(t, `SELECT COUNT(*) FROM lorebooks WHERE id = ?`, f.unusedBook) +
		f.count(t, `SELECT COUNT(*) FROM sessions WHERE id = ?`, f.session); n != 0 {
		t.Fatalf("%d vaulted rows survived the reset", n)
	}
	if f.count(t, `SELECT COUNT(*) FROM character_cards WHERE id IN (?, ?)`, f.cardA, f.cardB) != 2 ||
		f.count(t, `SELECT COUNT(*) FROM lorebooks WHERE id = ?`, f.lorebook) != 1 {
		t.Fatal("items outside the vault must survive")
	}
	r := httptest.NewRequest("GET", "/vault", nil)
	r.AddCookie(cookie)
	if gate.Unlocked(r) {
		t.Fatal("reset must revoke every unlock token")
	}
}

// The old PIN hash is never accepted: posting it resets instead of unlocking.
func TestLegacyPINIsNeverAccepted(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	legacy := seedLegacyPINVault(t, f)
	vh := VaultHandlers{DB: f.db, Gate: NewVaultGate()}
	w := httptest.NewRecorder()
	vh.Unlock(w, legacyPost("/vault/unlock", legacy.PINHash))
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("a PIN unlock must never grant a cookie")
	}
	if w.Code != http.StatusConflict || !hasVaultMsg(w.Body.String(), "vault.legacy_pin_reset") {
		t.Fatalf("got %d, want 409 with the reset notice", w.Code)
	}
	if vaultRowExists(t, f) {
		t.Fatal("legacy secret must be gone")
	}
}

// An unknown format is never opened and never deleted, whatever the route.
func TestUnknownVaultFormatIsLeftAlone(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	if err := db.SetVaultPIN(f.db, "goodhash", "salt", 4); err != nil {
		t.Fatal(err)
	}
	db.SetSessionVaulted(f.db, f.session, true)
	vh := VaultHandlers{DB: f.db, Gate: NewVaultGate()}

	if w := vaultGet(vh); w.Code != http.StatusConflict || !hasVaultMsg(w.Body.String(), "vault.unsupported_format") {
		t.Fatalf("GET /vault: %d, want 409 unsupported", w.Code)
	}
	for _, path := range []string{"/vault/unlock", "/vault/reset", "/vault/chats/1/out"} {
		r := legacyPost(path, "goodhash")
		r.SetPathValue("kind", "chats")
		r.SetPathValue("id", "1")
		w := httptest.NewRecorder()
		switch path {
		case "/vault/unlock":
			vh.Unlock(w, r)
		case "/vault/reset":
			vh.Reset(w, r)
		default:
			vh.MoveOut(w, r)
		}
		if w.Code != http.StatusConflict || len(w.Result().Cookies()) != 0 {
			t.Fatalf("%s: got %d (cookies %d), want 409 and no cookie", path, w.Code, len(w.Result().Cookies()))
		}
	}
	if !vaultRowExists(t, f) || f.count(t, `SELECT COUNT(*) FROM sessions WHERE id = ? AND is_vaulted = 1`, f.session) != 1 {
		t.Fatal("unknown format: secret and vaulted session must stay")
	}
}

func TestPassphraseVaultIsNeverAutoReset(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	newPassphraseVault(t, f)
	db.SetSessionVaulted(f.db, f.session, true)
	if w := vaultGet(VaultHandlers{DB: f.db, Gate: NewVaultGate()}); w.Code != http.StatusOK {
		t.Fatalf("GET /vault: %d", w.Code)
	}
	if !vaultRowExists(t, f) || f.count(t, `SELECT COUNT(*) FROM sessions WHERE id = ?`, f.session) != 1 {
		t.Fatal("passphrase vault must be untouched")
	}
}

// Resetting would cascade into a visible chat using a vaulted character:
// nothing is deleted and the PIN vault stays closed.
func TestLegacyResetBlockedByVisibleChat(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	seedLegacyPINVault(t, f)
	db.SetCharacterCardVaulted(f.db, f.cardA, true)
	if shared, err := db.VaultSharedWithVisibleSessions(f.db); err != nil || !shared {
		t.Fatalf("VaultSharedWithVisibleSessions = %v, %v", shared, err)
	}
	if w := vaultGet(VaultHandlers{DB: f.db, Gate: NewVaultGate()}); w.Code != http.StatusConflict || !hasVaultMsg(w.Body.String(), "vault.legacy_reset_blocked") {
		t.Fatalf("GET /vault: %d, want 409 blocked", w.Code)
	}
	if !vaultRowExists(t, f) || f.count(t, `SELECT COUNT(*) FROM character_cards WHERE id = ?`, f.cardA) != 1 ||
		f.count(t, `SELECT COUNT(*) FROM sessions WHERE id = ?`, f.session) != 1 {
		t.Fatal("blocked reset must delete nothing")
	}
	db.SetCharacterCardVaulted(f.db, f.cardA, false)
	db.SetLorebookVaulted(f.db, f.lorebook, true)
	if shared, _ := db.VaultSharedWithVisibleSessions(f.db); !shared {
		t.Fatal("a vaulted lorebook used by a visible chat must count as shared")
	}
}

// A passphrase vault set up after a reset survives later reads, and the
// row-pinned delete never drops a secret other than the one read.
func TestVaultCreatedAfterLegacyResetIsKept(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	legacy := seedLegacyPINVault(t, f)
	gate := NewVaultGate()
	if _, err := loadVault(f.db, gate); err != errVaultLegacyReset {
		t.Fatalf("first read: %v, want errVaultLegacyReset", err)
	}
	newPassphraseVault(t, f)
	db.SetSessionVaulted(f.db, f.session, true)
	if _, err := loadVault(f.db, gate); err != nil {
		t.Fatalf("second read: %v", err)
	}
	db.SetSessionVaulted(f.db, f.session, false)
	if ok, err := db.DeleteVaultIfEmpty(f.db, legacy); err != nil || ok {
		t.Fatalf("stale legacy row must not delete the new vault: %v, %v", ok, err)
	}
	if !vaultRowExists(t, f) || f.count(t, `SELECT COUNT(*) FROM sessions WHERE id = ?`, f.session) != 1 {
		t.Fatal("new vault and its session must stay")
	}
}
