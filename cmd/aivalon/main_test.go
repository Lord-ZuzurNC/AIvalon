package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestLLMsRoute(t *testing.T) {
	t.Chdir("../..")
	want, err := os.ReadFile("web/static/llms.txt")
	if err != nil {
		t.Fatal(err)
	}

	handler := (&sidecar{}).gate(newMux(nil, nil))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/llms.txt", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("GET /llms.txt returned %d, want %d", response.Code, http.StatusOK)
	}
	if got := response.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", got)
	}
	if response.Body.String() != string(want) {
		t.Error("response body does not match web/static/llms.txt")
	}
}
