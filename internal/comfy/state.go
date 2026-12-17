package comfy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
)

type installState struct {
	UVVersion       string               `json:"uv_version"`
	ComfyTag        string               `json:"comfy_tag"`
	PythonVersion   string               `json:"python_version"`
	Backend         imagegen.GPUBackend  `json:"backend"`
	Completed       map[InstallStep]bool `json:"completed"`
	InstalledModels []string             `json:"installed_models"`
	Device          string               `json:"device,omitempty"`
}

type Installation struct {
	Backend         imagegen.GPUBackend
	InstalledModels []string
	EngineInstalled bool
	Ready           bool
}

func ReadInstallation(dir string) (Installation, error) {
	state, err := readState(dir)
	return Installation{
		Backend: state.Backend, InstalledModels: state.InstalledModels,
		EngineInstalled: state.Completed[StepRequirements], Ready: state.Completed[StepSmoke],
	}, err
}

func readState(dir string) (installState, error) {
	var state installState
	b, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return state, err
	}
	err = json.Unmarshal(b, &state)
	return state, err
}

func (s installState) write(dir string) error {
	f, err := os.CreateTemp(dir, ".state-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = errors.Join(json.NewEncoder(f).Encode(s), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "state.json"))
}

// Serialize install and removal so an incomplete operation cannot overwrite state.
var installMu sync.Mutex

var ErrEngineStillRunning = errors.New("ComfyUI engine still running")

func RemoveModel(dir string, model imagegen.ImageModel) error {
	if !installMu.TryLock() {
		return errors.New("ComfyUI installation is running")
	}
	defer installMu.Unlock()
	if !filepath.IsLocal(model.File) || filepath.Base(model.File) != model.File {
		return errors.New("invalid ComfyUI checkpoint filename")
	}
	state, err := readState(dir)
	if err != nil {
		return removalError(err)
	}
	if !slices.Contains(state.InstalledModels, model.ID) {
		return nil
	}
	if err := os.Remove(filepath.Join(dir, "models", "checkpoints", model.File)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return removalError(err)
	}
	state.InstalledModels = slices.DeleteFunc(state.InstalledModels, func(id string) bool { return id == model.ID })
	return removalError(state.write(dir))
}

func Remove(dir string) error {
	if !installMu.TryLock() {
		return errors.New("ComfyUI installation is running")
	}
	defer installMu.Unlock()
	info, err := os.Lstat(filepath.Join(dir, "state.json"))
	if err != nil {
		return removalError(err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("ComfyUI state.json is not a regular file")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return removalError(err)
	}
	// Keep the state marker if a locked file prevents removal, so it can be retried.
	for _, entry := range entries {
		if entry.Name() != "state.json" {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				return removalError(err)
			}
		}
	}
	return removalError(os.RemoveAll(dir))
}
