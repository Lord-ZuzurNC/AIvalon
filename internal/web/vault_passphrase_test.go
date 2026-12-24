package web

import (
	"bytes"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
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
)

const testVaultSalt = "pbkdf2-sha256$600000$00112233445566778899aabbccddeeff"

// deriveVaultKeys is the Go twin of vault.templ's aivalonVaultKeys (the
// server itself never sees a passphrase). passphrase must be NFC.
func deriveVaultKeys(t *testing.T, passphrase, salt string) (verifier string, encKey []byte) {
	t.Helper()
	iterations, ok := vaultKDFIterationsOf(salt)
	if !ok {
		t.Fatalf("not a passphrase salt: %q", salt)
	}
	master, err := pbkdf2.Key(sha256.New, passphrase, []byte(salt), iterations, vaultEncKeySize)
	if err != nil {
		t.Fatal(err)
	}
	m := hmac.New(sha256.New, master)
	m.Write([]byte("aivalon-vault-enc"))
	encKey = m.Sum(nil)
	return vaultVerifier(encKey), encKey
}

// testSetupForm is a WebCrypto-shaped setup body: the key is encPair
// repeated, and confirm_hash is the verifier of confirmPair's key.
func testSetupForm(encPair, confirmPair string) string {
	enc, _ := hex.DecodeString(strings.Repeat(encPair, 32))
	confirm, _ := hex.DecodeString(strings.Repeat(confirmPair, 32))
	return url.Values{"salt": {testVaultSalt}, "pin_hash": {vaultVerifier(enc)},
		"confirm_hash": {vaultVerifier(confirm)}, "enc_key_hash": {hex.EncodeToString(enc)}}.Encode()
}

func postVaultForm(h http.HandlerFunc, form url.Values, cookie *http.Cookie, pathValues map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(form.Encode()))
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range pathValues {
		r.SetPathValue(k, v)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// Pinned so a change to the derivation (which would orphan every
// passphrase vault's files) fails loudly. The same key comes out of
// scripts/vault_decrypt.py and the WebCrypto code in vault.templ.
func TestDeriveVaultKeysVector(t *testing.T) {
	verifier, enc := deriveVaultKeys(t, "correct horse battery staple é", testVaultSalt)
	if verifier != testVaultVerifierVector || hex.EncodeToString(enc) != testVaultEncVector {
		t.Fatalf("derivation changed: verifier=%s enc=%x", verifier, enc)
	}
	if verifier == hex.EncodeToString(enc) {
		t.Fatal("the stored verifier must not double as the encryption key")
	}
	for _, bad := range []string{
		"00112233445566778899aabbccddeeff",                    // legacy PIN salt
		"pbkdf2-sha256$1000$00112233445566778899aabbccddeeff", // too cheap
		"pbkdf2-sha256$999999999$00112233445566778899aabbccddeeff",
		"pbkdf2-sha256$600000$0011",
		"pbkdf2-sha256$600000$zz112233445566778899aabbccddeeff",
	} {
		if vaultUsesPassphrase(bad) {
			t.Errorf("accepted salt %q", bad)
		}
	}
	if salt, err := newVaultSalt(); err != nil || !vaultUsesPassphrase(salt) {
		t.Fatalf("newVaultSalt() = %q, %v", salt, err)
	}
}

const (
	testVaultVerifierVector = "30110ffc3cacfc1e26bb4da4d8470e3e114100a80698b4685e4974d27050eafd"
	testVaultEncVector      = "e3e948a93db4e0a6434916f228e6aac126c1cd40c387de356e3975d72747e699"
)

func TestVaultSecureRequest(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1:1": true, "[::1]:1": true, "192.168.1.20:1": false, "garbage": false} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = addr
		if got := vaultSecureRequest(r); got != want {
			t.Errorf("%s: got %v", addr, got)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "https://example.com/", nil) // sets r.TLS
	r.RemoteAddr = "192.168.1.20:1"
	if !vaultSecureRequest(r) {
		t.Error("HTTPS from the LAN should count as secure")
	}
}

// TestPassphraseVaultLifecycle walks a new vault through setup, a
// deposit while locked, unlock, unhide and reset, checking that every
// step refuses a missing or wrong key before writing anything.
func TestPassphraseVaultLifecycle(t *testing.T) {
	f := newFixture(t)
	t.Chdir(t.TempDir())
	gate := NewVaultGate()
	vh := VaultHandlers{DB: f.db, Gate: gate}

	lan := httptest.NewRequest(http.MethodGet, "/vault", nil)
	lanPage := httptest.NewRecorder()
	vh.Show(lanPage, lan)
	if !strings.Contains(lanPage.Body.String(), `role="alert">For your passphrase`) {
		t.Fatal("plain-HTTP LAN setup page should explain the secure-context requirement")
	}
	page := postVaultForm(vh.Show, nil, nil, nil).Body.String()
	if !strings.Contains(page, `value="pbkdf2-sha256$600000$`) || !strings.Contains(page, `minlength="12"`) || strings.Contains(page, "pin-pad-grid") || strings.Contains(page, `role="alert"`) {
		t.Fatal("loopback setup page should offer a passphrase with a PBKDF2 salt")
	}

	const passphrase = "a long vault passphrase"
	salt, err := newVaultSalt()
	if err != nil {
		t.Fatal(err)
	}
	verifier, encKey := deriveVaultKeys(t, passphrase, salt)
	otherVerifier, otherKey := deriveVaultKeys(t, "another passphrase", salt)
	setup := url.Values{"salt": {salt}, "pin_hash": {verifier}, "confirm_hash": {verifier}, "enc_key_hash": {hex.EncodeToString(encKey)}}
	with := func(base url.Values, kv ...string) url.Values {
		v := url.Values{}
		for k, vals := range base {
			v[k] = vals
		}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	refused := []url.Values{
		with(setup, "salt", "00112233445566778899aabbccddeeff"),                                        // legacy PIN vault
		with(setup, "confirm_hash", otherVerifier),                                                     // confirmation mismatch
		with(setup, "enc_key_hash", ""),                                                                // no key
		with(setup, "enc_key_hash", hex.EncodeToString(otherKey)),                                      // key not bound to verifier
		{"salt": {salt}, "pin_hash_passphrase": {passphrase}, "confirm_hash_passphrase": {passphrase}}, // cleartext
	}
	for i, form := range refused {
		if w := postVaultForm(vh.Setup, form, nil, nil); len(w.Result().Cookies()) != 0 {
			t.Fatalf("setup %d accepted", i)
		}
		if _, err := db.GetVaultPIN(f.db); err != db.ErrVaultNotConfigured {
			t.Fatalf("setup %d wrote the vault: %v", i, err)
		}
	}
	lanSetup := httptest.NewRequest(http.MethodPost, "/vault/setup", strings.NewReader(setup.Encode()))
	lanSetup.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	lanW := httptest.NewRecorder()
	vh.Setup(lanW, lanSetup)
	if lanW.Code != http.StatusForbidden || len(lanW.Result().Cookies()) != 0 || !strings.Contains(lanW.Body.String(), `role="alert">For your passphrase`) {
		t.Fatal("setup over plain-HTTP LAN accepted or unexplained")
	}
	if _, err := db.GetVaultPIN(f.db); err != db.ErrVaultNotConfigured {
		t.Fatalf("LAN setup wrote the vault: %v", err)
	}

	w := postVaultForm(vh.Setup, setup, nil, nil)
	if len(w.Result().Cookies()) != 1 {
		t.Fatalf("setup did not unlock: %d %s", w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()[0]
	if got, ok := gate.EncKey(withCookie(cookie)); !ok || !bytes.Equal(got, encKey) {
		t.Fatal("setup should hold the new vault's encryption key")
	}
	stored, err := db.GetVaultPIN(f.db)
	if err != nil || stored.PINHash != verifier || stored.PINSalt != salt {
		t.Fatalf("stored vault = %+v, %v", stored, err)
	}
	if body := get(vh.Show, "/vault", nil, nil).Body.String(); strings.Contains(body, "pin-pad-grid") || !strings.Contains(body, `autocomplete="current-password"`) {
		t.Fatal("unlock page should ask for the passphrase, not a PIN pad")
	}

	// Deposit while locked: allowed, image stays plaintext until unlock.
	vh.Lock(httptest.NewRecorder(), withCookie(cookie))
	bookID, err := db.CreateLorebook(f.db, db.Lorebook{Name: "Hidden realm"})
	if err != nil {
		t.Fatal(err)
	}
	plainPath := mustUploadLorebookImage(t, WorldHandlers{DB: f.db, Gate: gate}, bookID)
	ids := map[string]string{"kind": "worlds", "id": strconv.FormatInt(bookID, 10)}
	postVaultForm(vh.MoveIn, nil, nil, ids)
	if book, _ := db.GetLorebook(f.db, bookID); !book.IsVaulted || book.ImagePath != plainPath {
		t.Fatalf("locked deposit: %+v", book)
	}

	// Unlock: the stored verifier alone, a wrong key or a cleartext
	// passphrase must not unlock, nor encrypt the deposited image.
	for i, form := range []url.Values{
		{"pin_hash": {verifier}},
		{"pin_hash": {verifier}, "enc_key_hash": {hex.EncodeToString(otherKey)}},
		{"pin_hash_passphrase": {passphrase}},
	} {
		if w := postVaultForm(vh.Unlock, form, nil, nil); len(w.Result().Cookies()) != 0 {
			t.Fatalf("unlock %d accepted", i)
		}
	}
	if book, _ := db.GetLorebook(f.db, bookID); book.ImagePath != plainPath {
		t.Fatalf("refused unlock touched the image: %q", book.ImagePath)
	}
	gate.recordSuccess() // reset the lockout the refusals above counted
	good := url.Values{"pin_hash": {verifier}, "enc_key_hash": {hex.EncodeToString(encKey)}}
	w = postVaultForm(vh.Unlock, good, nil, nil)
	if len(w.Result().Cookies()) != 1 {
		t.Fatalf("passphrase unlock failed: %d", w.Code)
	}
	cookie = w.Result().Cookies()[0]
	book, _ := db.GetLorebook(f.db, bookID)
	if !strings.HasPrefix(stripQuery(book.ImagePath), "uploads/vault/") {
		t.Fatalf("unlock should have encrypted the deposited image, got %q", book.ImagePath)
	}
	raw, err := os.ReadFile(filepath.Join("web", "static", stripQuery(book.ImagePath)))
	if err != nil {
		t.Fatal(err)
	}
	wantPNG, _ := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if got, err := decryptVaultBytes(encKey, raw); err != nil || !bytes.Equal(got, wantPNG) {
		t.Fatalf("vault file does not decrypt with the passphrase key: %v", err)
	}
	served := get(vh.Image, "/x", map[string]string{"path": strings.TrimPrefix(stripQuery(book.ImagePath), "uploads/vault/")}, cookie)
	if served.Code != http.StatusOK || !bytes.Equal(served.Body.Bytes(), wantPNG) {
		t.Fatalf("vault image route: %d", served.Code)
	}

	// Unhide with a wrong key: refused, nothing moves.
	postVaultForm(vh.MoveOut, url.Values{"pin_hash": {verifier}, "enc_key_hash": {hex.EncodeToString(otherKey)}}, cookie, ids)
	if after, _ := db.GetLorebook(f.db, bookID); !after.IsVaulted || after.ImagePath != book.ImagePath {
		t.Fatalf("wrong-key unhide changed the lorebook: %+v", after)
	}
	gate.recordSuccess()
	postVaultForm(vh.MoveOut, good, cookie, ids)
	book, _ = db.GetLorebook(f.db, bookID)
	if book.IsVaulted || strings.HasPrefix(stripQuery(book.ImagePath), "uploads/vault/") {
		t.Fatalf("unhide: %+v", book)
	}
	if got, err := os.ReadFile(filepath.Join("web", "static", stripQuery(book.ImagePath))); err != nil || !bytes.Equal(got, wantPNG) {
		t.Fatalf("unhidden image lost: %v", err)
	}

	// Reset: the verifier alone is not enough, the key is.
	postVaultForm(vh.Reset, url.Values{"pin_hash": {verifier}}, cookie, nil)
	if _, err := db.GetVaultPIN(f.db); err != nil {
		t.Fatalf("reset without the key deleted the vault: %v", err)
	}
	gate.recordSuccess()
	postVaultForm(vh.Reset, good, cookie, nil)
	if _, err := db.GetVaultPIN(f.db); err != db.ErrVaultNotConfigured {
		t.Fatalf("reset with the key kept the vault: %v", err)
	}
}

func withCookie(c *http.Cookie) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(c)
	return r
}
