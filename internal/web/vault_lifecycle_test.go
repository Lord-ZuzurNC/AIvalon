package web

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestVaultLockRevokesTokenServerSide(t *testing.T) {
	f := newFixture(t)
	h := VaultHandlers{DB: f.db, Gate: NewVaultGate()}
	cookie := unlockedCookieWithKey(t, h.Gate, make([]byte, 32))

	r := httptest.NewRequest(http.MethodPost, "/vault/lock", nil)
	r.AddCookie(cookie)
	h.Lock(httptest.NewRecorder(), r)

	// A replayed copy of the old cookie must no longer unlock anything.
	replay := httptest.NewRequest(http.MethodGet, "/", nil)
	replay.AddCookie(cookie)
	if h.Gate.Unlocked(replay) {
		t.Fatal("token still valid after Lock")
	}
	if _, ok := h.Gate.EncKey(replay); ok {
		t.Fatal("enc key still held after Lock")
	}
	if n := len(h.Gate.tokens); n != 0 {
		t.Fatalf("tokens left in memory: %d", n)
	}
}

func TestVaultGrantPurgesExpiredTokens(t *testing.T) {
	g := NewVaultGate()
	g.tokens["old"] = vaultUnlock{expiry: time.Now().Add(-time.Second), encKey: []byte("k")}
	g.tokens["live"] = vaultUnlock{expiry: time.Now().Add(time.Hour)}
	unlockedCookie(t, g)
	if _, ok := g.tokens["old"]; ok {
		t.Fatal("expired token not purged")
	}
	if _, ok := g.tokens["live"]; !ok || len(g.tokens) != 2 {
		t.Fatalf("live token lost or new one missing: %d tokens", len(g.tokens))
	}
}

func postSetup(h VaultHandlers, hash string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/vault/setup",
		strings.NewReader(testSetupForm(hash, hash)))
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.Setup(w, r)
	return w
}

func TestVaultSetupNeverOverwritesPIN(t *testing.T) {
	f := newFixture(t)
	h := VaultHandlers{DB: f.db, Gate: NewVaultGate()}
	if err := db.SetVaultPIN(f.db, "orig", "salt", 4); err != nil {
		t.Fatal(err)
	}
	// Even an unlocked browser can't replace the PIN.
	postSetup(h, "ee", unlockedCookie(t, h.Gate))
	postSetup(h, "ee", nil)
	got, err := db.GetVaultPIN(f.db)
	if err != nil || got.PINHash != "orig" || got.PINSalt != "salt" {
		t.Fatalf("PIN changed: %+v %v", got, err)
	}
	if err := db.SetVaultPIN(f.db, "x", "y", 4); err != db.ErrVaultAlreadyConfigured {
		t.Fatalf("SetVaultPIN on existing row: %v", err)
	}
}

func TestVaultSetupConcurrentOnlyOneWins(t *testing.T) {
	f := newFixture(t)
	h := VaultHandlers{DB: f.db, Gate: NewVaultGate()}
	hashes := []string{"a1", "b2", "c3", "d4", "e5", "f6", "07", "18"}
	granted := make([]bool, len(hashes))
	var wg sync.WaitGroup
	for i, hash := range hashes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			granted[i] = len(postSetup(h, hash, nil).Result().Cookies()) > 0
		}()
	}
	wg.Wait()
	got, err := db.GetVaultPIN(f.db)
	if err != nil {
		t.Fatal(err)
	}
	winners := 0
	for i, ok := range granted {
		if ok {
			winners++
			if key, _ := hex.DecodeString(strings.Repeat(hashes[i], 32)); vaultVerifier(key) != got.PINHash {
				t.Fatalf("unlock granted to %q but stored PIN is %q", hashes[i], got.PINHash)
			}
		}
	}
	if winners != 1 {
		t.Fatalf("%d setups granted an unlock, want 1", winners)
	}
}
