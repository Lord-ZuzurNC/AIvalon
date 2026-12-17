package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/comfy"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
)

func imageInstallFixture(t *testing.T) SettingsHandlers {
	t.Helper()
	models, err := imagegen.LoadImageCatalogue("../../web/static/models/image-catalogue.json")
	if err != nil {
		t.Fatal(err)
	}
	h := SettingsHandlers{DB: newFixture(t).db, ImageInstall: &ImageInstallSettings{
		Dir: t.TempDir(), Models: models, runner: imageInstallTestRunner{},
		detect: func() machine.Specs { return machine.Specs{GPU: "NVIDIA GeForce", VRAMGB: 12} },
	}}
	return h
}

func TestImageTabShowsRecommendedModelForTier(t *testing.T) {
	h := imageInstallFixture(t)
	page := get(h.List, "/settings?tab=image", nil, nil).Body.String()
	for _, want := range []string{
		`data-tab-target="image" aria-controls="settings-panel-image" aria-selected="true" tabindex="0"`,
		"NVIDIA GeForce", "12 GB", "Medium", `value="nvidia" selected`,
		`value="juggernaut-xl-v2-medium" checked`, "Juggernaut XL V2", "creativeml-openrail-m",
		"16.9 GB", "Internet", "may take a while",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	w := get(h.ImageInstallProgress, "/settings/image/progress?backend=cpu", nil, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `value="cyberrealistic-final-cpu" checked`) ||
		strings.Contains(w.Body.String(), "Juggernaut") {
		t.Errorf("CPU override returned %d and %s", w.Code, w.Body)
	}
}

func TestInstallSeedsOneProfilePerModel(t *testing.T) {
	h := imageInstallFixture(t)
	writeImageInstallState(t, h.ImageInstall.Dir, false, "")
	for i, model := range imagegen.ModelsFor(h.ImageInstall.Models, imagegen.TierMedium) {
		handler, path := h.InstallImage, "/settings/image/install"
		if i > 0 {
			handler, path = h.AddImageModel, "/settings/image/models"
		}
		form := "backend=nvidia&model=" + model.ID
		w := imageInstallPost(handler, path, "", form)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("install %s returned %d: %s", model.ID, w.Code, w.Body)
		}
		waitForImageInstall(t)
		profiles, err := db.ListBackendProfiles(h.DB)
		if err != nil {
			t.Fatal(err)
		}
		profiles = imageProfiles(profiles)
		if len(profiles) != i+1 {
			t.Fatalf("profiles after installing %s: %+v", model.ID, profiles)
		}
		var found bool
		for _, p := range profiles {
			if p.Model == model.File {
				found = p.Name == model.Name+" (local)" && p.Kind == "image" && p.Provider == "comfyui" && p.BaseURL == ""
			}
		}
		if !found {
			t.Errorf("missing local profile for %s: %+v", model.ID, profiles)
		}
		w = get(h.ImageInstallProgress, "/settings/image/progress", nil, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Installation complete.") {
			t.Errorf("progress returned %d: %s", w.Code, w.Body)
		}
	}
}

func TestDeleteModelRemovesProfile(t *testing.T) {
	h := imageInstallFixture(t)
	model := imagegen.ModelsFor(h.ImageInstall.Models, imagegen.TierMedium)[0]
	writeImageInstallState(t, h.ImageInstall.Dir, true, model.ID)
	file := filepath.Join(h.ImageInstall.Dir, "models", "checkpoints", model.File)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file+".part", []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if page := get(h.List, imageSettingsURL, nil, nil).Body.String(); strings.Contains(page, "Installed models") {
		t.Fatal("a partial checkpoint was shown as installed")
	}
	if err := os.WriteFile(file, []byte("checkpoint"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []db.BackendProfile{
		{Name: model.Name + " (local)", Kind: "image", Provider: "comfyui", Model: model.File},
		{Name: "Forge", Kind: "image", Provider: "a1111", Model: model.File},
	} {
		if _, err := db.CreateBackendProfile(h.DB, p); err != nil {
			t.Fatal(err)
		}
	}
	w := imageInstallPost(h.DeleteImageModel, "/settings/image/models/"+model.ID+"/delete", model.ID, "")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("delete returned %d: %s", w.Code, w.Body)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("checkpoint after delete: %v", err)
	}
	profiles, err := db.ListBackendProfiles(h.DB)
	if err != nil {
		t.Fatal(err)
	}
	if profiles = imageProfiles(profiles); len(profiles) != 1 || profiles[0].Name != "Forge" {
		t.Fatalf("image profiles after delete: %+v", profiles)
	}
	state, err := comfy.ReadInstallation(h.ImageInstall.Dir)
	if err != nil || len(state.InstalledModels) != 0 {
		t.Fatalf("installation after deleting model: %+v, %v", state, err)
	}

	stopped := false
	h.ImageInstall.StopSidecar = func() {
		stopped = true
		if _, err := os.Stat(filepath.Join(h.ImageInstall.Dir, "state.json")); err != nil {
			t.Errorf("state was removed before the sidecar stopped: %v", err)
		}
	}
	w = imageInstallPost(h.RemoveImageInstall, "/settings/image/remove", "", "")
	if w.Code != http.StatusOK || stopped || !strings.Contains(w.Body.String(), `name="confirm" value="1"`) {
		t.Fatalf("unconfirmed removal returned %d, stopped=%t", w.Code, stopped)
	}
	w = imageInstallPost(h.RemoveImageInstall, "/settings/image/remove", "", "confirm=1")
	if w.Code != http.StatusSeeOther || !stopped {
		t.Fatalf("confirmed removal returned %d, stopped=%t", w.Code, stopped)
	}
	if _, err := os.Stat(h.ImageInstall.Dir); !os.IsNotExist(err) {
		t.Fatalf("installation directory after remove: %v", err)
	}
}

func TestImageTabFrenchFits(t *testing.T) {
	h := imageInstallFixture(t)
	r := httptest.NewRequest(http.MethodGet, "/settings?tab=image", nil)
	r = r.WithContext(i18n.WithLang(r.Context(), "fr"))
	w := httptest.NewRecorder()
	h.List(w, r)
	page := w.Body.String()
	for _, want := range []string{
		"Machine détectée", "Niveau moyen", "Modèle recommandé", "Licence",
		"Téléchargement estimé", "16,9 Go", "Installer la génération d’images",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing French label %q", want)
		}
	}
	if strings.Contains(page, "[image_settings.") || strings.Contains(page, "[settings.tab_image") {
		t.Error("Image tab rendered a missing translation key")
	}
}

type imageInstallTestRunner struct{}

func (imageInstallTestRunner) Run(context.Context, string, []string, string, ...string) error {
	return nil
}

func (imageInstallTestRunner) Download(_ context.Context, _, dest, _ string, _ func(int64, int64)) error {
	return os.WriteFile(dest, []byte("checkpoint"), 0600)
}

func (imageInstallTestRunner) FreeBytes(string) (uint64, error) { return 100e9, nil }

func writeImageInstallState(t *testing.T, dir string, ready bool, model string) {
	t.Helper()
	state := fmt.Sprintf(`{"uv_version":%q,"comfy_tag":%q,"python_version":%q,"backend":"nvidia","completed":{"space":true,"uv":true,"python":true,"comfyui":true,"torch":true,"requirements":true,"model":%t,"smoke":%t},"installed_models":[%q]}`,
		comfy.UVVersion, comfy.ComfyTag, comfy.PythonVersion, ready, ready, model)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(state), 0600); err != nil {
		t.Fatal(err)
	}
}

func imageInstallPost(handler http.HandlerFunc, path, id, form string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func waitForImageInstall(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if progress, started := comfy.InstallStatus(); started && progress.Finished {
			if progress.Err != "" {
				t.Fatal(progress.Err)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("installation did not finish")
}
