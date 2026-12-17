package imagegen

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/gpulock"
	"github.com/Lord-ZuzurNC/AIvalon/internal/llmclient"
)

type Request struct {
	SessionID              int64
	Scene                  Scene
	Settings               Settings
	Provider               Provider
	ChatBaseURL, ChatModel string
	UnloadChat             bool
	Save                   func(img []byte, seed int64) error
}

type Step string

const (
	StepFreeingChat    Step = "freeing_chat"
	StepStartingEngine Step = "starting_engine"
	StepGenerating     Step = "generating"
	StepSaving         Step = "saving"
	StepDone           Step = "done"
	StepFailed         Step = "failed"
	StepCancelled      Step = "cancelled"
)

type Progress struct {
	SessionID   int64
	Step        Step
	Done, Total int
	Err         string // Translation key for a failed job.
	Detail      string // Error text for a failed job.
}

var ErrBusy = errors.New("GPU is busy")

const (
	generationTimeout = 10 * time.Minute
	cleanupTimeout    = 15 * time.Second
)

var job struct {
	sync.Mutex
	progress Progress
	running  bool
	cancel   context.CancelFunc
	done     chan struct{}
}

// Start reserves the GPU and runs the generation job in the background.
func Start(req Request) error {
	job.Lock()
	defer job.Unlock()
	if job.running {
		return ErrBusy
	}
	release, ok := gpulock.TryExclusive()
	if !ok {
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(context.Background())
	job.running, job.cancel = true, cancel
	job.done = make(chan struct{})
	job.progress = Progress{SessionID: req.SessionID, Step: StepStartingEngine}
	if req.UnloadChat {
		job.progress.Step = StepFreeingChat
	}
	go runJob(ctx, cancel, req, release)
	return nil
}

// Status reports progress for the current or most recent job.
func Status() (Progress, bool) {
	job.Lock()
	defer job.Unlock()
	return job.progress, job.progress.Step != ""
}

// WaitIdle waits for the current job to finish cleanup and release the GPU.
func WaitIdle(timeout time.Duration) bool {
	job.Lock()
	done := job.done
	job.Unlock()
	if done == nil {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
}

// Cancel stops generation and lets the job interrupt the provider before
// cleaning up. A Save already in progress is allowed to finish.
func Cancel() bool {
	job.Lock()
	defer job.Unlock()
	return cancelLocked()
}

// CancelSession cancels only a job belonging to sessionID.
func CancelSession(sessionID int64) bool {
	job.Lock()
	defer job.Unlock()
	return job.progress.SessionID == sessionID && cancelLocked()
}

func cancelLocked() bool {
	if job.cancel == nil {
		return false
	}
	job.cancel()
	job.cancel = nil
	return true
}

func runJob(ctx context.Context, cancel context.CancelFunc, req Request, release func()) {
	step, message, detail := StepDone, "", ""
	fail := func(text string) {
		step, message, detail = StepFailed, "chat.image_generation_failed", text
		log.Printf("image job for session %d: %s", req.SessionID, text)
	}
	defer func() {
		job.Lock()
		defer job.Unlock()
		release()
		job.progress.Step, job.progress.Err, job.progress.Detail = step, message, detail
		job.running, job.cancel = false, nil
		close(job.done)
	}()
	defer cancel()

	var cancelled, timedOut bool
	defer func() {
		if value := recover(); value != nil {
			fail(fmt.Sprint(value))
			job.Lock()
			cancelled = ctx.Err() != nil
			job.cancel = nil
			job.Unlock()
		}
		cleanup := func(action string, fn func(context.Context) error) {
			defer func() {
				if value := recover(); value != nil {
					fail(fmt.Sprint(value))
				}
			}()
			ctx, stop := context.WithTimeout(context.Background(), cleanupTimeout)
			defer stop()
			if err := fn(ctx); err != nil {
				log.Printf("image job for session %d: %s: %v", req.SessionID, action, err)
			}
		}
		if cancelled || timedOut {
			cleanup("interrupting image backend", func(ctx context.Context) error {
				return req.Provider.Interrupt(ctx)
			})
		}
		if provider, ok := req.Provider.(interface{ cleanup(context.Context) error }); ok {
			cleanup("deleting image engine output", provider.cleanup)
		}
		provider, isComfy := req.Provider.(*comfyProvider)
		if isComfy {
			cleanup("freeing image backend", func(ctx context.Context) error {
				return provider.free(ctx, req.UnloadChat)
			})
		} else {
			cleanup("freeing image backend", func(ctx context.Context) error {
				return req.Provider.Free(ctx)
			})
		}
		if req.UnloadChat {
			cleanup("reloading chat model", func(ctx context.Context) error {
				return llmclient.LoadModel(ctx, req.ChatBaseURL, req.ChatModel)
			})
		}
		if isComfy && provider.sweepOutputs != nil {
			cleanup("sweeping image engine output", func(context.Context) error {
				return provider.sweepOutputs()
			})
		}
	}()

	if req.UnloadChat {
		if err := llmclient.UnloadModel(ctx, req.ChatBaseURL, req.ChatModel); err != nil {
			log.Printf("image job for session %d: unloading chat model: %v", req.SessionID, err)
		}
	}

	var img []byte
	var seed int64
	var err error
	if ctx.Err() == nil {
		job.Lock()
		job.progress.Step = StepStartingEngine
		job.Unlock()
		genCtx, stop := context.WithTimeout(ctx, generationTimeout)
		defer stop()
		img, seed, err = req.Provider.Generate(genCtx, req.Scene, req.Settings, func(done, total int) {
			job.Lock()
			defer job.Unlock()
			job.progress.Step = StepGenerating
			job.progress.Done, job.progress.Total = done, total
		})
		timedOut = errors.Is(genCtx.Err(), context.DeadlineExceeded)
		stop()
		if timedOut {
			err = context.DeadlineExceeded
		}
	}

	job.Lock()
	cancelled = ctx.Err() != nil
	job.cancel = nil
	if !cancelled && err == nil {
		job.progress.Step = StepSaving
	}
	job.Unlock()

	switch {
	case cancelled:
		step = StepCancelled
	case err == nil:
		err = req.Save(img, seed)
	}
	if err != nil && !cancelled {
		fail(err.Error())
	}
}
