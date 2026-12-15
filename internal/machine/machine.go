// Package machine reads the hardware an AIrena result was measured on.
package machine

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Specs struct {
	OS     string  `json:"os"`
	CPU    string  `json:"cpu"`
	RAMGB  float64 `json:"ram_gb"`
	GPU    string  `json:"gpu"`
	VRAMGB float64 `json:"vram_gb"`
}

func (s Specs) String() string {
	var parts []string
	if s.GPU != "" {
		gpu := s.GPU
		if s.VRAMGB > 0 {
			gpu += fmt.Sprintf(" %.0f GB", s.VRAMGB)
		}
		parts = append(parts, gpu)
	}
	if s.CPU != "" {
		parts = append(parts, s.CPU)
	}
	if s.RAMGB > 0 {
		// The OS reports a little less than the installed sticks: 62.5 means 64.
		ram := s.RAMGB
		if ram >= 8 {
			ram = math.Ceil(ram/4) * 4
		}
		parts = append(parts, fmt.Sprintf("%.0f GB RAM", ram))
	}
	if s.OS != "" {
		parts = append(parts, s.OS)
	}
	return strings.Join(parts, " · ")
}

var (
	once     sync.Once
	detected Specs
)

// Detect is best effort: unknown fields stay empty. The result is cached.
func Detect() Specs {
	once.Do(func() {
		detected = detect()
		if detected.GPU == "" {
			detected.GPU, detected.VRAMGB = nvidiaSMI()
		}
		if detected.GPU == "" {
			detected.GPU, detected.VRAMGB = otherGPU()
		}
	})
	return detected
}

func gb(bytes float64) float64 { return math.Round(bytes/(1<<30)*10) / 10 }

func nvidiaSMI() (string, float64) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return "", 0
	}
	return parseNvidiaSMI(string(out))
}

// parseNvidiaSMI reads the first GPU of "name, MiB" lines.
func parseNvidiaSMI(out string) (string, float64) {
	line, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	name, mib, ok := strings.Cut(line, ",")
	if !ok {
		return "", 0
	}
	n, _ := strconv.ParseFloat(strings.TrimSpace(mib), 64)
	return strings.TrimSpace(name), gb(n * (1 << 20))
}

// field returns the value after "key<sep>" on the first matching line.
func field(text, key, sep string) string {
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, sep)
		if ok && strings.TrimSpace(k) == key {
			return strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return ""
}

// cleanCPU drops vendor noise such as "(R)", "(TM)" and repeated spaces.
func cleanCPU(s string) string {
	s = strings.NewReplacer("(R)", "", "(TM)", "", "(tm)", "", " CPU", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}
