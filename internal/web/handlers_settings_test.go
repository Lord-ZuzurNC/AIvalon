package web

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/catalogue"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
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

func TestContextBudgetInvalid(t *testing.T) {
	f := newFixture(t)
	h := SettingsHandlers{DB: f.db}
	before, err := db.GetAppSettings(f.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "-1", "3.5", "99999999999999999999"} {
		t.Run(value, func(t *testing.T) {
			form := url.Values{"context_budget_chars": {value}}
			r := httptest.NewRequest(http.MethodPost, "/settings/context-budget", strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r = r.WithContext(i18n.WithLang(r.Context(), "fr"))
			w := httptest.NewRecorder()
			h.ContextBudgetUpdate(w, r)
			if w.Code != http.StatusBadRequest || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
				t.Fatalf("status %d, Content-Type %q", w.Code, w.Header().Get("Content-Type"))
			}
			for _, want := range []string{
				`data-tab-target="prompt" aria-controls="settings-panel-prompt" aria-selected="true" tabindex="0"`,
				`step="1" inputmode="numeric" required`,
				"Saisissez un nombre entier positif ou nul.",
			} {
				if !strings.Contains(w.Body.String(), want) {
					t.Errorf("missing %q", want)
				}
			}
			got, err := db.GetAppSettings(f.db)
			if err != nil || got.ContextBudgetChars != before.ContextBudgetChars {
				t.Fatalf("context budget changed to %d, error %v", got.ContextBudgetChars, err)
			}
		})
	}
}

func TestSettingsSaveReturnsToTab(t *testing.T) {
	f := newFixture(t)
	h := SettingsHandlers{DB: f.db}
	tests := []struct {
		path, tab string
		handler   http.HandlerFunc
		form      url.Values
	}{
		{"/settings/system-prompt", "prompt", h.SystemPromptUpdate, url.Values{"system_prompt_template": {"Custom"}}},
		{"/settings/system-prompt/reset", "prompt", h.SystemPromptReset, url.Values{"confirm": {"1"}}},
		{"/settings/context-budget", "prompt", h.ContextBudgetUpdate, url.Values{"context_budget_chars": {"1234"}}},
		{"/settings/import-whitelist", "imports", h.ImportWhitelistUpdate, url.Values{"png_import_whitelist": {"example.org"}}},
		{"/settings/language", "image-presets", h.LanguageUpdate, url.Values{"lang": {"fr"}, "redirect": {"/settings?tab=image-presets"}}},
		{"/settings/language", "profiles", h.LanguageUpdate, url.Values{"lang": {"fr"}, "redirect": {"/settings"}}},
	}
	for _, tt := range tests {
		t.Run(tt.path+"/"+tt.tab, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			tt.handler(w, r)
			target := w.Header().Get("Location")
			if want := "/settings?tab=" + tt.tab + "&saved=1"; w.Code != http.StatusSeeOther || target != want {
				t.Fatalf("status %d, Location %q, want %q", w.Code, target, want)
			}
			r = httptest.NewRequest(http.MethodGet, target, nil)
			r = r.WithContext(i18n.WithLang(r.Context(), "fr"))
			w = httptest.NewRecorder()
			h.List(w, r)
			selected := fmt.Sprintf(`id="settings-tab-%[1]s" data-tab-target="%[1]s" aria-controls="settings-panel-%[1]s" aria-selected="true" tabindex="0"`, tt.tab)
			panel := fmt.Sprintf(`id="settings-panel-%[1]s" aria-labelledby="settings-tab-%[1]s" tabindex="0">`, tt.tab)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), selected) || !strings.Contains(w.Body.String(), panel) ||
				strings.Count(w.Body.String(), `aria-selected="true" tabindex="0"`) != 1 ||
				!strings.Contains(w.Body.String(), `<p role="status">Enregistré</p>`) {
				t.Fatalf("settings did not show %s and a saved status", selected)
			}
		})
	}
	got, err := db.GetAppSettings(f.db)
	if err != nil || got.ContextBudgetChars != 1234 || got.SystemPromptTemplate != db.DefaultSystemPromptTemplate ||
		strings.Join(got.PNGImportWhitelist, ",") != "example.org" || got.Language != "fr" {
		t.Fatalf("saved settings = %+v, error %v", got, err)
	}

	r := httptest.NewRequest(http.MethodPost, "/settings/language", strings.NewReader("lang=en&redirect=%2Fchat%2F12%3Ftest%3D1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.LanguageUpdate(w, r)
	if got := w.Header().Get("Location"); w.Code != http.StatusSeeOther || got != "/chat/12?test=1" {
		t.Errorf("language switch from chat returned %d to %q", w.Code, got)
	}
}

func TestSystemPromptResetConfirmation(t *testing.T) {
	f := newFixture(t)
	h := SettingsHandlers{DB: f.db}
	post := func(handler http.HandlerFunc, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	const path = "/settings/system-prompt/reset"
	post(h.SystemPromptUpdate, "/settings/system-prompt", "system_prompt_template=Custom")
	page := get(h.List, "/settings?tab=prompt", nil, nil).Body.String()
	for _, want := range []string{
		`data-open-dialog="reset-prompt-dialog"`,
		`id="reset-prompt-dialog"`,
		`autofocus data-close-dialog`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("settings page missing %q", want)
		}
	}
	w := post(h.SystemPromptReset, path, "")
	for _, want := range []string{
		`data-cancel-href="/settings?tab=prompt"`,
		`action="/settings/system-prompt/reset"`,
		`name="confirm" value="1"`,
	} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Errorf("unconfirmed reset status %d, missing %q", w.Code, want)
		}
	}
	if got, err := db.GetAppSettings(f.db); err != nil || got.SystemPromptTemplate != "Custom" {
		t.Fatalf("unconfirmed reset changed the prompt to %q, error %v", got.SystemPromptTemplate, err)
	}
	w = post(h.SystemPromptReset, path, "confirm=1")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings?tab=prompt&saved=1" {
		t.Fatalf("confirmed reset returned %d to %q", w.Code, w.Header().Get("Location"))
	}
	if got, err := db.GetAppSettings(f.db); err != nil || got.SystemPromptTemplate != db.DefaultSystemPromptTemplate {
		t.Fatalf("confirmed reset left prompt %q, error %v", got.SystemPromptTemplate, err)
	}
}

func TestCreateImageProfileWithComfyProvider(t *testing.T) {
	f := newFixture(t)
	h := SettingsHandlers{DB: f.db}
	form := url.Values{
		"name": {"ComfyUI (local)"}, "kind": {"image"}, "base_url": {"http://127.0.0.1:8188"}, "provider": {"comfyui"},
	}
	req := httptest.NewRequest(http.MethodPost, "/settings/backend-profiles", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.Create(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/settings" {
		t.Fatalf("create status %d, response %s", w.Code, w.Body)
	}

	var id int64
	if err := f.db.QueryRow("SELECT id FROM backend_profiles WHERE name = ?", form.Get("name")).Scan(&id); err != nil {
		t.Fatal(err)
	}
	profile, err := db.GetBackendProfile(f.db, id)
	if err != nil {
		t.Fatal(err)
	}
	if profile.Kind != "image" || profile.Provider != "comfyui" {
		t.Fatalf("saved profile = %+v", profile)
	}

	path := fmt.Sprintf("/settings/backend-profiles/%d", id)
	req = httptest.NewRequest(http.MethodGet, path, nil)
	req.SetPathValue("id", fmt.Sprint(id))
	w = httptest.NewRecorder()
	h.EditForm(w, req)
	for _, want := range []string{`<select name="provider">`, `value="comfyui" selected`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("profile edit form missing %q", want)
		}
	}

	form.Set("provider", "a1111")
	req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetPathValue("id", fmt.Sprint(id))
	w = httptest.NewRecorder()
	h.Update(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("update status %d, response %s", w.Code, w.Body)
	}
	profile, err = db.GetBackendProfile(f.db, id)
	if err != nil || profile.Provider != "a1111" {
		t.Fatalf("updated provider = %q, error = %v", profile.Provider, err)
	}
}
