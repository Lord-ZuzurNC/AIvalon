package imagegen

import (
	"context"
	"errors"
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
	defer cancel()

	if req.UnloadChat {
		if err := llmclient.UnloadModel(ctx, req.ChatBaseURL, req.ChatModel); err != nil {
			log.Printf("image job for session %d: unloading chat model: %v", req.SessionID, err)
		}
	}

	var img []byte
	var seed int64
	var err error
	var timedOut bool
	if ctx.Err() == nil {
		job.Lock()
		job.progress.Step = StepStartingEngine
		job.Unlock()
		genCtx, stop := context.WithTimeout(ctx, generationTimeout)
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
	cancelled := ctx.Err() != nil
	job.cancel = nil
	if !cancelled && err == nil {
		job.progress.Step = StepSaving
	}
	job.Unlock()

	step, message, detail := StepDone, "", ""
	switch {
	case cancelled:
		step = StepCancelled
	case err == nil:
		err = req.Save(img, seed)
	}
	if err != nil && !cancelled {
		step, message, detail = StepFailed, "chat.image_generation_failed", err.Error()
		log.Printf("image job for session %d: %v", req.SessionID, err)
	}

	cleanup := func(action string, fn func(context.Context) error) {
		ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if err := fn(ctx); err != nil {
			log.Printf("image job for session %d: %s: %v", req.SessionID, action, err)
		}
	}
	if cancelled || timedOut {
		cleanup("interrupting image backend", req.Provider.Interrupt)
	}
	if provider, ok := req.Provider.(interface{ cleanup(context.Context) error }); ok {
		cleanup("deleting image engine output", provider.cleanup)
	}
	cleanup("freeing image backend", req.Provider.Free)
	if req.UnloadChat {
		cleanup("reloading chat model", func(ctx context.Context) error {
			return llmclient.LoadModel(ctx, req.ChatBaseURL, req.ChatModel)
		})
	}

	job.Lock()
	defer job.Unlock()
	release()
	job.progress.Step, job.progress.Err, job.progress.Detail = step, message, detail
	job.running = false
}
