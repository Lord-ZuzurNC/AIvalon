package comfy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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

func Remove(dir string) error {
	if !installMu.TryLock() {
		return errors.New("ComfyUI installation is running")
	}
	defer installMu.Unlock()
	info, err := os.Lstat(filepath.Join(dir, "state.json"))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("ComfyUI state.json is not a regular file")
	}
	return os.RemoveAll(dir)
}
