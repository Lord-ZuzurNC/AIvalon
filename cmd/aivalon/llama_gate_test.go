package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

func TestSidecarGateLocalizedResponses(t *testing.T) {
	reg, err := i18n.LoadDir("../../web/static/i18n")
	if err != nil {
		t.Fatal(err)
	}
	previous := i18n.Default()
	i18n.SetDefault(reg)
	t.Cleanup(func() { i18n.SetDefault(previous) })

	tests := []struct {
		name, message, refresh string
		failed, hx             bool
	}{
		{"loading page", "Démarrage du modèle d’IA local…", "1", false, false},
		{"loading htmx", "Démarrage du modèle d’IA local…", "", false, true},
		{"failed page", "Le modèle d’IA local n’a pas pu démarrer.", "", true, false},
		{"failed htmx", "Le modèle d’IA local n’a pas pu démarrer.", "", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &sidecar{}
			if tt.failed {
				s.fail("debug <detail>")
			}
			gate := s.gate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Fatal("request passed the gate")
			}))
			r := httptest.NewRequest(http.MethodGet, "/settings", nil)
			r = r.WithContext(i18n.WithLang(r.Context(), "fr"))
			if tt.hx {
				r.Header.Set("HX-Request", "true")
			}
			w := httptest.NewRecorder()
			gate.ServeHTTP(w, r)
			if w.Code != http.StatusServiceUnavailable || w.Header().Get("Refresh") != tt.refresh ||
				w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status %d, headers %v", w.Code, w.Header())
			}
			body := w.Body.String()
			if tt.hx {
				if body != tt.message+"\n" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
					t.Errorf("unexpected htmx response %q (%v)", body, w.Header())
				}
			} else {
				if !strings.Contains(body, tt.message) || !strings.Contains(body, `<html lang="fr"`) ||
					!strings.Contains(body, `class="loading-screen"`) {
					t.Errorf("unexpected startup page %q", body)
				}
				if tt.failed && (!strings.Contains(body, "debug &lt;detail&gt;") || strings.Contains(body, "loading-dots")) {
					t.Errorf("unexpected failure details %q", body)
				}
			}
		})
	}
}
