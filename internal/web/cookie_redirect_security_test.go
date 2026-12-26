package web

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestLocalRedirectPath(t *testing.T) {
	for raw, want := range map[string]string{
		"":                           "/",
		"/chat/12?test=1":            "/chat/12?test=1",
		"/settings?tab=profiles&x=y": "/settings?tab=profiles&x=y",
		"/caf%C3%A9?q=a%20b":         "/caf%C3%A9?q=a%20b",
		"//evil.com":                 "/",
		"///evil.com":                "/",
		"/\\evil.com":                "/",
		"\\\\evil.com":               "/",
		"/\t/evil.com":               "/",
		"/\n/evil.com":               "/",
		"/%2F/evil.com":              "/",
		"/%5Cevil.com":               "/",
		"https://evil.com/x":         "/",
		"javascript:alert(1)":        "/",
		"evil.com":                   "/",
		"/x@evil.com":                "/x@evil.com",
	} {
		if got := localRedirectPath(raw); got != want {
			t.Errorf("localRedirectPath(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestLanguageUpdateRedirectAndCookie(t *testing.T) {
	h := SettingsHandlers{DB: newFixture(t).db}
	post := func(redirect string, https bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/settings/language",
			strings.NewReader(url.Values{"lang": {"en"}, "redirect": {redirect}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if https {
			r.TLS = &tls.ConnectionState{}
		}
		w := httptest.NewRecorder()
		h.LanguageUpdate(w, r)
		return w
	}
	if got := post("/\\evil.com", false).Header().Get("Location"); got != "/" {
		t.Errorf("backslash redirect went to %q", got)
	}
	if got := post("/chat/3?x=1", false).Header().Get("Location"); got != "/chat/3?x=1" {
		t.Errorf("local redirect with query went to %q", got)
	}
	for _, https := range []bool{false, true} {
		c := post("/", https).Result().Cookies()[0]
		if c.Name != LanguageCookie || c.Secure != https || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
			t.Errorf("https=%v: language cookie %+v", https, c)
		}
	}
}

func TestVaultGrantUnlockTransport(t *testing.T) {
	for _, tt := range []struct {
		name, remote, proto string
		tls, ok, secure     bool
	}{
		{"loopback v4 http", "127.0.0.1:5000", "", false, true, false},
		{"loopback v6 http", "[::1]:5000", "", false, true, false},
		{"lan http", "192.168.1.20:5000", "", false, false, false},
		{"lan tls", "192.168.1.20:5000", "", true, true, true},
		{"lan http forged proto", "192.168.1.20:5000", "https", false, false, false},
		{"loopback http forged proto", "127.0.0.1:5000", "https", false, true, false},
		{"garbage remote", "nope", "", false, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gate := NewVaultGate()
			r := httptest.NewRequest(http.MethodPost, "/vault/unlock", nil)
			r.RemoteAddr = tt.remote
			r.Header.Set("X-Forwarded-Proto", tt.proto)
			if tt.tls {
				r.TLS = &tls.ConnectionState{}
			}
			w := httptest.NewRecorder()
			err := gate.grantUnlock(w, r, nil)
			cookies := w.Result().Cookies()
			if !tt.ok {
				if err != errVaultInsecureTransport || len(cookies) != 0 || len(gate.tokens) != 0 {
					t.Fatalf("err %v, cookies %v, tokens %d", err, cookies, len(gate.tokens))
				}
				return
			}
			if err != nil || len(cookies) != 1 || cookies[0].Secure != tt.secure || !cookies[0].HttpOnly {
				t.Fatalf("err %v, cookies %+v", err, cookies)
			}
			check := httptest.NewRequest(http.MethodGet, "/vault", nil)
			check.AddCookie(cookies[0])
			if !gate.Unlocked(check) {
				t.Fatal("granted cookie does not unlock")
			}
			r.AddCookie(cookies[0])
			w = httptest.NewRecorder()
			gate.revokeUnlock(w, r)
			if c := w.Result().Cookies()[0]; c.MaxAge >= 0 || c.Secure != tt.secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				t.Fatalf("revoke cookie %+v", c)
			}
			if gate.Unlocked(check) {
				t.Fatal("revoked token still unlocks")
			}
			// Reset's revocation clears the cookie with the same attributes.
			w = httptest.NewRecorder()
			gate.revokeAllUnlocks(w, r)
			if c := w.Result().Cookies()[0]; c.MaxAge >= 0 || c.Secure != tt.secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				t.Fatalf("reset revoke cookie %+v", c)
			}
		})
	}
}

func TestVaultUnlockRefusedOverLANHTTP(t *testing.T) {
	f := newFixture(t)
	gate := NewVaultGate()
	h := VaultHandlers{DB: f.db, Gate: gate}
	post := func(handler http.HandlerFunc, path, body, remote string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.RemoteAddr = remote
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Forwarded-Proto", "https") // forged: must not count as TLS
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	const lan = "192.168.1.20:5000"

	w := post(h.Setup, "/vault/setup", "digits=4&salt=salt&pin_hash=hash&confirm_hash=hash", lan)
	if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
		t.Fatalf("setup over LAN HTTP: %d, cookies %v", w.Code, w.Result().Cookies())
	}
	if _, err := db.GetVaultPIN(f.db); err != db.ErrVaultNotConfigured {
		t.Fatalf("refused setup persisted a PIN: err %v", err)
	}

	seedTestVault(t, f.db)
	right := "enc_key_hash=" + hexKey(testVaultKey)
	gate.failedAttempts = 2
	for _, pin := range []string{right, "enc_key_hash=" + hexKey(make([]byte, vaultEncKeySize))} {
		w = post(h.Unlock, "/vault/unlock", pin, lan)
		if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Fatalf("unlock(%s) over LAN HTTP: %d, cookies %v", pin, w.Code, w.Result().Cookies())
		}
		if gate.failedAttempts != 2 || len(gate.tokens) != 0 {
			t.Fatalf("unlock(%s) refused but changed state: failures %d, tokens %d", pin, gate.failedAttempts, len(gate.tokens))
		}
	}
	if got, _ := db.GetVaultPIN(f.db); got.PINHash != vaultVerifier(testVaultKey) {
		t.Fatalf("stored secret changed: %+v", got)
	}

	// Loopback plain HTTP keeps working.
	w = post(h.Unlock, "/vault/unlock", right, "127.0.0.1:5000")
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Secure || gate.failedAttempts != 0 {
		t.Fatalf("loopback unlock: %d, cookies %v, failures %d", w.Code, c, gate.failedAttempts)
	}
}
