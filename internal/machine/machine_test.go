package machine

import "testing"

func TestParsers(t *testing.T) {
	if name, vram := parseNvidiaSMI("NVIDIA GeForce RTX 4070 Ti, 12282\nOther, 8000\n"); name != "NVIDIA GeForce RTX 4070 Ti" || vram != 12 {
		t.Fatal(name, vram)
	}
	if got := field("NAME=\"PikaOS\"\nPRETTY_NAME=\"PikaOS 4\"\n", "PRETTY_NAME", "="); got != "PikaOS 4" {
		t.Fatal(got)
	}
	if got := cleanCPU(field("processor\t: 0\nmodel name\t: 13th Gen Intel(R) Core(TM) i7-13700KF\n", "model name", ":")); got != "13th Gen Intel Core i7-13700KF" {
		t.Fatal(got)
	}
	s := Specs{OS: "PikaOS 4", CPU: "i7", RAMGB: 62.5, GPU: "RTX", VRAMGB: 12}
	if got := s.String(); got != "RTX 12 GB · i7 · 64 GB RAM · PikaOS 4" {
		t.Fatal(got)
	}
	if (Specs{}).String() != "" {
		t.Fatal("empty specs")
	}
}
