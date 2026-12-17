// Package imageclient talks to Automatic1111/Forge and ComfyUI image backends.
package imageclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

// generateTimeout is far longer than backend_health.go's testTimeout:
// a single txt2img on CPU (or a cold checkpoint load) can take minutes.
const generateTimeout = 5 * time.Minute

// maxResponseBytes caps the decoded JSON body — a base64 PNG at 1024²
// is a few MiB; this leaves headroom without letting a misbehaving
// backend stream unbounded data into memory.
const maxResponseBytes = 64 << 20

var httpClient = &http.Client{Timeout: generateTimeout}

// GenerationParams' JSON tags are A1111's own txt2img field names.
type GenerationParams struct {
	Prompt         string  `json:"prompt"`
	NegativePrompt string  `json:"negative_prompt"`
	Steps          int     `json:"steps"`
	CFGScale       float64 `json:"cfg_scale"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	SamplerName    string  `json:"sampler_name"`
	Seed           int64   `json:"seed"` // -1 = random
}

type GenerationResult struct {
	Image []byte // raw image bytes (PNG from A1111)
	Seed  int64  // the seed actually used — resolved by the backend when -1 was asked for
}

// unloadTimeout: freeing VRAM is near-instant (observed: tens of ms),
// nothing like generateTimeout's "cold load can take minutes" case.
const unloadTimeout = 15 * time.Second

// UnloadCheckpoint asks the backend to free the checkpoint it's
// holding in VRAM — A1111/Forge's own POST /sdapi/v1/unload-checkpoint,
// confirmed live on Lord's Forge instance to actually release it
// (measured: ~7.1 GB back on a 12 GB card). Callers treat a failure
// here as best-effort, not fatal — the image that mattered already
// generated successfully; this just stops the backend from sitting on
// VRAM indefinitely afterwards. Fixes Lord's report: once an image
// finished, Forge never let the memory go, so the next chat message
// to llama.cpp OOM'd.
func UnloadCheckpoint(ctx context.Context, profile db.BackendProfile) error {
	ctx, cancel := context.WithTimeout(ctx, unloadTimeout)
	defer cancel()
	return postA1111(ctx, profile, "/sdapi/v1/unload-checkpoint")
}

// InterruptA1111 asks the backend to stop its current generation.
func InterruptA1111(ctx context.Context, profile db.BackendProfile) error {
	ctx, cancel := context.WithTimeout(ctx, unloadTimeout)
	defer cancel()
	return postA1111(ctx, profile, "/sdapi/v1/interrupt")
}

// ProgressA1111 reads the current sampling step and total step count.
func ProgressA1111(ctx context.Context, profile db.BackendProfile) (done, total int, err error) {
	ctx, cancel := context.WithTimeout(ctx, unloadTimeout)
	defer cancel()
	resp, err := requestA1111(ctx, profile, http.MethodGet, "/sdapi/v1/progress?skip_current_image=true")
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()

	var out struct {
		State struct {
			Step  int `json:"sampling_step"`
			Steps int `json:"sampling_steps"`
		} `json:"state"`
	}
	if err := decodeImageResponse(resp, &out); err != nil {
		return 0, 0, err
	}
	return out.State.Step, out.State.Steps, nil
}

func postA1111(ctx context.Context, profile db.BackendProfile, path string) error {
	resp, err := requestA1111(ctx, profile, http.MethodPost, path)
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

func requestA1111(ctx context.Context, profile db.BackendProfile, method, path string) (*http.Response, error) {
	url := strings.TrimRight(profile.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}
	if profile.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+profile.APIKey)
	}
	return doImageRequest(req)
}

func doImageRequest(req *http.Request) (*http.Response, error) {
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling image backend: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("image backend returned %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return resp, nil
}

func decodeImageResponse(resp *http.Response, out any) error {
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("decoding image backend response: %w", err)
	}
	return nil
}

func GenerateImage(ctx context.Context, profile db.BackendProfile, params GenerationParams) (GenerationResult, error) {
	body := struct {
		GenerationParams
		OverrideSettings map[string]string `json:"override_settings,omitempty"`
	}{GenerationParams: params}
	if profile.Model != "" {
		// A1111 restores its previously loaded checkpoint afterwards by
		// default (override_settings_restore_afterwards=true).
		body.OverrideSettings = map[string]string{"sd_model_checkpoint": profile.Model}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return GenerationResult{}, fmt.Errorf("encoding request: %w", err)
	}

	url := strings.TrimRight(profile.BaseURL, "/") + "/sdapi/v1/txt2img"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return GenerationResult{}, fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if profile.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+profile.APIKey)
	}

	resp, err := doImageRequest(req)
	if err != nil {
		return GenerationResult{}, err
	}
	defer resp.Body.Close()

	var out struct {
		Images []string `json:"images"`
		Info   string   `json:"info"` // itself a JSON document, encoded as a string
	}
	if err := decodeImageResponse(resp, &out); err != nil {
		return GenerationResult{}, err
	}
	if len(out.Images) == 0 {
		return GenerationResult{}, fmt.Errorf("image backend returned no images")
	}
	img, err := base64.StdEncoding.DecodeString(out.Images[0])
	if err != nil {
		return GenerationResult{}, fmt.Errorf("decoding image base64: %w", err)
	}

	result := GenerationResult{Image: img, Seed: params.Seed}
	var info struct {
		Seed *int64 `json:"seed"`
	}
	// A missing/unparseable info isn't worth failing a good image over —
	// the seed just stays what was requested.
	if json.Unmarshal([]byte(out.Info), &info) == nil && info.Seed != nil {
		result.Seed = *info.Seed
	}
	return result, nil
}
