// Package catalogue describes known models and their recommended settings.
package catalogue

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
)

type Catalogue struct {
	Version int     `json:"version"`
	Models  []Model `json:"models"`
}

type Model struct {
	ID                      string         `json:"id"`
	Name                    string         `json:"name"`
	Author                  string         `json:"author"`
	Architecture            string         `json:"architecture"`
	Parameters              string         `json:"parameters"`
	Repository              string         `json:"repository"`
	GGUFRepository          string         `json:"gguf_repository"`
	FilePatterns            []string       `json:"file_patterns"`
	Quantizations           []Quantization `json:"quantizations"`
	RecommendedQuantization string         `json:"recommended_quantization"`
	RecommendedContext      int            `json:"recommended_context"`
	MaxContext              int            `json:"max_context"`
	ChatTemplate            string         `json:"chat_template"`
	Languages               []string       `json:"languages"`
	License                 string         `json:"license"`
	Capabilities            []string       `json:"capabilities"`
	Tags                    []string       `json:"tags"`
	RecommendedSettings     Settings       `json:"recommended_settings"`
	SettingsSource          string         `json:"settings_source"`
	BenchmarkStatus         string         `json:"benchmark_status"`
	Benchmark               string         `json:"-"`
}

type Quantization struct {
	Name   string  `json:"name"`
	SizeGB float64 `json:"size_gb"`
	VRAM   float64 `json:"vram_gb_estimate"`
}

type Settings struct {
	Temperature   float64 `json:"temperature"`
	TopP          float64 `json:"top_p"`
	TopK          int     `json:"top_k"`
	MinP          float64 `json:"min_p"`
	RepeatPenalty float64 `json:"repeat_penalty"`
	MaxTokens     int     `json:"max_tokens"`
	ContextSize   int     `json:"context_size"`
}

func Load(filename string) (Catalogue, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return Catalogue{}, err
	}
	var c Catalogue
	if err := json.Unmarshal(data, &c); err != nil {
		return Catalogue{}, err
	}
	if c.Version != 1 || c.Models == nil {
		return Catalogue{}, fmt.Errorf("expected version 1 and a models array")
	}
	seen := map[string]bool{}
	for i, m := range c.Models {
		if strings.TrimSpace(m.ID) == "" || seen[m.ID] || strings.TrimSpace(m.Name) == "" || len(m.FilePatterns) == 0 {
			return Catalogue{}, fmt.Errorf("model %d (%q): missing id, name or patterns, or duplicate id", i, m.ID)
		}
		seen[m.ID] = true
		for _, p := range m.FilePatterns {
			if _, err := path.Match(p, ""); err != nil || strings.TrimSpace(p) == "" {
				return Catalogue{}, fmt.Errorf("%s: invalid pattern %q", m.ID, p)
			}
		}
		if m.RecommendedQuantization == "" || m.Quantization(m.RecommendedQuantization).Name == "" {
			return Catalogue{}, fmt.Errorf("%s: missing recommended quantization", m.ID)
		}
		// Keep these bounds in sync with profileFromForm.
		s := m.RecommendedSettings
		if s.Temperature < 0 || s.Temperature > 2 || s.TopP < 0 || s.TopP > 1 ||
			s.MinP < 0 || s.MinP > 1 || s.RepeatPenalty < 0 || s.RepeatPenalty > 2 ||
			s.TopK < 0 || s.MaxTokens < 1 || s.ContextSize < 512 {
			return Catalogue{}, fmt.Errorf("%s: invalid recommended settings", m.ID)
		}
	}
	return c, nil
}

func (m Model) Quantization(name string) Quantization {
	for _, q := range m.Quantizations {
		if strings.EqualFold(name, q.Name) {
			return q
		}
	}
	return Quantization{}
}

var suffix = regexp.MustCompile(`(?i)[._ -](Q\d(?:_K|_\d)?(?:_[SML])?|IQ\d_\w+|BF16|F16|F32)$`)

// Match returns the detected suffix even when it has no size data.
func (c Catalogue) Match(filename string) (*Model, string) {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(filename), `\`, "/"))
	name := strings.TrimSuffix(strings.ToLower(base), ".gguf")
	quant := ""
	if sub := suffix.FindStringSubmatch(name); sub != nil {
		name = strings.TrimSuffix(name, sub[0])
		quant = strings.ToUpper(sub[1])
	}
	for i := range c.Models {
		m := &c.Models[i]
		if strings.EqualFold(name, m.Name) || strings.EqualFold(name, m.ID) {
			return m, quant
		}
		for _, p := range m.FilePatterns {
			p = strings.ToLower(p)
			if strings.ContainsAny(p, "*?[") {
				if ok, _ := path.Match(p, name); ok {
					return m, quant
				}
			} else if strings.Contains(name, p) {
				return m, quant
			}
		}
	}
	return nil, ""
}
