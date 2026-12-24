package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

func TestWorldLocalizedTriggerStrategies(t *testing.T) {
	f := newFixture(t)
	for _, strategy := range []string{"selective", "constant", "legacy"} {
		if _, err := db.CreateLorebookEntry(f.db, nil, db.LorebookEntry{LorebookID: f.lorebook, TriggerStrategy: strategy, Content: strategy}); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/world/%d", f.lorebook), nil)
	r.SetPathValue("id", fmt.Sprint(f.lorebook))
	r.Header.Set("HX-Request", "true")
	r = r.WithContext(i18n.WithLang(r.Context(), "fr"))
	w := httptest.NewRecorder()
	WorldHandlers{DB: f.db}.Show(w, r)
	for _, want := range []string{"<td>Sélectif</td>", "<td>Permanent</td>", "<td>legacy</td>"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("missing %q (status %d)", want, w.Code)
		}
	}
}

func TestLocalizedInvalidIDs(t *testing.T) {
	f := newFixture(t)
	world := WorldHandlers{DB: f.db}
	settings := SettingsHandlers{DB: f.db}
	for _, tt := range []struct {
		name, id, entryID string
		handler           http.HandlerFunc
		status            int
	}{
		{"world fragment", "bad", "", world.Show, http.StatusNotFound},
		{"world entry", fmt.Sprint(f.lorebook), "bad", world.EntryEditForm, http.StatusBadRequest},
		{"profile ping", "bad", "", settings.ProfilePing, http.StatusBadRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("HX-Request", "true")
			r.SetPathValue("id", tt.id)
			r.SetPathValue("entryID", tt.entryID)
			r = r.WithContext(i18n.WithLang(r.Context(), "fr"))
			w := httptest.NewRecorder()
			tt.handler(w, r)
			if w.Code != tt.status || w.Body.String() != "Identifiant invalide.\n" {
				t.Errorf("got %d %q, want %d with French message", w.Code, w.Body.String(), tt.status)
			}
		})
	}
}
