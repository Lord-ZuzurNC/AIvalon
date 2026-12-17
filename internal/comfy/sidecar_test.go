package comfy

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
)

func testSidecar(t *testing.T, exit bool, idle time.Duration) *Sidecar {
	t.Helper()
	s := NewSidecar(t.TempDir(), imagegen.BackendCPU)
	s.idleTimeout = idle
	s.command = func(_ string, args ...string) *exec.Cmd {
		if !slices.Contains(args, "--cpu") || !slices.Contains(args, "--disable-all-custom-nodes") {
			t.Errorf("missing required CPU launch flags: %v", args)
		}
		li, pi := slices.Index(args, "--listen"), slices.Index(args, "--port")
		if li < 0 || pi < 0 {
			t.Fatalf("missing listen address: %v", args)
		}
		mode := net.JoinHostPort(args[li+1], args[pi+1])
		if exit {
			mode = "exit"
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestSidecarHelperProcess$", "--", mode)
		cmd.Env = append(os.Environ(), "AIVALON_TEST_COMFY_CHILD=1")
		return cmd
	}
	t.Cleanup(s.Stop)
	return s
}

func TestSidecarHelperProcess(t *testing.T) {
	if os.Getenv("AIVALON_TEST_COMFY_CHILD") != "1" {
		return
	}
	mode := os.Args[len(os.Args)-1]
	if mode == "exit" {
		os.Exit(3)
	}
	srv := &http.Server{Addr: mode, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/system_stats" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"devices":[{"name":"cpu"}]}`)
	})}
	if err := srv.ListenAndServe(); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureStartsAndReusesProcess(t *testing.T) {
	s := testSidecar(t, false, time.Minute)
	first, err := s.Ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Ensure(t.Context())
	if err != nil || second != first {
		t.Fatalf("second Ensure = %q, %v, want %q", second, err, first)
	}
}

func TestEnsureRandomPortLoopback(t *testing.T) {
	s := testSidecar(t, false, time.Minute)
	base, err := s.Ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Port() == "8188" {
		t.Fatalf("unexpected sidecar address: %q, %v", base, err)
	}
}

func TestIdleStopAfterTimeout(t *testing.T) {
	s := testSidecar(t, false, 50*time.Millisecond)
	p, err := s.ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.Touch()
	select {
	case <-p.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("idle sidecar did not exit")
	}
}

func TestEnsureFailsWhenProcessExits(t *testing.T) {
	s := testSidecar(t, true, time.Minute)
	if _, err := s.Ensure(t.Context()); err == nil || !strings.Contains(err.Error(), "exited") || !strings.Contains(err.Error(), "comfyui.log") {
		t.Fatalf("Ensure error = %v, want a reference to comfyui.log", err)
	}
}
