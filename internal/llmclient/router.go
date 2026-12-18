package llmclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// UnloadModel asks the llama.cpp router to unload the model and wait for it.
func UnloadModel(ctx context.Context, baseURL, model string) error {
	return postRouterModel(ctx, baseURL, "/models/unload?wait=1", model)
}

// LoadModel asks the llama.cpp router to load the model.
func LoadModel(ctx context.Context, baseURL, model string) error {
	return postRouterModel(ctx, baseURL, "/models/load", model)
}

func postRouterModel(ctx context.Context, baseURL, endpoint, model string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	payload, err := json.Marshal(map[string]string{"model": model})
	if err != nil {
		return err
	}
	root := strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, root+endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("building llama.cpp router request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("calling llama.cpp router: %w", err)
	}
	defer resp.Body.Close()

	const maxBody = 4096
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	var result struct {
		Success bool `json:"success"`
	}
	if err == nil && len(body) <= maxBody && resp.StatusCode == http.StatusOK &&
		json.Unmarshal(body, &result) == nil && result.Success {
		return nil
	}
	// The router already slept or unloaded it: nothing left to unload.
	if err == nil && strings.HasPrefix(endpoint, "/models/unload") && resp.StatusCode == http.StatusBadRequest &&
		bytes.Contains(body, []byte("model is not running")) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("llama.cpp router returned %s: %s: %w", resp.Status, body[:min(len(body), maxBody)], err)
	}
	return fmt.Errorf("llama.cpp router returned %s: %s", resp.Status, body[:min(len(body), maxBody)])
}
