package web

import (
	"maps"
	"net/http/httptest"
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
