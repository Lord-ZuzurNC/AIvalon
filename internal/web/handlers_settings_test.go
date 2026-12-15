package web

import (
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/catalogue"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

func TestProfileGenerationSettings(t *testing.T) {
	r := httptest.NewRequest("POST", "/", strings.NewReader("temperature=&top_p=0.9&top_k=0&min_p=0.05&repeat_penalty=1.05&max_tokens=512&context_size=8192"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	profile := profileFromForm(r, db.BackendProfile{ModelParams: map[string]float64{"temperature": 0.5}})
	want := map[string]float64{"top_p": 0.9, "top_k": 0, "min_p": 0.05, "repeat_penalty": 1.05, "max_tokens": 512, "context_size": 8192}
	if !maps.Equal(profile.ModelParams, want) {
		t.Fatalf("saved params: %v", profile.ModelParams)
	}
	for _, tc := range []struct {
		editing *db.BackendProfile
		values  map[string]string
	}{
		{nil, map[string]string{"temperature": "0.85", "top_p": "0.95", "top_k": "40", "min_p": "0.05", "repeat_penalty": "1.05", "max_tokens": "", "context_size": ""}},
		{&profile, map[string]string{"temperature": "", "top_k": "0", "context_size": "8192", "max_tokens": "512"}},
	} {
		var html strings.Builder
		if err := backendProfileForm(tc.editing).Render(t.Context(), &html); err != nil {
			t.Fatal(err)
		}
		for key, value := range tc.values {
			if !strings.Contains(html.String(), `name="`+key+`" value="`+value+`"`) {
				t.Errorf("editing=%t: expected %s=%q", tc.editing != nil, key, value)
			}
		}
	}
}

func TestModelCard(t *testing.T) {
	c, err := catalogue.Load("../../web/static/models/catalogue.json")
	if err != nil {
		t.Fatal(err)
	}
	h := SettingsHandlers{Catalogue: c}
	for _, name := range []string{"unknown", "Rocinante-X-12B-v1b-Q4_K_M.gguf", "Rocinante-X-12B-v1-F16"} {
		w := httptest.NewRecorder()
		h.ModelCard(w, httptest.NewRequest("GET", "/settings/model-card?model="+name, nil))
		body := w.Body.String()
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		if name == "unknown" {
			if body != "" {
				t.Errorf("unexpected card %s", body)
			}
			continue
		}
		for _, want := range []string{"Rocinante X 12B v1", "Q4_K_M", "7.48", "≈", "Use recommended settings", "data-settings=", "temperature", "top_p", "top_k", "min_p", "repeat_penalty", "max_tokens", "context_size", "16384", "1024"} {
			if !strings.Contains(body, want) {
				t.Errorf("missing %s in %s", want, body)
			}
		}
	}
}

func TestModelCatalogue(t *testing.T) {
	c, err := catalogue.Load("../../web/static/models/catalogue.json")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	// Ignore default profiles seeded by migrations.
	if _, err := sqlDB.Exec("DELETE FROM backend_profiles"); err != nil {
		t.Fatal(err)
	}
	h := SettingsHandlers{DB: sqlDB, Catalogue: c, ModelsDir: t.TempDir()}
	for _, file := range []string{"rocinante-x-12b-v1-Q5_K_M.gguf", "rocinante-x-12b-v1-Q4_K_M.gguf", "cydonia-24b-v4.1.txt"} {
		if err := os.WriteFile(filepath.Join(h.ModelsDir, file), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.CreateBackendProfile(sqlDB, db.BackendProfile{Name: "Local", Kind: "llm", BaseURL: "http://backend.test", Model: "stheno-3.4-8b-Q6_K"}); err != nil {
		t.Fatal(err)
	}
	page := func(query string) string {
		w := httptest.NewRecorder()
		h.ModelCatalogue(w, httptest.NewRequest("GET", "/settings/models"+query, nil))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		return w.Body.String()
	}
	body := page("")
	for _, m := range c.Models {
		if !strings.Contains(body, m.Name) || !strings.Contains(body, m.GGUFRepository) {
			t.Errorf("missing %s", m.Name)
		}
	}
	for _, want := range []string{"Installed: Q4_K_M, Q5_K_M", "Installed: Q6_K"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	for query, want := range map[string]string{"?vram=6.5": "2 of 4 models", "?tag=large": "1 of 4 models", "?installed=1": "2 of 4 models", "?installed=1&tag=small&vram=6.5": "1 of 4 models"} {
		if !strings.Contains(page(query), want) {
			t.Errorf("%s: expected %s", query, want)
		}
	}
	h.ModelsDir = filepath.Join(h.ModelsDir, "missing")
	if !strings.Contains(page("?installed=1"), "Installed: Q6_K") {
		t.Error("missing profile-only match")
	}
}
