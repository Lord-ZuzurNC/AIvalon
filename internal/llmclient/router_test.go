package llmclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnloadModelPostsWaitAndModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/models/unload" || r.URL.Query().Get("wait") != "1" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "local-model" {
			t.Errorf("unexpected body: %v, error: %v", body, err)
		}
		fmt.Fprint(w, `{"success":true}`)
	}))
	defer server.Close()

	if err := UnloadModel(context.Background(), server.URL, "local-model"); err != nil {
		t.Fatal(err)
	}
}

func TestLoadModelStripsV1(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/models/load" || r.URL.RawQuery != "" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "local-model" {
			t.Errorf("unexpected body: %v, error: %v", body, err)
		}
		fmt.Fprint(w, `{"success":true}`)
	}))
	defer server.Close()

	if err := LoadModel(context.Background(), server.URL+"/v1", "local-model"); err != nil {
		t.Fatal(err)
	}
}

func TestUnloadModelErrorOnFalse(t *testing.T) {
	const body = `{"success":false}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, body)
	}))
	defer server.Close()

	err := UnloadModel(context.Background(), server.URL, "local-model")
	if err == nil || !strings.Contains(err.Error(), "200 OK") || !strings.Contains(err.Error(), body) {
		t.Fatalf("got %v, want an error with the status and response body", err)
	}
}

func TestUnloadModelNotRunningIsSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"code":400,"message":"model is not running","type":"invalid_request_error"}}`)
	}))
	defer server.Close()

	if err := UnloadModel(context.Background(), server.URL, "local-model"); err != nil {
		t.Fatalf("unloading a sleeping model: %v", err)
	}
	if err := LoadModel(context.Background(), server.URL, "local-model"); err == nil {
		t.Fatal("load must still report a 400")
	}
}
