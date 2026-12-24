package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/airena"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

func TestLocalizedContextTrimNotice(t *testing.T) {
	for _, tc := range []struct {
		count int
		over  bool
		want  string
	}{
		{0, false, ""},
		{1, false, "Un message antérieur"},
		{2, false, "2 messages antérieurs"},
		{0, true, "Les informations sur les personnages"},
		{1, true, "le message précédent"},
		{2, true, "retrait de 2 messages"},
	} {
		w := httptest.NewRecorder()
		if err := ContextTrimNotice(tc.count, tc.over, false).Render(i18n.WithLang(t.Context(), "fr"), w); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		if !strings.Contains(body, tc.want) || strings.Contains(body, `href="/settings"`) != (tc.want != "") || strings.Contains(body, "{{") {
			t.Errorf("count %d, over budget %t: %s", tc.count, tc.over, body)
		}
	}
}

func TestLocalizedImagePresetNotice(t *testing.T) {
	for _, tc := range []struct {
		preset db.ImagePreset
		want   string
	}{
		{db.ImagePreset{}, "Aucun préréglage sélectionné"},
		{db.ImagePreset{Name: "<script>"}, "&lt;script&gt;"},
		{db.ImagePreset{Name: "<script>", BackendProfileID: 1}, "sélectionne le modèle de génération"},
	} {
		w := httptest.NewRecorder()
		f := ImageGenForm{Profiles: []db.BackendProfile{{ID: 1}}}
		if err := imageGenModal(1, f, tc.preset).Render(i18n.WithLang(t.Context(), "fr"), w); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		if !strings.Contains(body, tc.want) || !strings.Contains(body, `<a href="/settings">réglages</a>`) || strings.Contains(body, "<script>") ||
			(tc.preset.BackendProfileID == 0 && strings.Contains(body, "sélectionne le modèle de génération")) {
			t.Errorf("preset %+v: %s", tc.preset, body)
		}
	}
}

func TestLocalizedChatAndWorldCounts(t *testing.T) {
	ctx := i18n.WithLang(t.Context(), "fr")
	for _, tc := range []struct {
		count   int
		entries string
		keys    string
		chats   string
	}{
		{1, "1 entrée", "1 clé", "Une discussion utilise"},
		{2, "2 entrées", "2 clés", "2 discussions utilisent"},
	} {
		if got := entryCountLabel(ctx, tc.count); got != tc.entries {
			t.Errorf("entries: got %q, want %q", got, tc.entries)
		}
		if got := keyCountLabel(ctx, tc.count); got != tc.keys {
			t.Errorf("keys: got %q, want %q", got, tc.keys)
		}
		w := httptest.NewRecorder()
		component := DeleteConfirmPage("worlds", "Monde", "/world/1/delete", "/world", make([]db.SessionRef, tc.count))
		if err := component.Render(ctx, w); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(w.Body.String(), tc.chats) {
			t.Errorf("missing %q", tc.chats)
		}
	}
}

func TestProfileTestLocalizedError(t *testing.T) {
	form := url.Values{"base_url": {"http://<backend>:port"}}
	r := httptest.NewRequest(http.MethodPost, "/settings/backend-profiles/test", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	(SettingsHandlers{}).ProfileTest(w, r.WithContext(i18n.WithLang(r.Context(), "fr")))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "Le test de connexion a échoué.") ||
		!strings.Contains(body, `<small class="technical-details">Détails :`) ||
		!strings.Contains(body, "&lt;backend&gt;") || strings.Contains(body, "<backend>") || strings.Contains(body, "hx-swap-oob") {
		t.Fatalf("status %d: %s", w.Code, body)
	}
}

func TestLocalizedAIrenaRunDetails(t *testing.T) {
	t.Chdir("../..")
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec("DELETE FROM backend_profiles"); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"failed", "done"} {
		id, err := db.CreateRun(d, db.Run{ScenarioID: "test", Language: "xx", ContextSize: 4096})
		if err != nil {
			t.Fatal(err)
		}
		var runError string
		want := []string{"4K · XX ·"}
		if status == "failed" {
			runError = "<run error>"
			want = append(want, "Détails : &lt;run error&gt;")
		}
		if err := db.FinishRun(d, id, status, runError, nil); err != nil {
			t.Fatal(err)
		}
		if status == "done" {
			if err := db.SaveJudgement(d, id, airena.Judgement{Profile: "Judge", Model: "Test", Error: "<judge error>"}); err != nil {
				t.Fatal(err)
			}
			want = append(want, "L’évaluation a échoué.", "Détails : &lt;judge error&gt;")
		}
		r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/airena/runs/%d", id), nil)
		r.SetPathValue("id", fmt.Sprint(id))
		w := httptest.NewRecorder()
		(SettingsHandlers{DB: d}).AIrenaRun(w, r.WithContext(i18n.WithLang(r.Context(), "fr")))
		body := strings.Join(strings.Fields(w.Body.String()), " ")
		for _, snippet := range want {
			if !strings.Contains(body, strings.Join(strings.Fields(snippet), " ")) {
				t.Errorf("%s run: missing %q", status, snippet)
			}
		}
		if w.Code != http.StatusOK || strings.Contains(body, "[arena.xx]") {
			t.Fatalf("status %d: %s", w.Code, body)
		}
	}
}

func TestLocalizedAccessibleCounts(t *testing.T) {
	for _, lang := range []struct {
		code, chats, score, accept, dismiss string
	}{
		{"en", "Visible chats using this item: 1. In the vault: 2.", "Score: 4.5 / 10", "Accept: Quests, Find &amp; return", "Dismiss: Quests, Find &amp; return"},
		{"fr", "Discussions visibles utilisant cet élément : 1. Dans le coffre : 2.", "Note : 4.5 / 10", "Accepter : Quêtes, Find &amp; return", "Ignorer : Quêtes, Find &amp; return"},
	} {
		t.Run(lang.code, func(t *testing.T) {
			ctx := i18n.WithLang(t.Context(), lang.code)
			w := httptest.NewRecorder()
			if err := chatCountBadge(1, 2).Render(ctx, w); err != nil {
				t.Fatal(err)
			}
			if err := arenaBar(4.5, 10).Render(ctx, w); err != nil {
				t.Fatal(err)
			}
			s := db.Session{GameStateSuggestions: []db.StateChange{
				{Op: "add", Category: "quests", StateEntry: db.StateEntry{Name: "Find & return"}},
			}}
			if err := gameSuggestions(s, false, false).Render(ctx, w); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				`class="visually-hidden">` + lang.chats + "</span>",
				`role="img" aria-label="` + lang.score + `"`,
				`aria-label="` + lang.accept + `"`,
				`aria-label="` + lang.dismiss + `"`,
			} {
				if !strings.Contains(w.Body.String(), want) {
					t.Errorf("missing %q", want)
				}
			}
		})
	}
}
