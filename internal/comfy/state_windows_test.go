package comfy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
	"golang.org/x/sys/windows"
)

func TestRemoveReportsLockedEngineFiles(t *testing.T) {
	model := imagegen.ImageModel{ID: "test", File: "model"}
	for name, remove := range map[string]func(string) error{
		"engine": Remove,
		"model":  func(dir string) error { return RemoveModel(dir, model) },
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := (installState{InstalledModels: []string{model.ID}}).write(dir); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "models", "checkpoints", model.File)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, nil, 0600); err != nil {
				t.Fatal(err)
			}
			path, err := windows.UTF16PtrFromString(file)
			if err != nil {
				t.Fatal(err)
			}
			handle, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ,
				nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(handle)

			err = remove(dir)
			if !errors.Is(err, ErrEngineStillRunning) || !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				t.Errorf("remove error = %v, want engine still running wrapping sharing violation", err)
			}
			if _, err := ReadInstallation(dir); err != nil {
				t.Errorf("removal failure lost install state: %v", err)
			}
		})
	}
}
