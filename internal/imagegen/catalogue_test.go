package imagegen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
)

func TestDetectBackend(t *testing.T) {
	for _, tt := range []struct {
		gpu  string
		want GPUBackend
	}{
		{"NVIDIA A100", "nvidia"},
		{"GeForce GTX 1660", "nvidia"},
		{"rtx 4060", "nvidia"},
		{"AMD Instinct", "amd"},
		{"Radeon RX 7900", "amd"},
		{"Intel(R) Arc(TM) A770", "intel"},
		{"Intel UHD Graphics", "cpu"},
		{"", "cpu"},
	} {
		if got := DetectBackend(machine.Specs{GPU: tt.gpu}); got != tt.want {
			t.Errorf("DetectBackend(%q) = %q, want %q", tt.gpu, got, tt.want)
		}
	}
}

func TestTierFor(t *testing.T) {
	for _, tt := range []struct {
		backend GPUBackend
		vram    float64
		want    Tier
	}{
		{"cpu", 16, TierCPU},
		{"nvidia", 3.9, TierCPU},
		{"amd", 4, TierSmall},
		{"nvidia", 6, TierSmall},
		{"intel", 8, TierMedium},
		{"amd", 12, TierMedium},
		{"nvidia", 16, TierLarge},
	} {
		if got := TierFor(machine.Specs{VRAMGB: tt.vram}, tt.backend); got != tt.want {
			t.Errorf("TierFor(%v GB, %q) = %q, want %q", tt.vram, tt.backend, got, tt.want)
		}
	}
}

func TestShippedImageCatalogueValid(t *testing.T) {
	models, err := LoadImageCatalogue("../../web/static/models/image-catalogue.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tier := range []Tier{TierCPU, TierSmall, TierMedium, TierLarge} {
		options := ModelsFor(models, tier)
		if len(options) == 0 || !options[0].Default {
			t.Errorf("tier %q has no default model first", tier)
		}
	}
}

func TestCatalogueRejectsForeignHost(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "catalogue.json")
	model := ImageModel{
		ID: "test", Name: "Test", Family: "sd15", File: "test.safetensors",
		URL:    "https://huggingface.co.example.org/model/resolve/main/test.safetensors",
		SHA256: strings.Repeat("a", 64), License: "openrail", SizeGB: 2,
		Styles: []string{"realistic"}, Width: 512, Height: 512, Steps: 12, CFG: 5,
		Sampler: "euler", Scheduler: "normal", Tiers: []Tier{TierCPU}, Default: true,
	}
	data, err := json.Marshal([]ImageModel{model})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadImageCatalogue(filename); err == nil || !strings.Contains(err.Error(), "huggingface.co") {
		t.Fatalf("got %v, want a Hugging Face host validation error", err)
	}
}
