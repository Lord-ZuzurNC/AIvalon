package web

import (
	"maps"
	"net/http/httptest"
	"strings"
	"testing"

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
