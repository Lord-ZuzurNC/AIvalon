package imageclient

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

type imageTestTransport func(*http.Request) (*http.Response, error)

func (f imageTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func mockImageEndpoint(t *testing.T, method, path string, handler http.HandlerFunc) string {
	t.Helper()
	original := httpClient
	t.Cleanup(func() { httpClient = original })
	httpClient = &http.Client{Transport: imageTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != method || r.URL.Path != path {
			t.Errorf("got %s %s, want %s %s", r.Method, r.URL.Path, method, path)
		}
		if r.Body != nil {
			defer r.Body.Close()
		}
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Result(), nil
	})}
	return "http://image-backend.test"
}

func TestComfySubmitReturnsPromptID(t *testing.T) {
	graph := map[string]any{"1": map[string]any{"class_type": "SaveImage"}}
	var clientIDs []string
	baseURL := mockImageEndpoint(t, http.MethodPost, "/prompt", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ClientID string         `json:"client_id"`
			Prompt   map[string]any `json:"prompt"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if !reflect.DeepEqual(request.Prompt, graph) || request.ClientID == "" {
			t.Errorf("submit request = %+v", request)
		}
		clientIDs = append(clientIDs, request.ClientID)
		io.WriteString(w, `{"prompt_id":"queued-id"}`)
	})
	for range 2 {
		id, err := (ComfyClient{BaseURL: baseURL}).Submit(t.Context(), graph)
		if err != nil || id != "queued-id" {
			t.Fatalf("Submit = %q, %v", id, err)
		}
	}
	if len(clientIDs) != 2 || clientIDs[0] == clientIDs[1] {
		t.Errorf("expected a random client ID for each submission, got %v", clientIDs)
	}
}

func TestComfySubmitNodeErrors(t *testing.T) {
	baseURL := mockImageEndpoint(t, http.MethodPost, "/prompt", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"invalid prompt"},"node_errors":{"7":{"errors":[{"message":"checkpoint not found"}]}}}`)
	})
	_, err := (ComfyClient{BaseURL: baseURL}).Submit(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "node_errors") || !strings.Contains(err.Error(), "checkpoint not found") {
		t.Fatalf("Submit error = %v", err)
	}
}

func TestComfyWaitReadsOutput(t *testing.T) {
	polls := 0
	baseURL := mockImageEndpoint(t, http.MethodGet, "/history/queued-id", func(w http.ResponseWriter, r *http.Request) {
		polls++
		if polls < 3 {
			io.WriteString(w, `{}`)
			return
		}
		io.WriteString(w, `{"queued-id":{"outputs":{"8":{"images":[{"filename":"preview.png","subfolder":"","type":"temp"},{"filename":"aivalon.png","subfolder":"scenes","type":"output"}]}},"status":{"status_str":"success","completed":true}}}`)
	})
	updates := 0
	output, err := (ComfyClient{BaseURL: baseURL}).Wait(t.Context(), "queued-id", func(done, total int) {
		updates++
		if done != 0 || total != 0 {
			t.Errorf("progress = %d/%d, want indeterminate", done, total)
		}
	})
	if err != nil || output != (Output{Filename: "aivalon.png", Subfolder: "scenes"}) {
		t.Fatalf("Wait = %+v, %v", output, err)
	}
	if polls != 3 || updates == 0 {
		t.Errorf("got %d polls and %d progress updates", polls, updates)
	}
}

func TestComfyFreeBody(t *testing.T) {
	baseURL := mockImageEndpoint(t, http.MethodPost, "/free", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]bool
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if want := (map[string]bool{"unload_models": true, "free_memory": true}); !reflect.DeepEqual(body, want) {
			t.Errorf("free body = %v, want %v", body, want)
		}
	})
	if err := (ComfyClient{BaseURL: baseURL}).Free(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestComfyDeleteHistoryBody(t *testing.T) {
	baseURL := mockImageEndpoint(t, http.MethodPost, "/history", func(w http.ResponseWriter, r *http.Request) {
		var body map[string][]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if want := (map[string][]string{"delete": {"queued-id"}}); !reflect.DeepEqual(body, want) {
			t.Errorf("delete body = %v, want %v", body, want)
		}
	})
	if err := (ComfyClient{BaseURL: baseURL}).DeleteHistory(t.Context(), "queued-id"); err != nil {
		t.Fatal(err)
	}
}
