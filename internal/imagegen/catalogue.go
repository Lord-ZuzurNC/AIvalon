package imagegen

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/Lord-ZuzurNC/AIvalon/internal/machine"
)

type Tier string

const (
	TierCPU    Tier = "cpu"
	TierSmall  Tier = "small"
	TierMedium Tier = "medium"
	TierLarge  Tier = "large"
)

type ImageModel struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Family         string   `json:"family"`
	File           string   `json:"file"`
	URL            string   `json:"url"`
	SHA256         string   `json:"sha256"`
	License        string   `json:"license"`
	SizeGB         float64  `json:"size_gb"`
	MinVRAMGB      float64  `json:"min_vram_gb"`
	Styles         []string `json:"styles"`
	Width          int      `json:"width"`
	Height         int      `json:"height"`
	Steps          int      `json:"steps"`
	CFG            float64  `json:"cfg"`
	Sampler        string   `json:"sampler"`
	Scheduler      string   `json:"scheduler"`
	NegativePrompt string   `json:"negative_prompt"`
	Tiers          []Tier   `json:"tiers"`
	Default        bool     `json:"default"`
}

func LoadImageCatalogue(path string) ([]ImageModel, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var models []ImageModel
	if err := json.Unmarshal(data, &models); err != nil {
		return nil, err
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("image catalogue has no models")
	}

	seen := make(map[string]bool, len(models))
	for i, model := range models {
		if err := model.validate(); err != nil {
			return nil, fmt.Errorf("image model %d (%q): %w", i, model.ID, err)
		}
		if seen[model.ID] {
			return nil, fmt.Errorf("duplicate image model ID %q", model.ID)
		}
		seen[model.ID] = true
	}
	return models, nil
}

func (m ImageModel) validate() error {
	for _, value := range []string{m.ID, m.Name, m.File, m.License, m.Sampler, m.Scheduler} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("missing ID, name, file, license, sampler or scheduler")
		}
	}
	if !strings.HasSuffix(m.File, ".safetensors") || strings.ContainsAny(m.File, `/\:`) {
		return fmt.Errorf("invalid checkpoint filename %q", m.File)
	}
	switch m.Family {
	case "sd15", "sdxl", "flux":
	default:
		return fmt.Errorf("invalid family %q", m.Family)
	}
	u, err := url.Parse(m.URL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "huggingface.co") || u.User != nil {
		return fmt.Errorf("download URL must use https://huggingface.co")
	}
	if hash, err := hex.DecodeString(m.SHA256); err != nil || len(hash) != 32 {
		return fmt.Errorf("invalid SHA-256")
	}
	if m.SizeGB <= 0 || m.MinVRAMGB < 0 || m.Width <= 0 || m.Height <= 0 || m.Steps <= 0 || m.CFG <= 0 {
		return fmt.Errorf("invalid size, minimum VRAM or sampling settings")
	}
	if len(m.Styles) == 0 || len(m.Tiers) == 0 {
		return fmt.Errorf("missing styles or tiers")
	}
	for _, tier := range m.Tiers {
		switch tier {
		case TierCPU, TierSmall, TierMedium, TierLarge:
		default:
			return fmt.Errorf("invalid tier %q", tier)
		}
	}
	return nil
}

type GPUBackend string

const (
	BackendNVIDIA GPUBackend = "nvidia"
	BackendAMD    GPUBackend = "amd"
	BackendIntel  GPUBackend = "intel"
	BackendCPU    GPUBackend = "cpu"
)

func DetectBackend(s machine.Specs) GPUBackend {
	name := strings.ToLower(s.GPU)
	switch {
	case strings.Contains(name, "nvidia"), strings.Contains(name, "geforce"), strings.Contains(name, "rtx"):
		return BackendNVIDIA
	case strings.Contains(name, "amd"), strings.Contains(name, "radeon"):
		return BackendAMD
	case strings.Contains(name, "intel") && slices.Contains(strings.FieldsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r)
	}), "arc"):
		return BackendIntel
	default:
		return BackendCPU
	}
}

func TierFor(s machine.Specs, backend GPUBackend) Tier {
	switch {
	case backend == BackendCPU || s.VRAMGB < 4:
		return TierCPU
	case s.VRAMGB < 8:
		return TierSmall
	case s.VRAMGB < 16:
		return TierMedium
	default:
		return TierLarge
	}
}

func ModelsFor(models []ImageModel, t Tier) []ImageModel {
	var options []ImageModel
	for _, model := range models {
		if slices.Contains(model.Tiers, t) {
			options = append(options, model)
		}
	}
	slices.SortStableFunc(options, func(a, b ImageModel) int {
		switch {
		case a.Default == b.Default:
			return 0
		case a.Default:
			return -1
		default:
			return 1
		}
	})
	return options
}
