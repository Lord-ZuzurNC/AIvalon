package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithSecurityHeaders(t *testing.T) {
	want := map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "no-referrer",
		"Cross-Origin-Resource-Policy": "same-origin",
	}
	// SSE streaming must still work through the middleware.
	h := WithSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: hi\n\n"))
		w.(http.Flusher).Flush()
	}))
	for _, path := range []string{"/", "/static/uploads/x.png", "/chat/1/stream"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		for k, v := range want {
			if got := rec.Header().Get(k); got != v {
				t.Errorf("%s: %s = %q, want %q", path, k, got, v)
			}
		}
		csp := rec.Header().Get("Content-Security-Policy")
		for _, d := range []string{"frame-ancestors 'none'", "object-src 'none'", "base-uri 'self'", "form-action 'self'"} {
			if !strings.Contains(csp, d) {
				t.Errorf("%s: CSP %q missing %q", path, csp, d)
			}
		}
		// Inline scripts, htmx and SSE must keep working: no script/connect/default restriction.
		for _, d := range []string{"script-src", "connect-src", "default-src"} {
			if strings.Contains(csp, d) {
				t.Errorf("%s: CSP %q must not set %s", path, csp, d)
			}
		}
		if !rec.Flushed || rec.Body.String() != "data: hi\n\n" {
			t.Errorf("%s: SSE body/flush lost: %q flushed=%v", path, rec.Body.String(), rec.Flushed)
		}
	}
}
