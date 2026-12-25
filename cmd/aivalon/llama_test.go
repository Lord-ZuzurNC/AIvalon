package main

import (
	"fmt"
	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLlamaHealthURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://127.0.0.1:9931/v1":  "http://127.0.0.1:9931/health",
		"http://127.0.0.1:9931/v1/": "http://127.0.0.1:9931/health",
		"http://localhost:8080":     "http://localhost:8080/health",
	} {
		got, _, err := llamaHealthURL(in)
		if err != nil || got != want {
			t.Errorf("llamaHealthURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, port, _ := llamaHealthURL(llamaDefaultBaseURL); port != "9931" {
		t.Errorf("default port = %q, want 9931", port)
	}
	if _, _, err := llamaHealthURL("http://127.0.0.1/v1"); err == nil {
		t.Error("expected error for base_url without port")
	}
}

func TestSidecarGate(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	s := &sidecar{}
	h := s.gate(ok)
	status := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec.Code
	}

	if got := status("/chat"); got != http.StatusServiceUnavailable {
		t.Errorf("starting: /chat = %d, want 503 loading screen", got)
	}
	if got := status("/static/aivalon.css"); got != http.StatusTeapot {
		t.Errorf("starting: /static/ = %d, want passthrough", got)
	}
	s.fail("boom")
	if got := status("/chat"); got != http.StatusServiceUnavailable {
		t.Errorf("failed: /chat = %d, want 503", got)
	}
	s.state.Store(sidecarReady)
	if got := status("/chat"); got != http.StatusTeapot {
		t.Errorf("ready: /chat = %d, want passthrough", got)
	}
	if (*sidecar)(nil).gate(ok) == nil {
		t.Error("nil sidecar gate must pass through")
	}
}

// Fake health endpoint: llamaHealthy must require 200 AND status "ok".
func TestLlamaHealthy(t *testing.T) {
	body, code := `{"status":"ok"}`, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		w.Write([]byte(body))
	}))
	defer srv.Close()
	if !llamaHealthy(srv.URL) {
		t.Error("want healthy")
	}
	body, code = `{"error":{"message":"Loading model"}}`, 503
	if llamaHealthy(srv.URL) {
		t.Error("503 loading must not count as healthy")
	}
}

func TestLlamaFlags(t *testing.T) {
	const (
		old    = "-cmoe, --cpu-moe   keep all MoE weights in CPU\n--mmproj-offload, --no-mmproj-offload\n--models-preset PATH\n"
		recent = "-cmoe, --cpu-moe\n--moe-cache-fit   fit MoE experts in VRAM\n--mmproj-auto, --no-mmproj, --no-mmproj-auto\n--models-preset PATH\n"
		cuda   = "Available devices:\n  CUDA0: NVIDIA GeForce RTX 4070 (12281 MiB, 11000 MiB free)\n"
		hip    = "Available devices:\n  ROCm0: AMD Radeon RX 7900 XTX (24560 MiB, 24000 MiB free)\n"
		vulkan = "Available devices:\n  Vulkan0: AMD Radeon RX 7900 XTX (24560 MiB, 24000 MiB free)\n"
		cpu    = "Available devices:\n"
	)
	for _, c := range []struct {
		name, help, devices, want string
	}{
		{"old build", old, cuda, "[-cmoe]"},
		{"cuda", recent, cuda, "[--moe-cache-fit --no-mmproj]"},
		{"hip", recent, hip, "[--moe-cache-fit --no-mmproj]"},
		{"vulkan", recent, vulkan, "[-cmoe --no-mmproj]"},
		{"cpu only", recent, cpu, "[-cmoe --no-mmproj]"},
		{"help failed", "", cuda, "[-cmoe]"},
	} {
		called := false
		got := fmt.Sprint(llamaFlags(c.help, func() string { called = true; return c.devices }))
		if got != c.want {
			t.Errorf("%s: llamaFlags = %s, want %s", c.name, got, c.want)
		}
		if called && !llamaHelpHas(c.help, "--moe-cache-fit") {
			t.Errorf("%s: listed devices although --moe-cache-fit is unsupported", c.name)
		}
	}
	if !llamaHelpHas(old, "--models-preset") || llamaHelpHas(old, "--no-mmproj") {
		t.Error("llamaHelpHas must match whole option names only")
	}
}

func TestLlamaModelsINI(t *testing.T) {
	params := map[string]float64{"context_size": 8192}
	profiles := []db.BackendProfile{
		{Kind: "llm", BaseURL: "local", Model: "first", ModelParams: params},
		{Kind: "llm", BaseURL: "remote", Model: "remote", ModelParams: params},
		{Kind: "image", BaseURL: "local", Model: "image", ModelParams: params},
		{Kind: "llm", BaseURL: "local", ModelParams: params},
		{Kind: "llm", BaseURL: "local", Model: "empty"},
		{Kind: "llm", BaseURL: "local", Model: "bad]\n[*", ModelParams: params},
		{Kind: "llm", BaseURL: "local/", Model: "second", ModelParams: map[string]float64{"context_size": 16384}},
	}
	if got := llamaModelsINI(profiles, "local"); got != "[*]\nctx-size = 8192\n[first]\nctx-size = 8192\n[second]\nctx-size = 16384\n" {
		t.Errorf("unexpected presets: %q", got)
	}
}
