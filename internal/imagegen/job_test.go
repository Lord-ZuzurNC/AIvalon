package imagegen

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
)

type jobCalls struct {
	mu    sync.Mutex
	names []string
}

func (c *jobCalls) record(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.names = append(c.names, name)
}

func (c *jobCalls) check(t *testing.T, want ...string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !slices.Equal(c.names, want) {
		t.Errorf("calls = %v, want %v", c.names, want)
	}
}

type jobTestProvider struct {
	calls    *jobCalls
	started  chan struct{}
	generate func(context.Context) error
}

func (p jobTestProvider) Generate(ctx context.Context, _ Scene, _ Settings, progress func(int, int)) ([]byte, int64, error) {
	p.calls.record("generate")
	progress(2, 5)
	if p.started != nil {
		close(p.started)
	}
	if p.generate != nil {
		return nil, 0, p.generate(ctx)
	}
	return []byte("image"), 42, nil
}

func (p jobTestProvider) Free(ctx context.Context) error {
	if ctx.Err() == nil {
		p.calls.record("free")
	}
	return ctx.Err()
}

func (p jobTestProvider) Interrupt(ctx context.Context) error {
	if ctx.Err() == nil {
		p.calls.record("interrupt")
	}
	return ctx.Err()
}

func newJobRequest(t *testing.T, calls *jobCalls, provider Provider) Request {
	t.Helper()
	return Request{
		SessionID: 1,
		Provider:  provider,
		Save: func(img []byte, seed int64) error {
			calls.record("save")
			if string(img) != "image" || seed != 42 {
				t.Errorf("saved %q with seed %d", img, seed)
			}
			return nil
		},
	}
}

func withJobRouter(t *testing.T, calls *jobCalls, req Request) Request {
	t.Helper()
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.record(strings.TrimPrefix(r.URL.Path, "/models/"))
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "chat-model" {
			t.Errorf("router body = %v, err = %v", body, err)
		}
		if r.Method != http.MethodPost || (r.URL.Path == "/models/unload" && r.URL.Query().Get("wait") != "1") {
			t.Errorf("unexpected router request: %s %s", r.Method, r.URL)
		}
		io.WriteString(w, `{"success":true}`)
	}))
	t.Cleanup(router.Close)
	req.ChatBaseURL, req.ChatModel, req.UnloadChat = router.URL+"/v1", "chat-model", true
	return req
}

func startTestJob(t *testing.T, req Request) {
	t.Helper()
	if err := Start(req); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		Cancel()
		waitForTestJob(t)
	})
}

func waitForTestJob(t *testing.T) Progress {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p, ok := Status()
		if ok && (p.Step == StepDone || p.Step == StepFailed || p.Step == StepCancelled) {
			if gpulock.ExclusiveHeld() {
				t.Error("job still holds exclusive GPU lock")
			}
			return p
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("job didn't reach a terminal step")
	return Progress{}
}

func TestJobOrderSuccess(t *testing.T) {
	calls := &jobCalls{}
	req := withJobRouter(t, calls, newJobRequest(t, calls, jobTestProvider{calls: calls}))
	startTestJob(t, req)
	if p := waitForTestJob(t); p.Step != StepDone || p.SessionID != req.SessionID {
		t.Errorf("unexpected progress: %+v", p)
	}
	calls.check(t, "unload", "generate", "save", "free", "load")
}

func TestJobFreesAndReloadsOnGenerateError(t *testing.T) {
	calls := &jobCalls{}
	provider := jobTestProvider{calls: calls, generate: func(context.Context) error {
		return errors.New("generation broke")
	}}
	req := withJobRouter(t, calls, newJobRequest(t, calls, provider))
	startTestJob(t, req)
	if p := waitForTestJob(t); p.Step != StepFailed || p.Err != "chat.image_generation_failed" {
		t.Errorf("unexpected progress: %+v", p)
	}
	calls.check(t, "unload", "generate", "free", "load")
}

func TestJobCancelInterruptsAndReloads(t *testing.T) {
	calls := &jobCalls{}
	started := make(chan struct{})
	provider := jobTestProvider{calls: calls, started: started, generate: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	req := withJobRouter(t, calls, newJobRequest(t, calls, provider))
	startTestJob(t, req)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("generation didn't start")
	}
	if p, ok := Status(); !ok || p.Step != StepGenerating || p.Done != 2 || p.Total != 5 {
		t.Errorf("unexpected generation progress: %+v, %v", p, ok)
	}
	if !Cancel() {
		t.Fatal("Cancel returned false for a running job")
	}
	if p := waitForTestJob(t); p.Step != StepCancelled {
		t.Errorf("unexpected progress: %+v", p)
	}
	calls.check(t, "unload", "generate", "interrupt", "free", "load")
}

func TestJobBusy(t *testing.T) {
	calls := &jobCalls{}
	req := newJobRequest(t, calls, jobTestProvider{calls: calls, generate: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}})
	release, ok := gpulock.TryShared()
	if !ok {
		t.Fatal("couldn't acquire shared GPU lock")
	}
	err := Start(req)
	release()
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("Start while shared lock held = %v, want ErrBusy", err)
	}
	startTestJob(t, req)
	if err := Start(req); !errors.Is(err, ErrBusy) {
		t.Errorf("second Start = %v, want ErrBusy", err)
	}
	Cancel()
	waitForTestJob(t)
}

func TestJobSkipsUnloadForRemoteChat(t *testing.T) {
	calls := &jobCalls{}
	req := withJobRouter(t, calls, newJobRequest(t, calls, jobTestProvider{calls: calls}))
	req.UnloadChat = false
	startTestJob(t, req)
	if p := waitForTestJob(t); p.Step != StepDone {
		t.Errorf("unexpected progress: %+v", p)
	}
	calls.check(t, "generate", "save", "free")
}

func TestJobReleasesLock(t *testing.T) {
	for _, outcome := range []Step{StepDone, StepFailed, StepCancelled} {
		t.Run(string(outcome), func(t *testing.T) {
			calls := &jobCalls{}
			provider := jobTestProvider{calls: calls}
			switch outcome {
			case StepFailed:
				provider.generate = func(context.Context) error { return errors.New("generation broke") }
			case StepCancelled:
				provider.generate = func(ctx context.Context) error {
					<-ctx.Done()
					return ctx.Err()
				}
			}
			startTestJob(t, newJobRequest(t, calls, provider))
			if outcome == StepCancelled {
				Cancel()
			}
			if p := waitForTestJob(t); p.Step != outcome {
				t.Errorf("unexpected progress: %+v", p)
			}
		})
	}
}

func TestJobGenerationDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := &jobCalls{}
		provider := jobTestProvider{calls: calls, generate: func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) != 10*time.Minute {
				t.Errorf("generation deadline = %v, %v", deadline, ok)
				return errors.New("missing generation deadline")
			}
			<-ctx.Done()
			return ctx.Err()
		}}
		startTestJob(t, newJobRequest(t, calls, provider))
		time.Sleep(10 * time.Minute)
		if p := waitForTestJob(t); p.Step != StepFailed {
			t.Errorf("unexpected progress: %+v", p)
		}
		calls.check(t, "generate", "interrupt", "free")
	})
}

func TestJobComfyCleansHistoryAfterSaveOrFetchFailure(t *testing.T) {
	for _, failFetch := range []bool{false, true} {
		name := "save"
		if failFetch {
			name = "fetch"
		}
		t.Run(name, func(t *testing.T) {
			calls := &jobCalls{}
			var seed int64 = -1
			png := testPNG(t, 64, 64)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prompt":
					calls.record("submit")
					var body struct {
						Prompt map[string]struct {
							Class  string `json:"class_type"`
							Inputs struct{ Seed int64 }
						}
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					calls.mu.Lock()
					defer calls.mu.Unlock()
					for _, node := range body.Prompt {
						if node.Class == "KSampler" {
							seed = node.Inputs.Seed
						}
					}
					if seed < 0 {
						t.Errorf("submitted seed = %d, want nonnegative seed", seed)
					}
					io.WriteString(w, `{"prompt_id":"example"}`)
				case "/history/example":
					io.WriteString(w, `{"example":{"outputs":{"7":{"images":[{"filename":"example.png","type":"output"}]}}}}`)
				case "/view":
					calls.record("fetch")
					if failFetch {
						http.Error(w, "fetch failed", http.StatusInternalServerError)
						return
					}
					w.Write(png)
				case "/history":
					calls.record("delete")
					var body map[string][]string
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !slices.Equal(body["delete"], []string{"example"}) {
						t.Errorf("delete body = %v, err = %v", body, err)
					}
				case "/free":
					calls.record("free")
				default:
					t.Errorf("unexpected ComfyUI request: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			provider := NewComfyProvider(func(context.Context) (string, error) {
				calls.record("ensure")
				if p, ok := Status(); !ok || p.Step != StepStartingEngine {
					t.Errorf("progress during ensure = %+v, %v", p, ok)
				}
				return srv.URL, nil
			}, func() {})
			req := newJobRequest(t, calls, provider)
			req.Settings.Seed = -1
			req.Save = func(img []byte, gotSeed int64) error {
				calls.record("save")
				calls.mu.Lock()
				defer calls.mu.Unlock()
				if !bytes.Equal(img, png) || gotSeed < 0 || gotSeed != seed {
					t.Errorf("saved %d bytes with seed %d, submitted seed %d", len(img), gotSeed, seed)
				}
				return errors.New("save failed")
			}
			startTestJob(t, req)
			if p := waitForTestJob(t); p.Step != StepFailed {
				t.Errorf("unexpected progress: %+v", p)
			}
			if failFetch {
				calls.check(t, "ensure", "submit", "fetch", "delete", "free")
			} else {
				calls.check(t, "ensure", "submit", "fetch", "save", "delete", "free")
			}
		})
	}
}

func TestJobRecoverGeneratePanic(t *testing.T) {
	calls := &jobCalls{}
	provider := jobTestProvider{calls: calls, generate: func(context.Context) error {
		panic("generation panic")
	}}
	startTestJob(t, newJobRequest(t, calls, provider))
	if p := waitForTestJob(t); p.Step != StepFailed || p.Detail != "generation panic" {
		t.Errorf("unexpected progress: %+v", p)
	}
	calls.check(t, "generate", "free")
}

type panicCleanupProvider struct{ jobTestProvider }

func (p panicCleanupProvider) cleanup(context.Context) error { panic("cleanup panic") }

func TestJobRecoverSaveAndCleanupPanics(t *testing.T) {
	for _, where := range []string{"save", "cleanup"} {
		t.Run(where, func(t *testing.T) {
			calls := &jobCalls{}
			provider := jobTestProvider{calls: calls}
			req := newJobRequest(t, calls, provider)
			if where == "save" {
				req.Save = func([]byte, int64) error { panic("save panic") }
			} else {
				req.Provider = panicCleanupProvider{provider}
			}
			startTestJob(t, req)
			if p := waitForTestJob(t); p.Step != StepFailed || p.Detail != where+" panic" {
				t.Errorf("unexpected progress: %+v", p)
			}
			if where == "save" {
				calls.check(t, "generate", "free")
			} else {
				calls.check(t, "generate", "save", "free")
			}
		})
	}
}

type jobTestTransport func(*http.Request) (*http.Response, error)

func (f jobTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestJobComfyWaitsForVRAMBeforeReload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := &jobCalls{}
		png := string(testPNG(t, 64, 64))
		stats := []int{100, 100, 100, 120}
		transport := http.DefaultTransport
		defer func() { http.DefaultTransport = transport }()
		http.DefaultTransport = jobTestTransport(func(r *http.Request) (*http.Response, error) {
			calls.record(r.URL.Path)
			var body string
			switch r.URL.Path {
			case "/models/unload", "/models/load":
				body = `{"success":true}`
			case "/prompt":
				body = `{"prompt_id":"image"}`
			case "/history/image":
				body = `{"image":{"outputs":{"7":{"images":[{"filename":"image.png"}]}}}}`
			case "/view":
				body = png
			case "/system_stats":
				if len(stats) == 0 {
					t.Error("unexpected extra VRAM sample")
					return nil, errors.New("no more samples")
				}
				body = fmt.Sprintf(`{"devices":[{"vram_free":%d}]}`, stats[0])
				stats = stats[1:]
			case "/history", "/free":
			default:
				t.Errorf("unexpected request %s", r.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		req := Request{
			Provider: NewComfyProvider(func(context.Context) (string, error) {
				return "http://comfy.test", nil
			}, nil),
			ChatBaseURL: "http://chat.test",
			ChatModel:   "chat-model",
			UnloadChat:  true,
			Save:        func([]byte, int64) error { return nil },
		}
		startTestJob(t, req)
		if p := waitForTestJob(t); p.Step != StepDone {
			t.Errorf("progress = %+v, want done", p)
		}
		calls.check(t, "/models/unload", "/prompt", "/history/image", "/view", "/history",
			"/system_stats", "/free", "/system_stats", "/system_stats", "/system_stats", "/models/load")
	})
}

type blockingFreeProvider struct {
	jobTestProvider
	finish chan struct{}
}

func (p blockingFreeProvider) Free(context.Context) error {
	<-p.finish
	return nil
}

func TestWaitIdleWaitsForCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := blockingFreeProvider{jobTestProvider: jobTestProvider{calls: &jobCalls{}}, finish: make(chan struct{})}
		startTestJob(t, newJobRequest(t, p.calls, p))
		if WaitIdle(time.Second) {
			t.Error("WaitIdle returned true during provider cleanup")
		}
		close(p.finish)
		if !WaitIdle(time.Second) || gpulock.ExclusiveHeld() {
			t.Fatal("job didn't finish and release the GPU after cleanup")
		}
	})
}
