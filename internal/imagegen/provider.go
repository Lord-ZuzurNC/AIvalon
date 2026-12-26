package imagegen

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/imageclient"
)

// Provider runs one image generation at a time for the job.
type Provider interface {
	Generate(ctx context.Context, sc Scene, st Settings, progress func(done, total int)) (img []byte, seed int64, err error)
	Free(ctx context.Context) error
	Interrupt(ctx context.Context) error
}

type comfyProvider struct {
	ensure       func(context.Context) (string, error)
	touch        func()
	removeOutput func(imageclient.Output) error
	sweepOutputs func() error
	client       imageclient.ComfyClient
	promptID     string
	output       imageclient.Output
}

func NewComfyProvider(ensure func(context.Context) (baseURL string, err error), touch func()) Provider {
	return NewComfyProviderWithOutputCleanup(ensure, touch, nil, nil)
}

func NewComfyProviderWithOutputCleanup(ensure func(context.Context) (string, error), touch func(), removeOutput func(imageclient.Output) error, sweepOutputs func() error) Provider {
	return &comfyProvider{ensure: ensure, touch: touch, removeOutput: removeOutput, sweepOutputs: sweepOutputs}
}

func (p *comfyProvider) Generate(ctx context.Context, sc Scene, st Settings, progress func(int, int)) ([]byte, int64, error) {
	baseURL, err := p.ensure(ctx)
	if err != nil {
		return nil, 0, err
	}
	p.client = imageclient.ComfyClient{BaseURL: baseURL}
	if p.touch != nil {
		p.touch()
		defer p.touch()
	}

	randomSeed := st.Seed == -1
	if randomSeed {
		st.Seed = rand.Int64()
	}
	img, err := p.attempt(ctx, sc, st, progress)
	if !randomSeed || !errors.Is(err, errVisual) {
		return img, st.Seed, err
	}
	// A random seed made a broken image: drop it and try one other seed.
	if ctx.Err() != nil {
		return nil, st.Seed, ctx.Err()
	}
	if cleanupErr := p.cleanup(ctx); cleanupErr != nil {
		return nil, st.Seed, errors.Join(err, cleanupErr)
	}
	log.Printf("ComfyUI image rejected (%v), retrying with a new seed", err)
	for first := st.Seed; st.Seed == first; {
		st.Seed = rand.Int64()
	}
	img, err = p.attempt(ctx, sc, st, progress)
	return img, st.Seed, err
}

// attempt runs one ComfyUI prompt and checks the result before it reaches the job.
func (p *comfyProvider) attempt(ctx context.Context, sc Scene, st Settings, progress func(int, int)) ([]byte, error) {
	graph := BuildWorkflow(sc, st)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Once submission starts, let the bounded HTTP request return its
	// prompt ID so a concurrent cancellation can interrupt that prompt.
	submitCtx := context.WithoutCancel(ctx)
	if deadline, ok := ctx.Deadline(); ok {
		var stop context.CancelFunc
		submitCtx, stop = context.WithDeadline(submitCtx, deadline)
		defer stop()
	}
	var err error
	p.promptID, err = p.client.Submit(submitCtx, graph)
	if err != nil {
		return nil, err
	}
	output, err := p.client.Wait(ctx, p.promptID, func(done, total int) {
		if p.touch != nil {
			p.touch()
		}
		if progress != nil {
			progress(done, total)
		}
	})
	if err != nil {
		return nil, err
	}
	p.output = output
	img, err := p.client.Fetch(ctx, output)
	if err == nil {
		err = checkImage(img, sc, st)
	}
	if err != nil {
		return nil, err
	}
	return img, nil
}

// cleanup keeps the prompt ID available for interruption and deletes the
// history and PNG after the job has attempted to save the image.
func (p *comfyProvider) cleanup(ctx context.Context) error {
	if p.promptID == "" {
		return nil
	}
	id := p.promptID
	p.promptID = ""
	err := p.client.DeleteHistory(ctx, id)
	output := p.output
	p.output = imageclient.Output{}
	if p.removeOutput != nil && output.Filename != "" {
		err = errors.Join(err, p.removeOutput(output))
	}
	return err
}

func (p *comfyProvider) Free(ctx context.Context) error {
	return p.free(ctx, false)
}

func (p *comfyProvider) free(ctx context.Context, waitForVRAM bool) error {
	if p.client.BaseURL == "" {
		return nil
	}
	client := p.client
	p.client = imageclient.ComfyClient{}
	if !waitForVRAM {
		return client.Free(ctx)
	}
	baselineCtx, cancel := context.WithTimeout(ctx, time.Second)
	before, statsErr := client.VRAMFree(baselineCtx)
	cancel()
	if err := client.Free(ctx); err != nil {
		return err
	}
	if statsErr != nil {
		return nil
	}
	waitCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	// ComfyUI handles /free on a worker tick. Allow one tick before
	// interpreting flat samples as a settled reading.
	settleAfter := time.Now().Add(1200 * time.Millisecond)
	previous := before
	for {
		select {
		case <-waitCtx.Done():
			return nil
		case tick := <-ticker.C:
			free, err := client.VRAMFree(waitCtx)
			if err != nil || free > before || (!tick.Before(settleAfter) && free <= previous) {
				return nil
			}
			previous = free
		}
	}
}

func (p *comfyProvider) Interrupt(ctx context.Context) error {
	if p.promptID == "" {
		return nil
	}
	// A stalled queue request must leave time for the interrupt attempt.
	queueCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	err := p.client.DeleteQueued(queueCtx, p.promptID)
	cancel()
	return errors.Join(err, p.client.Interrupt(ctx, p.promptID))
}

type a1111Provider struct {
	profile db.BackendProfile
}

func NewA1111Provider(p db.BackendProfile) Provider {
	return a1111Provider{profile: p}
}

func (p a1111Provider) Generate(ctx context.Context, sc Scene, st Settings, progress func(int, int)) ([]byte, int64, error) {
	if progress != nil {
		progress(0, 0)
		pollCtx, stop := context.WithCancel(ctx)
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-pollCtx.Done():
					return
				case <-ticker.C:
					if done, total, err := imageclient.ProgressA1111(pollCtx, p.profile); err == nil {
						progress(done, total)
					}
				}
			}
		}()
		defer func() {
			stop()
			<-finished
		}()
	}

	profile := p.profile
	if st.Checkpoint != "" {
		profile.Model = st.Checkpoint
	}
	result, err := imageclient.GenerateImage(ctx, profile, imageclient.GenerationParams{
		Prompt: joinPrompt(FlattenScene(sc), st.StyleSuffix), NegativePrompt: st.NegativePrompt,
		Steps: st.Steps, CFGScale: st.CFG, Width: st.Width, Height: st.Height,
		SamplerName: st.Sampler, Seed: st.Seed,
	})
	return result.Image, result.Seed, err
}

func (p a1111Provider) Free(ctx context.Context) error {
	return imageclient.UnloadCheckpoint(ctx, p.profile)
}

func (p a1111Provider) Interrupt(ctx context.Context) error {
	return imageclient.InterruptA1111(ctx, p.profile)
}
