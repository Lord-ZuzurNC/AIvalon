package web

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Lord-ZuzurNC/AIvalon/internal/comfy"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
)

const imageSettingsURL = "/settings?tab=image"

type ImageInstallSettings struct {
	Dir         string
	Models      []imagegen.ImageModel
	StopSidecar func()

	mu     sync.Mutex
	detect func() machine.Specs
	runner comfy.Runner
}

var imageBackends = []imagegen.GPUBackend{
	imagegen.BackendNVIDIA, imagegen.BackendAMD, imagegen.BackendIntel, imagegen.BackendCPU,
}

type imageInstallView struct {
	specs              machine.Specs
	backend            imagegen.GPUBackend
	tier               imagegen.Tier
	options, installed []imagegen.ImageModel
	progress           comfy.InstallProgress
	errKey             string
	busy, showFinished bool
	hasState, ready    bool
	engineInstalled    bool
}

func (cfg *ImageInstallSettings) specs() machine.Specs {
	if cfg.detect != nil {
		return cfg.detect()
	}
	return machine.Detect()
}

func (h SettingsHandlers) imageInstallView(backend imagegen.GPUBackend, showFinished bool) imageInstallView {
	cfg := h.ImageInstall
	switch {
	case DemoMode:
		return imageInstallView{errKey: "image.demo_disabled"}
	case cfg == nil || cfg.Dir == "" || len(cfg.Models) == 0:
		return imageInstallView{errKey: "image_settings.unavailable"}
	}
	progress, started := comfy.InstallStatus()
	v := imageInstallView{
		specs: cfg.specs(), progress: progress, busy: started && !progress.Finished,
		showFinished: started && progress.Finished && showFinished,
	}
	if v.busy {
		return v
	}
	state, err := comfy.ReadInstallation(cfg.Dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("image installation state: %v", err)
		v.errKey = "image_settings.state_error"
		return v
	}
	v.hasState = err == nil
	v.ready, v.engineInstalled = state.Ready, state.EngineInstalled
	v.backend = state.Backend
	if !v.hasState {
		v.backend = backend
		if !slices.Contains(imageBackends, v.backend) {
			v.backend = imagegen.DetectBackend(v.specs)
		}
	}
	v.tier = imagegen.TierFor(v.specs, v.backend)
	v.options = imagegen.ModelsFor(cfg.Models, v.tier)

	for _, model := range cfg.Models {
		if slices.Contains(state.InstalledModels, model.ID) && checkpointExists(cfg.Dir, model) {
			v.installed = append(v.installed, model)
		}
	}
	if v.ready && len(v.installed) > 0 {
		profiles, err := db.ListBackendProfiles(h.DB)
		if err != nil {
			log.Printf("image installation profiles: %v", err)
			v.errKey = "image_settings.state_error"
			return v
		}
		v.options = slices.DeleteFunc(v.options, func(model imagegen.ImageModel) bool {
			return slices.ContainsFunc(v.installed, func(installed imagegen.ImageModel) bool {
				return installed.File == model.File
			}) && slices.ContainsFunc(profiles, func(p db.BackendProfile) bool {
				return localImageProfile(p, model.File)
			})
		})
	}
	return v
}

func (h SettingsHandlers) ImageInstallProgress(w http.ResponseWriter, r *http.Request) {
	backend := imagegen.GPUBackend(r.URL.Query().Get("backend"))
	v := h.imageInstallView(backend, true)
	if backend == "" {
		render(w, r, imageInstallPanel(v))
		return
	}
	if v.busy {
		http.Error(w, i18n.T(r.Context(), "image_settings.install_busy"), http.StatusConflict)
		return
	}
	if v.errKey != "" {
		http.Error(w, i18n.T(r.Context(), v.errKey), http.StatusServiceUnavailable)
		return
	}
	render(w, r, imageModelChoices(v))
}

func (h SettingsHandlers) InstallImage(w http.ResponseWriter, r *http.Request) {
	h.startImageInstall(w, r, false)
}

func (h SettingsHandlers) AddImageModel(w http.ResponseWriter, r *http.Request) {
	h.startImageInstall(w, r, true)
}

func (h SettingsHandlers) startImageInstall(w http.ResponseWriter, r *http.Request, adding bool) {
	cfg, ok := h.imageInstallMutation(w, r)
	if !ok {
		return
	}
	defer cfg.mu.Unlock()

	state, err := comfy.ReadInstallation(cfg.Dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		h.imageMutationError(w, r, err)
		return
	}
	backend := imagegen.GPUBackend(r.PostFormValue("backend"))
	if adding {
		backend = state.Backend
	}
	specs := cfg.specs()
	tier := imagegen.TierFor(specs, backend)
	models := imagegen.ModelsFor(cfg.Models, tier)
	idx := slices.IndexFunc(models, func(m imagegen.ImageModel) bool { return m.ID == r.PostFormValue("model") })
	if idx < 0 || !slices.Contains(imageBackends, backend) || (state.Backend != "" && state.Backend != backend) ||
		adding != state.Ready {
		http.Error(w, i18n.T(r.Context(), "image_settings.invalid_selection"), http.StatusBadRequest)
		return
	}
	model := models[idx]
	// Catalogue entries in different tiers can share the same checkpoint.
	// Keep the installed ID when retrying an install after hardware changes.
	for _, installed := range cfg.Models {
		if installed.File == model.File && slices.Contains(state.InstalledModels, installed.ID) {
			model = installed
			break
		}
	}
	err = comfy.StartInstall(comfy.Installer{
		Dir: cfg.Dir, Backend: backend, Model: model, Runner: cfg.runner,
		OnSuccess: h.seedImageProfiles,
	})
	if err != nil {
		http.Error(w, i18n.T(r.Context(), "image_settings.install_busy"), http.StatusConflict)
		return
	}
	http.Redirect(w, r, imageSettingsURL+"&install=1", http.StatusSeeOther)
}

func (h SettingsHandlers) seedImageProfiles() error {
	cfg := h.ImageInstall
	state, err := comfy.ReadInstallation(cfg.Dir)
	if err != nil {
		return err
	}
	profiles, err := db.ListBackendProfiles(h.DB)
	if err != nil {
		return err
	}
	for _, m := range cfg.Models {
		if !slices.Contains(state.InstalledModels, m.ID) || !checkpointExists(cfg.Dir, m) ||
			slices.ContainsFunc(profiles, func(p db.BackendProfile) bool { return localImageProfile(p, m.File) }) {
			continue
		}
		p := db.BackendProfile{Name: m.Name + " (local)", Kind: "image", Provider: "comfyui", Model: m.File}
		if _, err := db.CreateBackendProfile(h.DB, p); err != nil {
			return err
		}
		profiles = append(profiles, p)
	}
	return nil
}

func checkpointExists(dir string, model imagegen.ImageModel) bool {
	info, err := os.Stat(filepath.Join(dir, "models", "checkpoints", model.File))
	return err == nil && info.Mode().IsRegular()
}

func localImageProfile(p db.BackendProfile, file string) bool {
	return p.Kind == "image" && p.Provider == "comfyui" && p.BaseURL == "" && p.Model == file
}

func (h SettingsHandlers) DeleteImageModel(w http.ResponseWriter, r *http.Request) {
	h.removeImageInstall(w, r, false)
}

func (h SettingsHandlers) RemoveImageInstall(w http.ResponseWriter, r *http.Request) {
	h.removeImageInstall(w, r, true)
}

func (h SettingsHandlers) removeImageInstall(w http.ResponseWriter, r *http.Request, all bool) {
	cfg, ok := h.imageInstallMutation(w, r)
	if !ok {
		return
	}
	defer cfg.mu.Unlock()
	if all && r.PostFormValue("confirm") != "1" {
		render(w, r, removeImageInstallConfirmPage())
		return
	}
	state, err := comfy.ReadInstallation(cfg.Dir)
	if err != nil {
		h.imageMutationError(w, r, err)
		return
	}
	var models []imagegen.ImageModel
	for _, model := range cfg.Models {
		if (all || model.ID == r.PathValue("id")) && slices.Contains(state.InstalledModels, model.ID) {
			models = append(models, model)
		}
	}
	if !all && len(models) == 0 {
		http.Error(w, i18n.T(r.Context(), "image_settings.invalid_selection"), http.StatusNotFound)
		return
	}
	release, ok := gpulock.TryExclusive()
	if !ok {
		http.Error(w, i18n.T(r.Context(), "image.busy"), http.StatusConflict)
		return
	}
	defer release()

	tx, err := h.DB.Begin()
	if err != nil {
		h.imageMutationError(w, r, err)
		return
	}
	defer tx.Rollback()
	for _, model := range models {
		if _, err = tx.Exec(`DELETE FROM backend_profiles WHERE kind = 'image' AND provider = 'comfyui' AND base_url = '' AND model = ?`, model.File); err != nil {
			h.imageMutationError(w, r, err)
			return
		}
	}

	if cfg.StopSidecar != nil {
		cfg.StopSidecar()
	}
	if all {
		err = comfy.Remove(cfg.Dir)
	} else {
		err = comfy.RemoveModel(cfg.Dir, models[0])
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		h.imageMutationError(w, r, err)
		return
	}
	http.Redirect(w, r, imageSettingsURL, http.StatusSeeOther)
}

// Hold the settings lock through the start of an install or the end of removal.
func (h SettingsHandlers) imageInstallMutation(w http.ResponseWriter, r *http.Request) (*ImageInstallSettings, bool) {
	cfg := h.ImageInstall
	key := ""
	switch {
	case DemoMode:
		key = "image.demo_disabled"
	case cfg == nil || cfg.Dir == "" || len(cfg.Models) == 0:
		key = "image_settings.unavailable"
	}
	if key != "" {
		http.Error(w, i18n.T(r.Context(), key), http.StatusServiceUnavailable)
		return nil, false
	}
	cfg.mu.Lock()
	if p, started := comfy.InstallStatus(); started && !p.Finished {
		cfg.mu.Unlock()
		http.Error(w, i18n.T(r.Context(), "image_settings.install_busy"), http.StatusConflict)
		return nil, false
	}
	return cfg, true
}

func (h SettingsHandlers) imageMutationError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("image installation settings: %v", err)
	if errors.Is(err, comfy.ErrEngineStillRunning) {
		http.Error(w, i18n.T(r.Context(), "image_settings.engine_still_running"), http.StatusConflict)
		return
	}
	http.Error(w, i18n.T(r.Context(), "image_settings.state_error"), http.StatusInternalServerError)
}

func imageModelDownload(ctx context.Context, model imagegen.ImageModel, engineInstalled bool) string {
	size := model.SizeGB
	if !engineInstalled {
		// Conservative download estimate for PyTorch and the ComfyUI environment.
		size += 10
	}
	amount := strconv.FormatFloat(size, 'f', 1, 64)
	if i18n.FromContext(ctx) == "fr" {
		amount = strings.ReplaceAll(amount, ".", ",")
	}
	return i18n.T(ctx, "image_settings.download_estimate", "size", amount)
}

func imageBackendLabel(ctx context.Context, backend imagegen.GPUBackend) string {
	key := "image_settings.backend_" + string(backend)
	if backend == imagegen.BackendAMD && runtime.GOOS == "windows" {
		key = "image_settings.backend_amd_preview"
	}
	return i18n.T(ctx, key)
}

func imageModelDeleteURL(id string) string {
	return fmt.Sprintf("/settings/image/models/%s/delete", id)
}
