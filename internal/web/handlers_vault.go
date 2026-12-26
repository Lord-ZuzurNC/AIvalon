package web

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

type VaultHandlers struct {
	DB   *sql.DB
	Gate *VaultGate
}

// Keep chat vault moves and generated image saves from interleaving file writes.
var sessionVaultMoveMu sync.Mutex

// Show renders whichever of two states applies: no PIN configured yet
// (setup form, with a freshly generated salt), or a PIN entry form
// (with the vault's existing salt). Unlike the rest of the app's
// unlock state, this always re-prompts — Lord's call: "on doit taper
// le pin à chaque ouverture du vault". The Gate's unlock cookie still
// exists and still gates a vaulted session's own URL/Stream for the
// rest of this visit once Unlock below succeeds; it just isn't
// consulted here to skip the prompt on the vault's own landing page.
func (h VaultHandlers) Show(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "HX-Request")
	stored, err := loadVault(h.DB, h.Gate)
	if errors.Is(err, db.ErrVaultNotConfigured) {
		salt, saltErr := newVaultSalt()
		if saltErr != nil {
			http.Error(w, saltErr.Error(), http.StatusInternalServerError)
			return
		}
		msg := ""
		if errors.Is(err, errVaultLegacyReset) {
			msg = i18n.T(r.Context(), "vault.legacy_pin_reset")
		}
		if !vaultSecureRequest(r) {
			msg = i18n.T(r.Context(), "vault.insecure_context")
		}
		if isHTMX(r) {
			render(w, r, vaultAccessDialog(msg, salt, true, true))
		} else {
			render(w, r, VaultSetupPage(msg, salt))
		}
		return
	}
	if err != nil {
		vaultRefuse(w, r, err)
		return
	}
	// ?tab= is the "coming back from acting on a vaulted item" entry
	// point (see vaultHome): an already-unlocked browser lands straight
	// on that tab instead of being re-prompted. A bare /vault — the
	// sidebar link, i.e. actually *opening* the vault — still always
	// re-prompts per the rule above.
	if tab := r.URL.Query().Get("tab"); tab != "" && h.Gate.Unlocked(r) {
		if _, ok := vaultKinds[tab]; ok {
			h.renderList(w, r, stored.PINSalt, tab, vaultTextKey(h.Gate, r))
			return
		}
	}
	if isHTMX(r) {
		render(w, r, vaultAccessDialog("", stored.PINSalt, false, true))
	} else {
		render(w, r, VaultUnlockPage("", stored.PINSalt))
	}
}

// Setup only creates the vault's one secret. It never replaces an
// existing one, even for an unlocked browser: vaulted files are
// encrypted under a secret-derived key, so a silent overwrite would lose
// access to them (and would let anyone holding a stray token take the
// vault over). db.SetVaultPIN enforces this atomically, so two
// concurrent setups can't both win.
//
// Vaults always use a passphrase, and only over HTTPS or loopback. The passphrase never reaches
// this handler: vault.templ's vaultPinHashScript derives enc_key_hash
// and the pin_hash/confirm_hash verifiers with WebCrypto from the salt
// the GET above embedded, so the secret never sits in a request body a
// DevTools Network tab could show — see Lord's screenshot that started
// this. Nothing is written unless the key matches both verifiers.
func (h VaultHandlers) Setup(w http.ResponseWriter, r *http.Request) {
	if !vaultSecureRequest(r) {
		freshSalt, err := newVaultSalt()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		refuseVaultInsecureTransport(w, r, freshSalt, true)
		return
	}
	alreadySet := func() {
		existing, err := db.GetVaultPIN(h.DB)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		vaultAccessRetry(w, r, "vault.pin_already_set", existing.PINSalt, false)
	}
	// A retired PIN vault is reset here too, so setup can go on.
	if _, err := loadVault(h.DB, h.Gate); err == nil {
		alreadySet()
		return
	} else if !errors.Is(err, db.ErrVaultNotConfigured) {
		vaultRefuse(w, r, err)
		return
	}
	r.ParseForm()
	salt := r.FormValue("salt")
	retry := func(key string) {
		if isHTMX(r) && vaultUsesPassphrase(salt) {
			vaultAccessRetry(w, r, key, salt, true)
			return
		}
		freshSalt, err := newVaultSalt()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		vaultAccessRetry(w, r, key, freshSalt, true)
	}
	if !vaultUsesPassphrase(salt) {
		retry("vault.hash_failed")
		return
	}
	// The page sends the key and the verifiers of both typed passphrases;
	// the key must match the first, the second must match too.
	encKey, _ := decodeVaultEncKeyHex(r.FormValue("enc_key_hash"))
	if encKey == nil || !verifyHash(r.FormValue("pin_hash"), vaultVerifier(encKey)) {
		retry("vault.hash_failed")
		return
	}
	verifier := vaultVerifier(encKey)
	if !verifyHash(r.FormValue("confirm_hash"), verifier) {
		retry("vault.pin_mismatch")
		return
	}
	if err := db.SetVaultPIN(h.DB, verifier, salt, 0); err == db.ErrVaultAlreadyConfigured {
		alreadySet() // lost a race with a concurrent setup
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Text vaulted before the vault existed is sealed now, before any
	// token is granted. The new vault's key is known right away, so files
	// saved before the first real unlock are already encrypted.
	if !h.sealVaultedText(w, r, encKey, salt) {
		return
	}
	if err := h.Gate.grantUnlock(w, r, encKey); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.finishVaultAccess(w, r, salt, encKey)
}

// Unlock checks the submitted hash against the stored one and, on
// success, grants this browser an unlock cookie for vaultUnlockTTL.
// Like Setup, the raw PIN itself is never part of this request — see
// that handler's comment.
func (h VaultHandlers) Unlock(w http.ResponseWriter, r *http.Request) {
	stored, err := loadVault(h.DB, h.Gate)
	if err != nil {
		vaultRefuse(w, r, err)
		return
	}
	if refuseVaultInsecureTransport(w, r, stored.PINSalt, false) {
		return
	}
	if locked, _ := h.Gate.lockedOut(); locked {
		vaultAccessRetry(w, r, "vault.pin_rate_limit", stored.PINSalt, false)
		return
	}
	r.ParseForm()
	encKey, ok := vaultProof(r, stored)
	if !ok {
		h.Gate.recordFailure()
		vaultAccessRetry(w, r, "vault.pin_wrong", stored.PINSalt, false)
		return
	}
	h.Gate.recordSuccess()
	// Seal any vaulted text still in plaintext, in one transaction, before
	// the token exists (see sealVaultedText).
	if !h.sealVaultedText(w, r, encKey, stored.PINSalt) {
		return
	}
	if err := h.Gate.grantUnlock(w, r, encKey); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Catches anything a vaulted entity's image left in plaintext —
	// MoveIn without a key available at that moment, an edit that hit
	// the same gap, or (Lord's call: no separate migration step) a
	// file that's simply been sitting there since before this feature
	// existed. Runs on every real unlock, not just once; cheap when
	// there's nothing to do (moveImageFile no-ops on anything already
	// in the right state).
	if len(encKey) > 0 {
		if err := reconcileVaultImages(h.DB, encKey); err != nil {
			log.Printf("vault unlock: reconciling image encryption: %v", err)
		}
	}
	h.finishVaultAccess(w, r, stored.PINSalt, encKey)
}

// sealVaultedText seals every plaintext vaulted text with a key about to
// be granted, in one transaction, and answers the request itself when
// that fails. It first checks the key against text already sealed: a key
// that cannot open it is never granted, so it never seals anything
// either. No key seals nothing.
func (h VaultHandlers) sealVaultedText(w http.ResponseWriter, r *http.Request, encKey []byte, salt string) bool {
	if len(encKey) == 0 {
		return true
	}
	err := db.SealVaultedText(h.DB, encKey)
	if errors.Is(err, db.ErrVaultKeyMismatch) {
		log.Printf("vault unlock: %v", err)
		vaultAccessRetry(w, r, "vault.text_key_mismatch", salt, false)
		return false
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	return true
}

// vaultProof checks a vault form against the stored secret and returns
// the encryption key it carried. enc_key_hash (vault.templ's
// vaultPinHashScript) is the AES key for vaulted files — decoded here,
// never logged or stored, only kept in the in-memory unlock token (see
// VaultGate.grantUnlock). The vault must be a passphrase vault and the
// key's verifier must be the stored one, so a wrong key never touches a
// file. Retired PIN vaults never pass: there is no PIN fallback.
func vaultProof(r *http.Request, stored db.VaultPIN) ([]byte, bool) {
	// The key only travels over HTTPS or loopback, same rule as Setup.
	if !vaultSecureRequest(r) || !vaultUsesPassphrase(stored.PINSalt) {
		return nil, false
	}
	encKey, _ := decodeVaultEncKeyHex(r.FormValue("enc_key_hash"))
	return encKey, encKey != nil && verifyHash(vaultVerifier(encKey), stored.PINHash)
}

var (
	// errVaultLegacyReset: a retired PIN vault was just reset, the vault
	// is now unconfigured.
	errVaultLegacyReset = fmt.Errorf("retired PIN vault reset: %w", db.ErrVaultNotConfigured)
	// errVaultUnsupported: a secret neither passphrase nor retired PIN.
	// Never opened, never deleted.
	errVaultUnsupported = errors.New("vault secret in an unknown format")
	// errVaultLegacyBlocked: resetting a retired PIN vault would also
	// delete chats outside the vault, so nothing was deleted.
	errVaultLegacyBlocked = errors.New("retired PIN vault shares characters or lorebooks with visible chats")
	// errVaultWipeFailed/errVaultWipeKept: a wipe stopped (a delete or a
	// file removal failed) or left hidden/sealed content; the secret stays.
	errVaultWipeFailed = errors.New("vault wipe incomplete")
	errVaultWipeKept   = errors.New("hidden or encrypted content remains, vault secret kept")
)

// legacyVaultResetMu serializes retired PIN resets: each one re-reads the
// row under it, so a passphrase vault created after a reset is never wiped.
var legacyVaultResetMu sync.Mutex

// loadVault is how every handler reads the vault secret. A passphrase
// vault comes back as is. A recognized retired PIN vault, which can no
// longer be opened, is reset on the spot through the same wipe as Reset
// (errVaultLegacyReset), unless that would delete a visible chat
// (errVaultLegacyBlocked). Anything else is errVaultUnsupported and stays
// untouched.
func loadVault(sqlDB *sql.DB, gate *VaultGate) (db.VaultPIN, error) {
	stored, err := db.GetVaultPIN(sqlDB)
	if err != nil || vaultUsesPassphrase(stored.PINSalt) {
		return stored, err
	}
	if !vaultIsLegacyPIN(stored) {
		return db.VaultPIN{}, errVaultUnsupported
	}
	legacyVaultResetMu.Lock()
	defer legacyVaultResetMu.Unlock()
	if stored, err = db.GetVaultPIN(sqlDB); err != nil || vaultUsesPassphrase(stored.PINSalt) {
		return stored, err // another request already reset it
	}
	if !vaultIsLegacyPIN(stored) {
		return db.VaultPIN{}, errVaultUnsupported
	}
	if shared, err := db.VaultSharedWithVisibleSessions(sqlDB); err != nil {
		return db.VaultPIN{}, err
	} else if shared {
		return db.VaultPIN{}, errVaultLegacyBlocked
	}
	gate.revokeAll()
	if err := wipeVault(sqlDB, stored); err != nil {
		return db.VaultPIN{}, err
	}
	log.Printf("vault: retired PIN vault reset, passphrase setup required")
	return db.VaultPIN{}, errVaultLegacyReset
}

// vaultRefuse answers a loadVault error: the setup page after a retired
// PIN reset, otherwise the reason the vault can't be opened.
func vaultRefuse(w http.ResponseWriter, r *http.Request, err error) {
	status, key, setup := http.StatusConflict, "", false
	switch {
	case errors.Is(err, errVaultLegacyReset):
		key, setup = "vault.legacy_pin_reset", true
	case errors.Is(err, errVaultUnsupported):
		key = "vault.unsupported_format"
	case errors.Is(err, errVaultLegacyBlocked):
		key = "vault.legacy_reset_blocked"
	case errors.Is(err, errVaultWipeKept):
		key = "vault.reset_incomplete"
	case errors.Is(err, errVaultWipeFailed):
		status, key = http.StatusInternalServerError, "vault.reset_incomplete"
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	salt := ""
	if setup {
		var saltErr error
		if salt, saltErr = newVaultSalt(); saltErr != nil {
			http.Error(w, saltErr.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	vaultAccessRetry(w, r, key, salt, setup)
}

// refuseVaultInsecureTransport answers 403, with the usual explanation,
// before Setup/Unlock read the form, write the secret, touch the lockout
// counter or grant a token when the hash would have crossed a network in
// clear.
func refuseVaultInsecureTransport(w http.ResponseWriter, r *http.Request, salt string, setup bool) bool {
	if vaultSecureRequest(r) {
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	vaultAccessRetry(w, r, "vault.insecure_context", salt, setup)
	return true
}

func vaultAccessRetry(w http.ResponseWriter, r *http.Request, key, salt string, setup bool) {
	message := i18n.T(r.Context(), key)
	if isHTMX(r) {
		render(w, r, modalError(message))
	} else if setup {
		render(w, r, VaultSetupPage(message, salt))
	} else {
		render(w, r, VaultUnlockPage(message, salt))
	}
}

func (h VaultHandlers) finishVaultAccess(w http.ResponseWriter, r *http.Request, salt string, encKey []byte) {
	if isHTMX(r) {
		// The tab URL accepts the newly granted cookie. A bare /vault still
		// prompts for a PIN on every fresh entry through the navigation.
		w.Header().Set("HX-Redirect", "/vault?tab=chats")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// The new cookie is only on the response, so r cannot carry the key yet.
	h.renderList(w, r, salt, "", encKey)
}

func (h VaultHandlers) renderList(w http.ResponseWriter, r *http.Request, salt, tab string, key []byte) {
	v, err := loadVaultContents(h.DB, key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	render(w, r, VaultListPageWithError(v, salt, tab, "", "", 0))
}

// VaultContents is everything hidden in the vault, one slice per tab.
type VaultContents struct {
	Sessions   []db.SessionPreview
	Characters []db.CharacterCard
	Lorebooks  []db.Lorebook

	// For the Chats tab's "+" (a vaulted new session): the usual
	// new-session pickers, except characters/lorebooks list vaulted
	// AND non-vaulted rows together, sorted by name so same-named
	// pairs sit side by side — the vault marker tells them apart.
	Profiles         []db.BackendProfile
	HasImageProfiles bool
	Personas         []db.Persona
	PickCharacters   []db.CharacterCard
	PickLorebooks    []db.Lorebook
	ImagePresets     []db.ImagePreset
}

// key opens the vaulted sessions' titles and last messages; nil leaves
// sealed ones blank.
func loadVaultContents(sqlDB *sql.DB, key []byte) (VaultContents, error) {
	var v VaultContents
	var err error
	if v.Sessions, err = db.ListVaultedSessionPreviews(sqlDB, key); err != nil {
		return v, err
	}
	if v.Characters, err = db.ListVaultedCharacterCards(sqlDB, key); err != nil {
		return v, err
	}
	if v.Lorebooks, err = db.ListVaultedLorebooks(sqlDB); err != nil {
		return v, err
	}
	if profiles, err := db.ListBackendProfiles(sqlDB); err != nil {
		return v, err
	} else {
		// Same LLM-only filter as ChatHandlers.List — a vaulted session
		// still needs to chat, so an "image" kind backend has no business
		// in this picker either.
		v.HasImageProfiles = len(imageProfiles(profiles)) > 0
		for _, p := range profiles {
			if p.Kind == "llm" {
				v.Profiles = append(v.Profiles, p)
			}
		}
	}
	if v.Personas, err = db.ListPersonas(sqlDB); err != nil {
		return v, err
	}
	if v.ImagePresets, err = db.ListImagePresets(sqlDB); err != nil {
		return v, err
	}
	plainCards, err := db.ListCharacterCards(sqlDB, -1, 0)
	if err != nil {
		return v, err
	}
	v.PickCharacters = append(plainCards, v.Characters...)
	sort.SliceStable(v.PickCharacters, func(i, j int) bool { return v.PickCharacters[i].Name < v.PickCharacters[j].Name })
	plainBooks, err := db.ListLorebooks(sqlDB, -1, 0)
	if err != nil {
		return v, err
	}
	v.PickLorebooks = append(plainBooks, v.Lorebooks...)
	sort.SliceStable(v.PickLorebooks, func(i, j int) bool { return v.PickLorebooks[i].Name < v.PickLorebooks[j].Name })
	return v, nil
}

// vaultHome is where a handler sends the browser after saving or
// deleting a character/lorebook/session: back to the plain list as
// always, unless the item is vaulted — the plain list excludes it, so
// that would make it vanish from view; the Vault's own tab doesn't.
func vaultHome(kind string, vaulted bool) string {
	if vaulted {
		return "/vault?tab=" + kind
	}
	return vaultKinds[kind].home
}

// vaultKinds maps the {kind} path segment of /vault/{kind}/{id}/in|out
// to that entity's setter and the list page it lives on outside the vault.
var vaultKinds = map[string]struct {
	set  func(*sql.DB, int64, bool) error
	home string
}{
	"chats":      {db.SetSessionVaulted, "/chat"},
	"characters": {db.SetCharacterCardVaulted, "/characters"},
	"worlds":     {db.SetLorebookVaulted, "/world"},
}

// renderVaultLocked is the refusal every vaulted item's own direct URL
// gives a browser that hasn't unlocked the vault: 403 plus the unlock
// pad — hiding an item from its browse list alone would be cosmetic,
// not real protection, if /characters/{id}/edit still opened it.
func renderVaultLocked(w http.ResponseWriter, r *http.Request, sqlDB *sql.DB) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", "/vault")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// Only a passphrase salt is rendered; the pad posts to /vault/unlock,
	// whose loadVault deals with any other format.
	salt := ""
	if stored, err := db.GetVaultPIN(sqlDB); err == nil && vaultUsesPassphrase(stored.PINSalt) {
		salt = stored.PINSalt
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	VaultUnlockPage("", salt).Render(r.Context(), w)
}

// Lock clears this browser's unlock cookie — an explicit "re-lock
// now" action rather than waiting for vaultUnlockTTL to expire.
func (h VaultHandlers) Lock(w http.ResponseWriter, r *http.Request) {
	h.Gate.revokeUnlock(w, r)
	http.Redirect(w, r, "/chat", http.StatusSeeOther)
}

// Reset is the nuclear option Lord asked for: delete every vaulted
// session/character/lorebook (and their images) and the vault's own
// PIN itself, back to "not configured". Requires the PIN fresh, same
// "prove it's really you" rule as MoveOut — this is far more
// destructive than any single unhide, so it gets at least that much
// friction, not less. Nothing here gets decrypted, but a passphrase
// vault still proves itself with enc_key_hash (see vaultProof).
func (h VaultHandlers) Reset(w http.ResponseWriter, r *http.Request) {
	stored, err := loadVault(h.DB, h.Gate)
	if err != nil {
		vaultRefuse(w, r, err)
		return
	}
	if !vaultSecureRequest(r) {
		http.Error(w, i18n.T(r.Context(), "vault.insecure_context"), http.StatusForbidden)
		return
	}
	if locked, _ := h.Gate.lockedOut(); locked {
		http.Error(w, i18n.T(r.Context(), "vault.pin_rate_limit"), http.StatusTooManyRequests)
		return
	}
	r.ParseForm()
	if _, ok := vaultProof(r, stored); !ok {
		h.Gate.recordFailure()
		v, err := loadVaultContents(h.DB, vaultTextKey(h.Gate, r))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		render(w, r, VaultListPageWithError(v, stored.PINSalt, "", i18n.T(r.Context(), "vault.reset_pin_wrong"), "reset", 0))
		return
	}
	h.Gate.recordSuccess()
	// Every tab and browser loses access now, even if the reset stops
	// halfway; the secret itself is only dropped once nothing is left.
	h.Gate.revokeAllUnlocks(w, r)
	if err := wipeVault(h.DB, stored); errors.Is(err, errVaultWipeKept) {
		http.Error(w, i18n.T(r.Context(), "vault.reset_incomplete"), http.StatusConflict)
		return
	} else if errors.Is(err, errVaultWipeFailed) {
		http.Error(w, i18n.T(r.Context(), "vault.reset_incomplete"), http.StatusInternalServerError)
		return
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/chat", http.StatusSeeOther)
}

// wipeVault deletes every vaulted session/character/lorebook and their
// files, then the secret row stored. Any failure keeps the secret:
// deleting it while encrypted content survives would lose that
// content's key for good. Shared by Reset and the retired PIN reset.
func wipeVault(sqlDB *sql.DB, stored db.VaultPIN) error {
	// Ids only: no key needed, sealed titles just stay blank.
	v, err := loadVaultContents(sqlDB, nil)
	if err != nil {
		return err
	}
	failed := false
	remove := func(p string) {
		if err := removeVaultFile(p); err != nil {
			log.Printf("vault reset: removing %s: %v", p, err)
			failed = true
		}
	}

	// Characters and lorebooks first: deleting either one already
	// deletes every session using it (db.DeleteCharacterCard/
	// DeleteLorebook's own documented cascade, including a
	// NON-vaulted session that happens to share a now-vaulted
	// character/lorebook — same behavior a normal single-item delete
	// already has; a proven Reset accepts it, the retired PIN reset
	// refuses it beforehand, see loadVault). Sessions
	// still vaulted afterwards (not swept by that cascade) are
	// deleted directly below — DeleteSession on an ID the cascade
	// already removed is a harmless no-op, not an error.
	for _, c := range v.Characters {
		images, err := db.ListCharacterCardImages(sqlDB, c.ID)
		if err != nil {
			// Without the list its image files could not be removed.
			log.Printf("vault reset: listing images for character %d: %v", c.ID, err)
			failed = true
			continue
		}
		orphaned, err := db.DeleteCharacterCard(sqlDB, c.ID)
		if err != nil {
			log.Printf("vault reset: deleting character %d: %v", c.ID, err)
			failed = true
			continue
		}
		for _, img := range images {
			remove(img.ImagePath)
		}
		for _, p := range orphaned {
			remove(p)
		}
	}
	for _, bk := range v.Lorebooks {
		orphaned, err := db.DeleteLorebook(sqlDB, bk.ID)
		if err != nil {
			log.Printf("vault reset: deleting lorebook %d: %v", bk.ID, err)
			failed = true
			continue
		}
		remove(bk.ImagePath)
		for _, p := range orphaned {
			remove(p)
		}
	}
	for _, s := range v.Sessions {
		candidates, err := db.ImagePathsForSession(sqlDB, s.ID)
		if err != nil {
			log.Printf("vault reset: listing images for session %d: %v", s.ID, err)
			failed = true
			continue
		}
		if err := db.DeleteSession(sqlDB, s.ID); err != nil {
			log.Printf("vault reset: deleting session %d: %v", s.ID, err)
			failed = true
			continue
		}
		orphaned, err := db.OrphanedImagePaths(sqlDB, candidates)
		if err != nil {
			log.Printf("vault reset: finding orphaned images for session %d: %v", s.ID, err)
			failed = true
		}
		for _, p := range orphaned {
			remove(p)
		}
	}

	if failed {
		return errVaultWipeFailed
	}
	if ok, err := db.DeleteVaultIfEmpty(sqlDB, stored); err != nil {
		return err
	} else if !ok {
		log.Printf("vault reset: %v", errVaultWipeKept)
		return errVaultWipeKept
	}
	return nil
}

// removeVaultFile is removeUploadedFile with its error kept: Reset must
// know whether a (possibly encrypted) file really went away. The purge
// runs unattended on stored paths, so anything resolving outside
// web/static/uploads (absolute, "..", symlink escape) is refused.
func removeVaultFile(relPath string) error {
	if relPath == "" {
		return nil
	}
	rel, err := filepath.Rel("uploads", filepath.FromSlash(stripQuery(relPath)))
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return fmt.Errorf("vault file %q is outside uploads", relPath)
	}
	root, err := os.OpenRoot(filepath.Join("web", "static", "uploads"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	defer root.Close()
	err = root.Remove(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// MoveIn hides a session/character/lorebook in the vault — no PIN needed going in, per
// Lord's own framing: entering is just "hide this", leaving is the
// part that needs to prove it's really you.
//
// Its image(s) are encrypted on the spot (moveEntityImages) when this
// browser happens to already hold a decrypt key — e.g. hiding
// something from inside an already-unlocked vault session. Without
// one, "no PIN to hide" stays true: the image(s) just stay plaintext
// until the next real /vault/unlock's reconcileVaultImages catches
// them, rather than blocking (or silently weakening) the hide itself.
func (h VaultHandlers) MoveIn(w http.ResponseWriter, r *http.Request) {
	kindKey := r.PathValue("kind")
	kind, ok := vaultKinds[kindKey]
	if !ok {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	if kindKey == "chats" {
		sessionVaultMoveMu.Lock()
		defer sessionVaultMoveMu.Unlock()
	}
	if err := kind.set(h.DB, id, true); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if key, ok := h.Gate.EncKey(r); ok {
		if err := moveEntityImages(h.DB, key, kindKey, id, true); err != nil {
			log.Printf("vault MoveIn %s/%d: encrypting image(s): %v", kindKey, id, err)
		}
		// Without a key the text stays plaintext until the next unlock seals it.
		if err := vaultTextMoves[kindKey].seal(h.DB, key, id); err != nil {
			log.Printf("vault MoveIn %s/%d: encrypting text: %v", kindKey, id, err)
		}
	}
	http.Redirect(w, r, kind.home, http.StatusSeeOther)
}

// MoveOut requires the PIN to be retyped — checked fresh against the
// stored hash regardless of whether this browser's vault is currently
// unlocked, since "I can view the vault" and "I'm allowed to pull a
// session back out into the normal list" are deliberately two
// different confirmations per Lord's spec. Like Unlock, it's a
// pre-hashed pin_hash that arrives here, not the raw PIN.
//
// Also collects enc_key_hash (vault.templ's "Unhide" pad now sends
// one too) to decrypt the entity's image(s) back to plaintext —
// that's the whole point of pulling something OUT of the vault, so
// unlike MoveIn this one really does need the key every time, not
// best-effort. Decryption failing (wrong/missing key) doesn't block
// the unhide itself — the flag still flips — but logs it, since an
// image staying ciphertext after "it's not vaulted anymore" would be
// a confusing silent gap (reconcileVaultImages only fixes the OTHER
// direction, encrypting, never decrypts on its own).
func (h VaultHandlers) MoveOut(w http.ResponseWriter, r *http.Request) {
	kindKey := r.PathValue("kind")
	kind, ok := vaultKinds[kindKey]
	if !ok {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "common.invalid_id"), http.StatusBadRequest)
		return
	}
	stored, err := loadVault(h.DB, h.Gate)
	if err != nil {
		vaultRefuse(w, r, err)
		return
	}
	if !vaultSecureRequest(r) {
		http.Error(w, i18n.T(r.Context(), "vault.insecure_context"), http.StatusForbidden)
		return
	}
	if locked, _ := h.Gate.lockedOut(); locked {
		http.Error(w, i18n.T(r.Context(), "vault.pin_rate_limit"), http.StatusTooManyRequests)
		return
	}
	r.ParseForm()
	encKey, ok := vaultProof(r, stored)
	if !ok {
		h.Gate.recordFailure()
		v, err := loadVaultContents(h.DB, vaultTextKey(h.Gate, r))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		render(w, r, VaultListPageWithError(v, stored.PINSalt, kindKey, i18n.T(r.Context(), "vault.unhide_pin_wrong_"+kindKey), kindKey, id))
		return
	}
	h.Gate.recordSuccess()
	if kindKey == "chats" {
		sessionVaultMoveMu.Lock()
		defer sessionVaultMoveMu.Unlock()
	}
	// Text is decrypted and the flag cleared in one transaction; any
	// value that does not open aborts the move with nothing changed.
	textKey, _ := decodeVaultEncKeyHex(r.FormValue("enc_key_hash"))
	if textKey == nil {
		textKey = vaultTextKey(h.Gate, r)
	}
	if err := vaultTextMoves[kindKey].moveOut(h.DB, textKey, id); err != nil {
		if errors.Is(err, db.ErrVaultKeyRequired) || errors.Is(err, db.ErrVaultKeyMismatch) {
			log.Printf("vault MoveOut %s/%d: %v", kindKey, id, err)
			http.Error(w, i18n.T(r.Context(), "vault.text_key_required"), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if encKey != nil {
		if err := moveEntityImages(h.DB, encKey, kindKey, id, false); err != nil {
			log.Printf("vault MoveOut %s/%d: decrypting image(s): %v", kindKey, id, err)
		}
	}
	http.Redirect(w, r, kind.home, http.StatusSeeOther)
}
