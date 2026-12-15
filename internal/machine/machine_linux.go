package machine

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func read(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func detect() Specs {
	s := Specs{OS: field(read("/etc/os-release"), "PRETTY_NAME", "="), CPU: cleanCPU(field(read("/proc/cpuinfo"), "model name", ":"))}
	if s.OS == "" {
		s.OS = "Linux"
	}
	kb, _ := strconv.ParseFloat(strings.TrimSuffix(field(read("/proc/meminfo"), "MemTotal", ":"), " kB"), 64)
	s.RAMGB = gb(kb * 1024)
	return s
}

// otherGPU reads AMD cards from sysfs when nvidia-smi found nothing.
func otherGPU() (string, float64) {
	cards, _ := filepath.Glob("/sys/class/drm/card*/device/mem_info_vram_total")
	for _, path := range cards {
		n, err := strconv.ParseFloat(strings.TrimSpace(read(path)), 64)
		if err != nil || n <= 0 {
			continue
		}
		name := strings.TrimSpace(read(filepath.Join(filepath.Dir(path), "product_name")))
		if name == "" {
			name = "AMD GPU"
		}
		return name, gb(n)
	}
	return "", 0
}
