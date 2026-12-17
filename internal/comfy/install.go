package comfy

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/Lord-ZuzurNC/AIvalon/internal/imageclient"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
)

type Runner interface {
	Run(ctx context.Context, dir string, env []string, name string, args ...string) error
	Download(ctx context.Context, url, dest, sha256 string, progress func(done, total int64)) error
	FreeBytes(path string) (uint64, error)
}

type Installer struct {
	Dir     string
	Backend imagegen.GPUBackend
	Model   imagegen.ImageModel
	Runner  Runner
	// OnSuccess runs before the background job publishes completion.
	OnSuccess func() error
}

type InstallStep string

const (
	StepSpace        InstallStep = "space"
	StepUV           InstallStep = "uv"
	StepPython       InstallStep = "python"
	StepComfyUI      InstallStep = "comfyui"
	StepTorch        InstallStep = "torch"
	StepRequirements InstallStep = "requirements"
	StepModel        InstallStep = "model"
	StepSmoke        InstallStep = "smoke"
)

func (i *Installer) Run(ctx context.Context, progress func(Step InstallStep)) error {
	if !installMu.TryLock() {
		return errors.New("ComfyUI installation is running")
	}
	defer installMu.Unlock()
	return i.run(ctx, progress, nil)
}

func (i Installer) run(ctx context.Context, progress func(InstallStep), downloadProgress func(int64, int64)) error {
	if i.Dir == "" {
		return errors.New("missing ComfyUI installation directory")
	}
	dir, err := filepath.Abs(i.Dir)
	if err != nil {
		return err
	}
	asset, err := uvAsset()
	if err != nil {
		return err
	}
	index, err := torchIndex(i.Backend)
	if err != nil {
		return err
	}
	modelURL, err := url.Parse(i.Model.URL)
	if err != nil || !allowedDownload(modelURL) || modelURL.Hostname() != "huggingface.co" ||
		!validSHA256(i.Model.SHA256) || !filepath.IsLocal(i.Model.File) || filepath.Base(i.Model.File) != i.Model.File ||
		strings.HasSuffix(i.Model.File, ".part") || i.Model.ID == "" ||
		!(i.Model.SizeGB > 0) || math.IsInf(i.Model.SizeGB, 0) {
		return errors.New("invalid ComfyUI model")
	}

	real := i.Runner == nil
	runner := i.Runner
	if real {
		runner = realRunner{}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	state, err := readState(dir)
	if errors.Is(err, os.ErrNotExist) {
		state = installState{UVVersion: UVVersion, ComfyTag: ComfyTag, PythonVersion: PythonVersion,
			Backend: i.Backend, Completed: make(map[InstallStep]bool)}
	} else if err != nil {
		return err
	} else if state.Backend != i.Backend || state.UVVersion != UVVersion ||
		state.ComfyTag != ComfyTag || state.PythonVersion != PythonVersion || state.Completed == nil {
		return errors.New("existing ComfyUI installation uses a different backend or version, or has invalid state")
	}

	modelFile := filepath.Join(dir, "models", "checkpoints", i.Model.File)
	info, statErr := os.Stat(modelFile)
	modelInstalled := slices.Contains(state.InstalledModels, i.Model.ID) && statErr == nil && info.Mode().IsRegular()
	if !modelInstalled && state.Completed[StepModel] {
		delete(state.Completed, StepSpace)
		delete(state.Completed, StepModel)
		delete(state.Completed, StepSmoke)
	}

	uv := filepath.Join(dir, "uv", "uv")
	if runtime.GOOS == "windows" {
		uv += ".exe"
	}
	env := []string{
		"UV_PYTHON_INSTALL_DIR=" + filepath.Join(dir, "python"),
		"UV_CACHE_DIR=" + filepath.Join(dir, "cache"),
		"UV_NO_CONFIG=1",
		"UV_MANAGED_PYTHON=1",
	}
	runUV := func(args ...string) error { return runner.Run(ctx, dir, env, uv, args...) }
	steps := []struct {
		step InstallStep
		run  func() error
	}{
		{StepSpace, func() error {
			// Allow for both the extracted engine and the wheel cache at peak use.
			needed := i.Model.SizeGB * 1e9
			if part, err := os.Stat(modelFile + ".part"); err == nil && part.Mode().IsRegular() {
				needed = max(0, needed-float64(part.Size()))
			}
			if !state.Completed[StepRequirements] {
				needed += 10e9
			}
			free, err := runner.FreeBytes(dir)
			if err != nil {
				return err
			}
			if float64(free) < needed {
				return fmt.Errorf("ComfyUI installation requires %.1f GB free (%.1f GB available)", needed/1e9, float64(free)/1e9)
			}
			return nil
		}},
		{StepUV, func() error { return installUV(ctx, runner, dir, asset, downloadProgress) }},
		{StepPython, func() error {
			args := []string{"python", "install", PythonVersion, "--no-bin"}
			if runtime.GOOS == "windows" {
				args = append(args, "--no-registry")
			}
			if err := runUV(args...); err != nil {
				return err
			}
			return runUV("venv", "--python", PythonVersion, "venv")
		}},
		{StepComfyUI, func() error {
			archive := filepath.Join(dir, "comfyui.zip")
			if err := runner.Download(ctx, comfySource+ComfyTag, archive, "", downloadProgress); err != nil {
				return err
			}
			return unpack(archive, filepath.Join(dir, "ComfyUI"))
		}},
		{StepTorch, func() error {
			args := []string{"pip", "install", "--python", venvPython(), "torch", "torchvision", "torchaudio"}
			return runUV(append(args, index...)...)
		}},
		{StepRequirements, func() error {
			return runUV("pip", "install", "-r", "ComfyUI/requirements.txt", "--python", venvPython())
		}},
		{StepModel, func() error {
			if modelInstalled {
				return nil
			}
			if err := os.MkdirAll(filepath.Dir(modelFile), 0700); err != nil {
				return err
			}
			if err := runner.Download(ctx, i.Model.URL, modelFile, i.Model.SHA256, downloadProgress); err != nil {
				return err
			}
			if !slices.Contains(state.InstalledModels, i.Model.ID) {
				state.InstalledModels = append(state.InstalledModels, i.Model.ID)
			}
			return nil
		}},
		{StepSmoke, func() error {
			if real {
				engine := NewSidecar(dir, i.Backend)
				defer engine.Stop()
				base, err := engine.Ensure(ctx)
				if err != nil {
					return err
				}
				state.Device, err = (imageclient.ComfyClient{BaseURL: base}).SystemDevice(ctx)
				if err != nil {
					return err
				}
			} else {
				args := []string{"ComfyUI/main.py", "--disable-all-custom-nodes", "--quick-test-for-ci"}
				if i.Backend == imagegen.BackendCPU {
					args = append(args, "--cpu")
				}
				if err := runner.Run(ctx, dir, env, filepath.Join(dir, venvPython()), args...); err != nil {
					return err
				}
			}
			return os.RemoveAll(filepath.Join(dir, "cache"))
		}},
	}

	for _, step := range steps {
		if state.Completed[step.step] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if progress != nil {
			progress(step.step)
		}
		if err := step.run(); err != nil {
			return fmt.Errorf("%s: %w", step.step, err)
		}
		state.Completed[step.step] = true
		if err := state.write(dir); err != nil {
			return fmt.Errorf("%s: save install state: %w", step.step, err)
		}
	}
	return nil
}

func installUV(ctx context.Context, runner Runner, dir, asset string, progress func(int64, int64)) error {
	assetURL := uvReleases + UVVersion + "/" + asset
	archive := filepath.Join(dir, asset)
	sumFile := archive + ".sha256"
	if err := runner.Download(ctx, assetURL+".sha256", sumFile, "", nil); err != nil {
		return err
	}
	b, err := os.ReadFile(sumFile)
	if err != nil {
		return err
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 || !validSHA256(fields[0]) {
		return errors.New("invalid uv archive checksum")
	}
	if err := runner.Download(ctx, assetURL, archive, fields[0], progress); err != nil {
		return err
	}
	if err := unpack(archive, filepath.Join(dir, "uv")); err != nil {
		return err
	}
	return os.Remove(sumFile)
}

func validSHA256(s string) bool {
	_, err := hex.DecodeString(s)
	return len(s) == 64 && err == nil
}

type InstallProgress struct {
	Step        InstallStep
	Done, Total int64
	Finished    bool
	Err         string
}

var installJob struct {
	sync.Mutex
	progress InstallProgress
	started  bool
}

func StartInstall(i Installer) error {
	if !installMu.TryLock() {
		return errors.New("ComfyUI installation is running")
	}
	installJob.Lock()
	installJob.started = true
	installJob.progress = InstallProgress{}
	installJob.Unlock()
	go func() {
		err := i.run(context.Background(), func(step InstallStep) {
			installJob.Lock()
			installJob.progress = InstallProgress{Step: step}
			installJob.Unlock()
		}, func(done, total int64) {
			installJob.Lock()
			installJob.progress.Done, installJob.progress.Total = done, total
			installJob.Unlock()
		})
		if err == nil && i.OnSuccess != nil {
			err = i.OnSuccess()
		}
		installJob.Lock()
		defer installJob.Unlock()
		installJob.progress.Finished = true
		if err != nil {
			installJob.progress.Err = err.Error()
		}
		installMu.Unlock()
	}()
	return nil
}

func InstallStatus() (InstallProgress, bool) {
	installJob.Lock()
	defer installJob.Unlock()
	return installJob.progress, installJob.started
}
