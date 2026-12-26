package web

// vault_crypto.go: at-rest encryption for files that belong to the
// vault. Lord's finding: "si on va dans static/uploads on voit tout,
// il n'y a pas trop d'intérêt d'avoir un vault" — the PIN gated the
// app's own UI, but a file on disk was always plaintext, so a casual
// look in the filesystem defeated the whole feature. Convention: any
// file under web/static/uploads/vault/ is ciphertext; anything else
// is plaintext. That's a path convention, not a DB flag — whether a
// file needs decrypting is a pure function of where it lives.
//
// Scope actually wired tonight: chat-generated images for a vaulted
// session (saveVaultImageBytes in image_upload.go, served through
// VaultHandlers.Image below). Character/lorebook/persona avatars
// moved into the vault via /vault/{kind}/{id}/in, and migrating
// images that were already sitting there in the clear before this
// existed, are NOT wired yet — see the handoff notes for the exact
// next steps.
//
// Key: AES-256-GCM. The 32-byte key is never derived or stored
// server-side from the PIN alone — it only ever exists in memory,
// for the lifetime of an unlock token, because the browser computed
// it client-side (vault.templ's vaultPinHashScript: PBKDF2 from the
// passphrase, see below) and handed it over at /vault/unlock.
// Losing the cookie/restarting the server loses the key; the file on
// disk is still there, still ciphertext, recoverable with the PIN or
// passphrase alone (scripts/vault_decrypt.py).
//
// File format: 12-byte random nonce, then AES-GCM(key, nonce,
// plaintext) — nonce prepended since GCM needs it again to decrypt
// and it isn't secret, just must never repeat for the same key (a
// fresh crypto/rand nonce per file makes that practically certain).

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

// Passphrase vaults, the only kind still opened, store their KDF in
// pin_salt itself, "pbkdf2-sha256$<iterations>$<hex>". A retired PIN
// vault (a bare hex salt) is reset on first read, see loadVault:
//
//	master   = PBKDF2-HMAC-SHA256(NFC(passphrase), utf8(pin_salt), iterations, 32)
//	enc      = HMAC-SHA256(master, "aivalon-vault-enc")        // AES-256-GCM key, never stored
//	verifier = hex(SHA-256("aivalon-vault-verifier:" || enc))  // stored as pin_hash
//
// Only the browser ever sees the passphrase: it derives enc with
// WebCrypto (vault.templ) and refuses outside a secure context, so there
// is no server-side fallback. Because the stored verifier hashes enc
// itself, the server proves a submitted key is the vault's real key
// before using it (see vaultProof). scripts/vault_decrypt.py derives
// the same enc.
// 600k iterations is OWASP's PBKDF2-SHA256 floor; a symmetric 256-bit key
// is already the post-quantum recommendation for data at rest.
const (
	vaultKDFPrefix     = "pbkdf2-sha256$"
	vaultKDFIterations = 600_000
	// Setup takes the salt back from the form, so cap what it may ask for.
	vaultKDFMaxIterations = 10 * vaultKDFIterations
)

func newVaultSalt() (string, error) {
	salt, err := randomHex(16)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%d$%s", vaultKDFPrefix, vaultKDFIterations, salt), nil
}

// vaultKDFIterationsOf returns the iteration count of a passphrase salt;
// ok is false for a retired PIN salt (or anything malformed).
func vaultKDFIterationsOf(salt string) (int, bool) {
	rest, ok := strings.CutPrefix(salt, vaultKDFPrefix)
	if !ok {
		return 0, false
	}
	iterText, saltHex, ok := strings.Cut(rest, "$")
	iterations, err := strconv.Atoi(iterText)
	if !ok || err != nil || iterations < vaultKDFIterations || iterations > vaultKDFMaxIterations {
		return 0, false
	}
	if raw, err := hex.DecodeString(saltHex); err != nil || len(raw) < 16 {
		return 0, false
	}
	return iterations, true
}

func vaultUsesPassphrase(salt string) bool {
	_, ok := vaultKDFIterationsOf(salt)
	return ok
}

var (
	legacyPINSalt = regexp.MustCompile(`^[0-9a-f]{32}$`)
	legacyPINHash = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// vaultIsLegacyPIN recognizes exactly what the retired PIN setup stored:
// randomHex(16) salt, the browser's sha256 hex, a 4/6/8-digit length.
// Only such a row is ever reset automatically; any other non-passphrase
// row is an unknown format and is left alone.
func vaultIsLegacyPIN(v db.VaultPIN) bool {
	return !vaultUsesPassphrase(v.PINSalt) && legacyPINSalt.MatchString(v.PINSalt) &&
		legacyPINHash.MatchString(v.PINHash) && (v.Digits == 4 || v.Digits == 6 || v.Digits == 8)
}

// vaultVerifier is the pin_hash a passphrase vault stores for encKey.
func vaultVerifier(encKey []byte) string {
	sum := sha256.Sum256(append([]byte("aivalon-vault-verifier:"), encKey...))
	return hex.EncodeToString(sum[:])
}

// vaultSecureRequest reports whether a browser reached us over HTTPS or
// loopback, the only transports where WebCrypto is guaranteed and the
// unlock cookie and derived key don't cross the network in clear.
func vaultSecureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback()
}

// vaultEncKeySize is AES-256's key size and also exactly what
// sha256 produces — the client sends the hex of a sha256 digest, so
// decoding it is the whole "derivation".
const vaultEncKeySize = 32

// vaultNonceSize is AES-GCM's standard nonce size (12 bytes).
const vaultNonceSize = 12

// decodeVaultEncKeyHex turns the hex string the unlock form submitted
// into the raw key bytes, rejecting anything that isn't exactly a
// sha256 digest's worth of hex — a short/malformed value here would
// otherwise silently become a weak (or empty) AES key.
func decodeVaultEncKeyHex(hexKey string) ([]byte, error) {
	key, err := hex.DecodeString(hexKey)
	if err != nil {
		return nil, fmt.Errorf("decoding enc_key_hash: %w", err)
	}
	if len(key) != vaultEncKeySize {
		return nil, fmt.Errorf("enc_key_hash must decode to %d bytes, got %d", vaultEncKeySize, len(key))
	}
	return key, nil
}

// encryptVaultBytes encrypts plaintext for at-rest storage under
// web/static/uploads/vault/. Returns nonce||ciphertext||tag.
func encryptVaultBytes(key, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("building cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("building GCM: %w", err)
	}
	nonce := make([]byte, vaultNonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generating nonce: %w", err)
	}
	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// decryptVaultBytes reverses encryptVaultBytes. A wrong key or
// corrupted/truncated data both surface as the same generic failure
// (AES-GCM's tag check doesn't distinguish them, and shouldn't —
// confirming "wrong key" vs "corrupt file" to an attacker is its own
// leak).
func decryptVaultBytes(key, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("building cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("building GCM: %w", err)
	}
	if len(data) < vaultNonceSize {
		return nil, errors.New("vault file too short to contain a nonce")
	}
	nonce, ciphertext := data[:vaultNonceSize], data[vaultNonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, errors.New("decryption failed — wrong PIN/key, or the file is corrupted")
	}
	return plaintext, nil
}

// imageSrc is what every template must call instead of writing
// "/static/"+path by hand for anything that might be vaulted: a
// vault-encrypted path (see the uploads/vault/ convention above)
// resolves through the decrypting "/vault/image/" route; everything
// else still goes straight to the plain static file server.
func imageSrc(relPath string) string {
	if clean, ok := strings.CutPrefix(relPath, "uploads/vault/"); ok {
		return "/vault/image/" + clean
	}
	return "/static/" + relPath
}

// saveImageForEntity picks the plaintext or vault-encrypted writer
// depending on vaulted, using whatever decrypt/encrypt key this
// request's unlock token is holding (see VaultGate.EncKey). vaulted
// but no key available (Setup-only unlock, no real /vault/unlock
// yet): falls back to plaintext rather than failing the upload — a
// real gap, but a narrow and self-healing one: reconcileVaultImages
// runs on every real unlock and catches anything a vaulted entity's
// image left in the clear, whatever the reason.
func saveImageForEntity(gate *VaultGate, r *http.Request, vaulted bool, raw []byte, subdir string, entityID int64) (string, error) {
	if vaulted {
		if key, ok := gate.EncKey(r); ok {
			return saveVaultImageBytes(key, raw, subdir, entityID)
		}
	}
	return saveImageBytes(raw, subdir, entityID)
}

// Image is the decrypting counterpart to the plain static file
// server, for anything saved under web/static/uploads/vault/ (see
// imageSrc). Requires the same unlock as any other vaulted content,
// AND an actual decrypt key bound to that unlock token — Setup's
// PIN-change path grants an unlock without one (see handlers_vault.go),
// so that combination is a real, user-facing case, not just a
// theoretical gap.
func (h VaultHandlers) Image(w http.ResponseWriter, r *http.Request) {
	if !h.Gate.Unlocked(r) {
		http.Error(w, "locked", http.StatusForbidden)
		return
	}
	encKey, ok := h.Gate.EncKey(r)
	if !ok {
		http.Error(w, "vault unlocked, but this browser has no decrypt key yet — close the vault and unlock it again", http.StatusForbidden)
		return
	}
	rel := r.PathValue("path")
	// Collapse any ".."/"."/double-slash before trusting it as a
	// filesystem path — rel comes straight from the URL.
	cleaned := filepath.ToSlash(filepath.Clean("/" + rel))[1:]
	if cleaned == "" || strings.Contains(cleaned, "..") {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	diskPath := filepath.Join("web", "static", "uploads", "vault", filepath.FromSlash(cleaned))
	ciphertext, err := os.ReadFile(diskPath)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	plaintext, err := decryptVaultBytes(encKey, ciphertext)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", http.DetectContentType(plaintext))
	// Never let the browser (or an intermediary) cache the decrypted
	// bytes to its own disk cache — that would quietly recreate the
	// exact plaintext-on-disk problem this feature exists to close.
	w.Header().Set("Cache-Control", "no-store")
	w.Write(plaintext)
}
