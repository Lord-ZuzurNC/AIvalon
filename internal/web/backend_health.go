package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
)

// pingTimeout bounds the TCP-level healthcheck — short on purpose:
// this runs every 5s per profile (see backendProfilePingScript/the
// htmx "every 5s" trigger in settings.templ), so a slow/hanging dial
// shouldn't be allowed to pile up concurrent probes against a dead
// backend.
const pingTimeout = 3 * time.Second

// testTimeout is more generous — the Test button is a one-off click,
// not a recurring probe, so it can afford to wait for a cold-starting
// local Ollama/llama.cpp server to answer.
const testTimeout = 10 * time.Second

// pingBackend is the healthcheck: a bare TCP dial to baseURL's own
// host:port (falling back to 80/443 by scheme when the URL doesn't
// name one explicitly) — "is anything listening there at all",
// deliberately not an HTTP request. That keeps it cheap enough to
// run every 5s and meaningful even for a backend whose HTTP layer
// is misconfigured (wrong path, wrong auth): the socket either
// answers or it doesn't.
func pingBackend(baseURL string) error {
	host, port, err := hostPort(baseURL)
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), pingTimeout)
	if err != nil {
		return err
	}
	return conn.Close()
}

func hostPort(baseURL string) (host, port string, err error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", "", fmt.Errorf("invalid base URL: %w", err)
	}
	if u.Hostname() == "" {
		return "", "", fmt.Errorf("base URL has no host")
	}
	host = u.Hostname()
	port = u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return host, port, nil
}

// testBackendConnection is the "Test" button: an actual HTTP request,
// carrying the API key when one's set — a real exercise of the whole
// path (DNS, TCP, TLS, auth), not just the socket-level reachability
// pingBackend checks every 5s. Returns the listed model IDs (nil if
// the response's shape couldn't be parsed — still a success, since
// plenty of backends answer 200 without a standard body) so the
// caller can offer them as picks (see TestResult/modelFieldSelect)
// instead of free text.
//
// The probed path and response shape depend on profile.Kind:
//   - "llm" (default): the OpenAI-compatible /models endpoint most
//     backends (an OpenAI-style proxy, Ollama, llama.cpp's server,
//     LM Studio, ...) expose, body shaped {"data": [{"id": ...}]}.
//   - "image": A1111/Forge's /sdapi/v1/sd-models — A1111 never had a
//     bare /models route, so reusing the llm path always 404s here.
//     Body is a bare array of {"title": ...}; title (not model_name)
//     is what BackendProfile.Model/override_settings.sd_model_checkpoint
//     expects, so that's what gets returned.
func testBackendConnection(profile db.BackendProfile) (models []string, err error) {
	return probeModels(profile, testTimeout, nil)
}

func probeModels(profile db.BackendProfile, timeout time.Duration, limits map[string]int) (models []string, err error) {
	path := "models"
	if profile.Kind == "image" {
		path = "sdapi/v1/sd-models"
	}
	target, err := backendProbeURL(profile.BaseURL, path)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("invalid base URL: %w", err)
	}
	if profile.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+profile.APIKey)
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		return checkBackendRedirect(target, next, via)
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if profile.Kind == "image" {
		var items []struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
			return nil, nil
		}
		for _, it := range items {
			if it.Title != "" {
				models = append(models, it.Title)
			}
		}
		return models, nil
	}

	var payload struct {
		Data []struct {
			ID     string          `json:"id"`
			Status json.RawMessage `json:"status"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, nil
	}
	for _, d := range payload.Data {
		if d.ID != "" {
			models = append(models, d.ID)
			if limits != nil {
				limits[d.ID] = loadedContext(d.Status)
			}
		}
	}
	return models, nil
}

// backendProbeURL validates a configured profile's base URL before any
// request: http/https with a host only, no userinfo, query or fragment
// (ambiguous once a path is joined, and credentials belong in api_key),
// and the probed path is joined onto the parsed URL.
func backendProbeURL(baseURL, path string) (*url.URL, error) {
	raw := strings.TrimSpace(baseURL)
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid base URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("base URL must use http or https")
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("base URL has no host")
	}
	if u.User != nil {
		return nil, fmt.Errorf("base URL must not embed credentials; use the API key field")
	}
	if strings.ContainsAny(raw, "?#") {
		return nil, fmt.Errorf("base URL must not contain a query or fragment")
	}
	return u.JoinPath(path), nil
}

// backendOrigin is scheme://host:port with the default port filled in,
// lowercased; "" when baseURL has no usable http(s) origin.
func backendOrigin(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host, port, err := hostPort(u.String())
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + net.JoinHostPort(host, port))
}

// sameBackendOrigin gates reuse of a stored API key: it only follows the
// profile while scheme, host and port stay the same.
func sameBackendOrigin(a, b string) bool {
	oa := backendOrigin(a)
	return oa != "" && oa == backendOrigin(b)
}

// checkBackendRedirect keeps probes (and the API key) on the configured
// origin: same scheme, host and port on every hop, so no https→http
// downgrade and no hop to another port of the same machine.
func checkBackendRedirect(origin *url.URL, next *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 redirects")
	}
	if !sameBackendOrigin(origin.String(), next.URL.String()) {
		return fmt.Errorf("backend redirected outside its origin (%s)", next.URL.Redacted())
	}
	return nil
}

// llama.cpp router reports the actual launch arguments per model.
// Unknown or malformed metadata must not hide an otherwise usable model.
func loadedContext(raw json.RawMessage) int {
	var status struct{ Args []string }
	if json.Unmarshal(raw, &status) != nil {
		return 0
	}
	for i, arg := range status.Args {
		if arg == "--ctx-size" && i+1 < len(status.Args) {
			if n, err := strconv.Atoi(status.Args[i+1]); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}
