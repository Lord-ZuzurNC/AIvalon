package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// vaultCookieName is the one HttpOnly cookie proving "this browser
// already typed the PIN". HttpOnly+SameSite=Lax keep it from injected
// script and cross-site requests; Secure follows requestIsHTTPS, and
// grantUnlock refuses to issue it over plain HTTP except on loopback.
const vaultCookieName = "aivalon_vault"

// vaultUnlockTTL is how long a successful unlock holds — short enough
// that walking away from the machine doesn't leave the vault open
// indefinitely, long enough not to be annoying mid-session.
const vaultUnlockTTL = 2 * time.Hour

// vaultLockoutThreshold/vaultLockoutDuration: a 4-digit PIN only has
// 10,000 possible values, so hashing strength doesn't matter much here
// — what actually stops brute-forcing it is this lockout. 5 wrong
// guesses in a row buys 30 seconds before another attempt is even
// checked, which turns "script tries all 10,000 combinations" into a
// multi-hour affair instead of an instant.
const (
	vaultLockoutThreshold = 5
	vaultLockoutDuration  = 30 * time.Second
)

// VaultGate is the shared PIN-check/unlock-token state behind both
// VaultHandlers (the vault's own pages) and ChatHandlers.Show (which
// must refuse a vaulted session's direct URL to a browser that never
// unlocked the vault — hiding it from the session list alone would be
// cosmetic, not real protection). One instance, injected into both
// handler structs from main.go.
type VaultGate struct {
	mu             sync.Mutex
	tokens         map[string]vaultUnlock // unlock token -> expiry + enc key
	failedAttempts int
	lockedUntil    time.Time
}

// vaultUnlock is what an unlock token buys: how long it's good for,
// and (when the unlock form sent one — see vault.templ's
// encHashField) the derived file-encryption key, held in memory only
// for as long as the token lives. Never written to disk — see
// vault_crypto.go.
type vaultUnlock struct {
	expiry time.Time
	encKey []byte
}

func NewVaultGate() *VaultGate {
	return &VaultGate{tokens: make(map[string]vaultUnlock)}
}

// Unlocked reports whether r carries a still-valid unlock cookie.
func (g *VaultGate) Unlocked(r *http.Request) bool {
	c, err := r.Cookie(vaultCookieName)
	if err != nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	u, ok := g.tokens[c.Value]
	return ok && time.Now().Before(u.expiry)
}

// EncKey returns the file-encryption key bound to r's unlock token,
// if any — "any" because a token granted without one (Setup's PIN-
// change path doesn't collect it; see vault.templ) simply has none,
// and callers that need to encrypt/decrypt a vaulted file must treat
// that as "can't right now", not crash.
func (g *VaultGate) EncKey(r *http.Request) ([]byte, bool) {
	c, err := r.Cookie(vaultCookieName)
	if err != nil {
		return nil, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	u, ok := g.tokens[c.Value]
	if !ok || time.Now().After(u.expiry) || len(u.encKey) == 0 {
		return nil, false
	}
	return u.encKey, true
}

// errVaultInsecureTransport: an unlock token sent in clear across a
// LAN would let anyone sniffing it open the vault for vaultUnlockTTL.
var errVaultInsecureTransport = errors.New("vault unlock requires HTTPS or a loopback connection")

// requestIsHTTPS reports whether r reached us over TLS. Only r.TLS
// counts: X-Forwarded-Proto is client-controlled, so trusting it would
// let a plain-HTTP LAN client pass the vault transport check.
func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil
}

// grantUnlock issues a fresh token, stores its expiry (and encKey, if
// the caller has one — "" means none), and sets the cookie on w. Over
// plain HTTP from a non-loopback peer it sets nothing and returns
// errVaultInsecureTransport.
func (g *VaultGate) grantUnlock(w http.ResponseWriter, r *http.Request, encKey []byte) error {
	if !vaultSecureRequest(r) {
		return errVaultInsecureTransport
	}
	token, err := randomHex(32)
	if err != nil {
		return err
	}
	now := time.Now()
	expiry := now.Add(vaultUnlockTTL)
	g.mu.Lock()
	for t, u := range g.tokens {
		if !now.Before(u.expiry) {
			delete(g.tokens, t) // drops expired tokens and their enc keys from memory
		}
	}
	g.tokens[token] = vaultUnlock{expiry: expiry, encKey: encKey}
	g.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     vaultCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  expiry,
	})
	return nil
}

// revokeUnlock forgets r's token (and its enc key) server-side, so a
// copied cookie stops working too, then clears the cookie client-side.
func (g *VaultGate) revokeUnlock(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(vaultCookieName); err == nil {
		g.mu.Lock()
		delete(g.tokens, c.Value)
		g.mu.Unlock()
	}
	clearVaultCookie(w, r)
}

// revokeAllUnlocks forgets every token and enc key (other tabs, other
// browsers), then clears this browser's cookie.
func (g *VaultGate) revokeAllUnlocks(w http.ResponseWriter, r *http.Request) {
	g.revokeAll()
	clearVaultCookie(w, r)
}

// revokeAll forgets every token and enc key, server-side only.
func (g *VaultGate) revokeAll() {
	g.mu.Lock()
	clear(g.tokens)
	g.mu.Unlock()
}

// clearVaultCookie expires the unlock cookie with grantUnlock's
// attributes, so the browser overwrites that exact cookie.
func clearVaultCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     vaultCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// lockedOut reports whether too many recent failures are still being
// penalized, and if so how much longer.
func (g *VaultGate) lockedOut() (bool, time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().Before(g.lockedUntil) {
		return true, time.Until(g.lockedUntil)
	}
	return false, 0
}

func (g *VaultGate) recordFailure() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failedAttempts++
	if g.failedAttempts >= vaultLockoutThreshold {
		g.lockedUntil = time.Now().Add(vaultLockoutDuration)
		g.failedAttempts = 0
	}
}

func (g *VaultGate) recordSuccess() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failedAttempts = 0
}

// hashClientSide is sha256(salt || pin), hex-encoded — kept here only
// as documentation of exactly what the client's vaultPinHashScript
// must reproduce (see vault.templ); the Go side never calls it, since
// the browser does the hashing before the PIN ever hits the network
// (Lord caught the raw PIN sitting in a Network-tab payload at
// unlock — see vault.templ's comment). Not bcrypt/argon2: a 4-8 digit
// PIN's entire keyspace is small enough that a slow hash wouldn't
// meaningfully raise the cost of an offline brute force anyway (10^4
// to 10^8 guesses is nothing to try even at bcrypt speeds) — the real
// defense against *online* guessing is the lockout above; a salted
// hash is just so a copy of the DB file doesn't hand over the PIN in
// the clear, and doing it client-side additionally keeps it out of
// the request body entirely.
//
//	sha256Hex(salt + pin) // JS: crypto.subtle.digest("SHA-256", ...)

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// verifyHash does a constant-time comparison of the client-submitted
// hash against the stored one — not that timing meaningfully leaks a
// sha256 hex digest, but there's no reason to compare it the sloppy
// way either.
func verifyHash(gotHash, wantHash string) bool {
	return subtle.ConstantTimeCompare([]byte(gotHash), []byte(wantHash)) == 1
}
