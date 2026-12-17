package imageclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ComfyClient talks to the ComfyUI HTTP API.
type ComfyClient struct {
	BaseURL string
}

// Output identifies a saved image in ComfyUI's output directory.
type Output struct {
	Filename  string
	Subfolder string
}

func (c ComfyClient) Submit(ctx context.Context, graph map[string]any) (promptID string, err error) {
	var result struct {
		PromptID string `json:"prompt_id"`
	}
	body := map[string]any{"client_id": rand.Text(), "prompt": graph}
	if err := c.jsonRequest(ctx, http.MethodPost, "/prompt", body, &result); err != nil {
		return "", err
	}
	if result.PromptID == "" {
		return "", errors.New("ComfyUI returned no prompt ID")
	}
	return result.PromptID, nil
}

type comfyHistoryEntry struct {
	Status struct {
		State string `json:"status_str"`
	} `json:"status"`
	Outputs map[string]struct {
		Images []struct {
			Output
			Type string
		}
	}
}

// Wait polls for a prompt's result. The history API exposes no sampling steps.
func (c ComfyClient) Wait(ctx context.Context, promptID string, progress func(done, total int)) (Output, error) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	path := "/history/" + url.PathEscape(promptID)
	for {
		if progress != nil {
			progress(0, 0)
		}
		var history map[string]comfyHistoryEntry
		if err := c.jsonRequest(ctx, http.MethodGet, path, nil, &history); err != nil {
			return Output{}, err
		}
		if entry, ok := history[promptID]; ok {
			if entry.Status.State == "error" {
				return Output{}, errors.New("ComfyUI failed to generate the image")
			}
			for _, node := range entry.Outputs {
				for _, image := range node.Images {
					if image.Filename != "" && (image.Type == "output" || image.Type == "") {
						return image.Output, nil
					}
				}
			}
			return Output{}, errors.New("ComfyUI returned no output image")
		}
		select {
		case <-ctx.Done():
			return Output{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (c ComfyClient) Fetch(ctx context.Context, o Output) ([]byte, error) {
	query := url.Values{"filename": {o.Filename}, "subfolder": {o.Subfolder}, "type": {"output"}}
	resp, err := c.request(ctx, http.MethodGet, "/view?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	image, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(image) > maxResponseBytes {
		return nil, errors.New("ComfyUI image exceeds the response size limit")
	}
	return image, nil
}

func (c ComfyClient) Free(ctx context.Context) error {
	return c.jsonRequest(ctx, http.MethodPost, "/free", map[string]bool{"unload_models": true, "free_memory": true}, nil)
}

func (c ComfyClient) Interrupt(ctx context.Context, promptID string) error {
	return c.jsonRequest(ctx, http.MethodPost, "/interrupt", map[string]string{"prompt_id": promptID}, nil)
}

func (c ComfyClient) DeleteQueued(ctx context.Context, promptID string) error {
	return c.jsonRequest(ctx, http.MethodPost, "/queue", map[string][]string{"delete": {promptID}}, nil)
}

func (c ComfyClient) DeleteHistory(ctx context.Context, promptID string) error {
	return c.jsonRequest(ctx, http.MethodPost, "/history", map[string][]string{"delete": {promptID}}, nil)
}

func (c ComfyClient) Healthy(ctx context.Context) bool {
	return c.jsonRequest(ctx, http.MethodGet, "/system_stats", nil, nil) == nil
}

type comfyDevice struct {
	Name     string
	VRAMFree *uint64 `json:"vram_free"`
}

// SystemDevice reads the primary compute device from the sidecar's health endpoint.
func (c ComfyClient) SystemDevice(ctx context.Context) (string, error) {
	device, err := c.primaryDevice(ctx)
	return device.Name, err
}

func (c ComfyClient) VRAMFree(ctx context.Context) (uint64, error) {
	device, err := c.primaryDevice(ctx)
	if err != nil {
		return 0, err
	}
	if device.VRAMFree == nil {
		return 0, errors.New("ComfyUI returned no free VRAM measurement")
	}
	return *device.VRAMFree, nil
}

func (c ComfyClient) primaryDevice(ctx context.Context) (comfyDevice, error) {
	var stats struct {
		Devices []comfyDevice
	}
	if err := c.jsonRequest(ctx, http.MethodGet, "/system_stats", nil, &stats); err != nil {
		return comfyDevice{}, err
	}
	if len(stats.Devices) == 0 {
		return comfyDevice{}, nil
	}
	return stats.Devices[0], nil
}

func (c ComfyClient) jsonRequest(ctx context.Context, method, path string, body, result any) error {
	ctx, cancel := context.WithTimeout(ctx, unloadTimeout)
	defer cancel()
	resp, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if result != nil {
		return decodeImageResponse(resp, result)
	}
	return nil
}

func (c ComfyClient) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding request: %w", err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, reader)
	if err != nil {
		return nil, fmt.Errorf("building request: %w", err)
	}
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return doImageRequest(req)
}
