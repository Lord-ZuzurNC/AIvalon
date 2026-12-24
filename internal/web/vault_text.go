package web

// vault_text.go: request-side glue for the at-rest encryption of
// vaulted session text (internal/db/vault_text.go). The key is the one
// VaultGate.EncKey already holds in memory for this browser's unlock
// token; it is passed to the db call and never kept anywhere else.

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

// vaultTextKey returns r's vault key, or nil (locked, or unlocked
// without one). Nil makes every vaulted-text read or write fail closed.
func vaultTextKey(gate *VaultGate, r *http.Request) []byte {
	if gate == nil {
		return nil
	}
	key, _ := gate.EncKey(r)
	return key
}

func (h ChatHandlers) textKey(r *http.Request) []byte      { return vaultTextKey(h.Gate, r) }
func (h CharacterHandlers) textKey(r *http.Request) []byte { return vaultTextKey(h.Gate, r) }
func (h WorldHandlers) textKey(r *http.Request) []byte     { return vaultTextKey(h.Gate, r) }

// vaultTextMoves: how each vault kind's text is sealed on MoveIn and
// opened, with the flag cleared in the same transaction, on MoveOut.
var vaultTextMoves = map[string]struct {
	seal, moveOut func(*sql.DB, []byte, int64) error
}{
	"chats":      {db.SealSessionText, db.MoveSessionOutOfVault},
	"characters": {db.SealCharacterCardText, db.MoveCharacterCardOutOfVault},
	"worlds":     {db.SealLorebookText, db.MoveLorebookOutOfVault},
}

// refuseKeylessVaultImport answers a vaulted import whose request holds
// no key before anything is created, so the import never lands half-way.
func refuseKeylessVaultImport(w http.ResponseWriter, r *http.Request, sqlDB *sql.DB, gate *VaultGate, vaulted bool) bool {
	if !vaulted || vaultTextKey(gate, r) != nil {
		return false
	}
	return vaultTextRefused(w, r, sqlDB, db.ErrVaultKeyRequired)
}

// vaultTextRefused answers a request that hit vaulted text it cannot
// open or seal: the unlock pad, so a fresh unlock can supply the key.
// It reports false for any other error.
func vaultTextRefused(w http.ResponseWriter, r *http.Request, sqlDB *sql.DB, err error) bool {
	if !errors.Is(err, db.ErrVaultKeyRequired) && !errors.Is(err, db.ErrVaultKeyMismatch) {
		return false
	}
	if isHTMX(r) || r.Header.Get("Accept") == "application/json" {
		http.Error(w, i18n.T(r.Context(), "vault.text_key_required"), http.StatusForbidden)
		return true
	}
	renderVaultLocked(w, r, sqlDB)
	return true
}
