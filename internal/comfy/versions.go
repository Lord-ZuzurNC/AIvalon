package comfy

import (
	"fmt"
	"runtime"

	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
)

const (
	UVVersion     = "0.13.17"
	ComfyTag      = "v0.49.0"
	PythonVersion = "3.13"

	torchNVIDIA     = "https://download.pytorch.org/whl/cu130"
	torchAMDLinux   = "https://download.pytorch.org/whl/rocm7.2"
	torchAMDWindows = "https://stable.repo.amd.com/rocm/whl-next/"
	torchIntel      = "https://download.pytorch.org/whl/xpu"
	torchCPU        = "https://download.pytorch.org/whl/cpu"
	uvReleases      = "https://github.com/astral-sh/uv/releases/download/"
	comfySource     = "https://api.github.com/repos/Comfy-Org/ComfyUI/zipball/"
)

func torchIndex(backend imagegen.GPUBackend) ([]string, error) {
	switch backend {
	case imagegen.BackendNVIDIA:
		return []string{"--extra-index-url", torchNVIDIA}, nil
	case imagegen.BackendAMD:
		if runtime.GOOS == "windows" {
			return []string{"--index-url", torchAMDWindows}, nil
		}
		return []string{"--index-url", torchAMDLinux}, nil
	case imagegen.BackendIntel:
		return []string{"--index-url", torchIntel}, nil
	case imagegen.BackendCPU:
		return []string{"--index-url", torchCPU}, nil
	default:
		return nil, fmt.Errorf("unknown GPU backend %q", backend)
	}
}

func uvAsset() (string, error) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return "uv-x86_64-unknown-linux-gnu.tar.gz", nil
	case "windows/amd64":
		return "uv-x86_64-pc-windows-msvc.zip", nil
	default:
		return "", fmt.Errorf("ComfyUI installer is unavailable on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
}

func venvPython() string {
	if runtime.GOOS == "windows" {
		return "venv/Scripts/python.exe"
	}
	return "venv/bin/python"
}
