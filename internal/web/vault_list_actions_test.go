package web

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

// Vault cards use the library grid and menu. Deleting a card still goes
// through the same dependency confirmation as a card in the library.
func TestVaultListRowActions(t *testing.T) {
	f := newFixture(t)
	gate := NewVaultGate()
	vh := VaultHandlers{DB: f.db, Gate: gate}
	ch := CharacterHandlers{DB: f.db, Gate: gate}
	loc := func(w *httptest.ResponseRecorder) string { return w.Header().Get("Location") }
	if err := db.SetVaultPIN(f.db, "h", "salt", 4); err != nil {
		t.Fatal(err)
	}
	if err := db.SetCharacterCardVaulted(f.db, f.cardA, true); err != nil { // used by f.session
		t.Fatal(err)
	}
	freshCard, _ := db.CreateCharacterCard(f.db, testVaultKey, db.CharacterCard{Name: "Lonely", IsVaulted: true})
	cookie := unlockedCookieWithKey(t, gate, testVaultKey)

	body := get(vh.Show, "/vault?tab=characters", nil, cookie).Body.String()
	for _, marker := range []string{
		`class="card-grid"`,
		`class="vignette-card"`,
		`class="options-trigger"`,
		fmt.Sprintf(`data-open-dialog="unhide-modal" data-dialog-action="/vault/characters/%d/out"`, f.cardA),
	} {
		if !strings.Contains(body, marker) {
			t.Errorf("vault character listing missing %s", marker)
		}
	}

	if !strings.Contains(body, `action="/characters/`+fmt.Sprint(f.cardA)+`/delete"`) {
		t.Errorf("Vault list row for cardA should have a delete form pointing at /characters/%d/delete", f.cardA)
	}

	// cardA is still used by f.session: trashing it from the Vault
	// must land on the same delete-guard confirm page as everywhere
	// else, not delete outright.
	w := deletePost(ch.Delete, f.cardA, cookie)
	if !strings.Contains(w.Body.String(), "The Quest") {
		t.Error("trashing a vaulted character still in use should show the delete-guard confirm page, not delete outright")
	}
	if _, err := db.GetCharacterCard(f.db, nil, f.cardA); err != nil {
		t.Error("cardA should not have been deleted yet — confirm page was expected")
	}

	// freshCard isn't used by anything: trashing it from the Vault
	// deletes it straight away.
	if l := loc(deletePost(ch.Delete, freshCard, cookie)); l != "/vault?tab=characters" {
		t.Errorf("trashing an unused vaulted character → %q, want /vault?tab=characters", l)
	}
	if _, err := db.GetCharacterCard(f.db, nil, freshCard); err == nil {
		t.Error("freshCard should have been deleted")
	}
}
