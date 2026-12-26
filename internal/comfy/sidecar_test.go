package comfy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
		if !slices.Contains(args, "--cpu") || !slices.Contains(args, "--disable-all-custom-nodes") || !slices.Contains(args, "--disable-metadata") {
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
	output := filepath.Join(s.dir, "output")
	if err := os.Mkdir(output, 0700); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(output, "aivalon_00001_.png")
	if err := os.WriteFile(leftover, nil, 0600); err != nil {
		t.Fatal(err)
	}
	command := s.command
	s.command = func(name string, args ...string) *exec.Cmd {
		if _, err := os.Stat(leftover); !os.IsNotExist(err) {
			t.Errorf("leftover image before process start: %v", err)
		}
		return command(name, args...)
	}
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

func TestCancelledComfyJobDeletesQueuedPromptAndSweepsOutput(t *testing.T) {
	s := NewSidecar(t.TempDir(), imagegen.BackendCPU)
	output := filepath.Join(s.dir, "output")
	if err := os.Mkdir(output, 0700); err != nil {
		t.Fatal(err)
	}
	names := []string{"aivalon_00001_.png", "other.png"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(output, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	waiting := make(chan struct{})
	var calls []string
	transport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = transport })
	http.DefaultTransport = downloadTestTransport(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		var body string
		switch r.URL.Path {
		case "/prompt":
			body = `{"prompt_id":"queued"}`
		case "/history/queued":
			close(waiting)
			<-r.Context().Done()
			return nil, r.Context().Err()
		case "/queue":
			var payload map[string][]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || !slices.Equal(payload["delete"], []string{"queued"}) {
				t.Errorf("queue payload = %v, error = %v", payload, err)
			}
		case "/interrupt":
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["prompt_id"] != "queued" {
				t.Errorf("interrupt payload = %v, error = %v", payload, err)
			}
		case "/history", "/free":
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	provider := imagegen.NewComfyProviderWithOutputCleanup(func(context.Context) (string, error) {
		return "http://comfy.test", nil
	}, nil, s.RemoveOutput, s.SweepOutputs)
	if err := imagegen.Start(imagegen.Request{Provider: provider}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		imagegen.Cancel()
		imagegen.WaitIdle(5 * time.Second)
	})
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("job didn't start waiting for history")
	}
	if !imagegen.Cancel() || !imagegen.WaitIdle(5*time.Second) {
		t.Fatal("job did not cancel and finish")
	}
	if p, _ := imagegen.Status(); p.Step != imagegen.StepCancelled {
		t.Errorf("progress = %+v, want cancelled", p)
	}
	want := []string{"POST /prompt", "GET /history/queued", "POST /queue", "POST /interrupt", "POST /history", "POST /free"}
	if !slices.Equal(calls, want) {
		t.Errorf("requests = %v, want %v", calls, want)
	}
	if _, err := os.Stat(filepath.Join(output, names[0])); !os.IsNotExist(err) {
		t.Errorf("leftover image still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(output, names[1])); err != nil {
		t.Error(err)
	}
}
