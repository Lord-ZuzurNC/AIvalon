package web

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// withImportServer serves body for every request and routes
// importHTTPClient's connections — whatever hostname the URL names — to
// it, so a "remote" whitelisted host can be exercised without the
// network. Restores the real client afterwards.
func withImportServer(t *testing.T, body []byte) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	orig := importHTTPClient
	c := *orig
	c.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	importHTTPClient = &c
	t.Cleanup(func() { importHTTPClient = orig })
}

var testPNG = append(append([]byte{}, pngSignature...), []byte("rest-of-png")...)

func TestFetchImportURL_LoopbackAllowsJSON(t *testing.T) {
	withImportServer(t, []byte(`{"data":{"name":"Merlin"}}`))
	for _, u := range []string{"http://127.0.0.1:1/card.json", "http://localhost:1/card.json", "http://[::1]:1/card.json"} {
		raw, _, err := fetchImportURL(u, nil)
		if err != nil || !strings.Contains(string(raw), "Merlin") {
			t.Fatalf("%s: expected JSON from loopback to pass, got %q, %v", u, raw, err)
		}
	}
}

func TestFetchImportURL_WhitelistedHostAllowsPNGAndJSON(t *testing.T) {
	whitelist := []string{"www.characterhub.org"}

	withImportServer(t, testPNG)
	if _, _, err := fetchImportURL("http://WWW.CharacterHub.org:8443/card.png", whitelist); err != nil {
		t.Fatalf("whitelisted host (case/port ignored) + PNG should pass, got %v", err)
	}

	withImportServer(t, []byte(`{"data":{"name":"Merlin"}}`))
	f := newFixture(t)
	handler := CharacterHandlers{DB: f.db, Cache: NewImportCache()}
	response := postImportURL(handler.ImportCharacterJSON, "url", "http://www.characterhub.org/card.json", false)
	if response.Code != http.StatusSeeOther || f.count(t, `SELECT count(*) FROM character_cards WHERE name = 'Merlin'`) != 1 {
		t.Fatalf("whitelisted JSON should import, got HTTP %d: %s", response.Code, response.Body)
	}

	withImportServer(t, []byte(`<!doctype html><title>Card page</title>`))
	response = postImportURL(handler.ImportCharacterJSON, "url", "http://www.characterhub.org/card", false)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "returned a web page") {
		t.Fatalf("whitelisted HTML should be rejected, got HTTP %d: %s", response.Code, response.Body)
	}
}

func TestFetchImportURL_UnlistedHostRejectedBeforeConnecting(t *testing.T) {
	// Nothing listens here and the real client is in use: if the gate
	// let it through, the error would be a dial/timeout failure instead.
	_, _, err := fetchImportURL("http://10.255.255.1:9/card.png", []string{"taverncard.com"})
	if err == nil {
		t.Fatal("expected an unlisted host to be rejected")
	}
	if !strings.Contains(err.Error(), "aren't allowed") || !strings.Contains(err.Error(), "Settings") {
		t.Fatalf("expected the whitelist error, got %v", err)
	}
	if strings.Contains(err.Error(), "fetching URL") || strings.Contains(err.Error(), "dial") {
		t.Fatalf("error suggests a connection was attempted: %v", err)
	}
	// Suffix tricks don't match: exact hostnames only.
	if err := checkImportHost(mustParseURL(t, "https://evil-taverncard.com/x.png"), []string{"taverncard.com"}); err == nil {
		t.Fatal("expected a non-exact host match to be rejected")
	}
}

func TestFetchImportURL_RedirectToUnlistedHostBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://192.168.1.1/admin", http.StatusFound)
	}))
	defer srv.Close()
	_, _, err := fetchImportURL(srv.URL+"/card.png", nil)
	if err == nil || !strings.Contains(err.Error(), "aren't allowed") {
		t.Fatalf("expected the redirect hop to be host-gated, got %v", err)
	}
}

func TestFetchImportURL_RedirectToLoopbackBlocked(t *testing.T) {
	// A whitelisted remote host bouncing to loopback is refused; a
	// loopback source redirecting within loopback still works.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/card.json" {
			w.Write([]byte(`{"data":{"name":"Merlin"}}`))
			return
		}
		http.Redirect(w, r, "http://"+r.URL.Query().Get("to")+"/card.json", http.StatusFound)
	}))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	orig := importHTTPClient
	c := *orig
	c.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	importHTTPClient = &c
	t.Cleanup(func() { importHTTPClient = orig })

	whitelist := []string{"www.characterhub.org"}
	for _, target := range []string{"127.0.0.1", "localhost", "[::1]"} {
		_, _, err := fetchImportURL(fmt.Sprintf("http://www.characterhub.org/go?to=%s:%d", target, port), whitelist)
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("redirect to %s: expected loopback refusal, got %v", target, err)
		}
	}
	raw, _, err := fetchImportURL(fmt.Sprintf("http://127.0.0.1:%d/go?to=localhost:%d", port, port), nil)
	if err != nil || !strings.Contains(string(raw), "Merlin") {
		t.Fatalf("loopback-to-loopback redirect should pass, got %q, %v", raw, err)
	}
}

func TestImportRedirect_NonHTTPSchemeBlocked(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/card.png", nil)
	req.URL = mustParseURL(t, "ftp://127.0.0.1/card.png")
	if err := importHTTPClient.CheckRedirect(req, []*http.Request{req}); err == nil {
		t.Fatal("expected a redirect to a non-HTTP scheme to be refused")
	}
}

// Loopback hops are covered end to end by
// TestFetchImportURL_RedirectToLoopbackBlocked; these are the other hop rules.
func TestImportRedirect_HopRules(t *testing.T) {
	ctx := context.WithValue(context.Background(), importWhitelistKey{}, []string{"taverncard.com"})
	hop := func(from, to string) error {
		first := httptest.NewRequest(http.MethodGet, from, nil).WithContext(ctx)
		next := httptest.NewRequest(http.MethodGet, to, nil).WithContext(ctx)
		return importHTTPClient.CheckRedirect(next, []*http.Request{first})
	}
	if err := hop("https://taverncard.com/a.png", "http://[::1]:1/x"); err == nil {
		t.Fatal("redirect from a remote host to loopback should be refused")
	}
	if err := hop("https://taverncard.com/a.png", "https://taverncard.com/b.png"); err != nil {
		t.Fatalf("whitelisted-to-whitelisted redirect should pass: %v", err)
	}
	if err := hop("http://127.0.0.1/a.png", "http://user:pw@127.0.0.1/b.png"); err == nil {
		t.Fatal("redirect carrying credentials should be refused")
	}
}

func TestFetchImportURL_CredentialsRejected(t *testing.T) {
	withImportServer(t, testPNG)
	for _, u := range []string{"http://user:pw@127.0.0.1:1/card.png", "https://token@taverncard.com/card.png"} {
		if _, _, err := fetchImportURL(u, []string{"taverncard.com"}); err == nil {
			t.Fatalf("%s: expected URL credentials to be refused", u)
		}
	}
}

func TestTrustedImportURL_RebuildsFromAllowedHost(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://WWW.CharacterHub.org:8443/a/card.png?v=2&x=%2F", "https://www.characterhub.org:8443/a/card.png?v=2&x=%2F"},
		{"http://[::1]:4140/c.json?q=1", "http://[::1]:4140/c.json?q=1"},
		{"http://[::1]/c.json", "http://[::1]/c.json"},
		{"http://LOCALHOST/c%20d.json#frag", "http://localhost/c%20d.json"},
		{"http://127.0.0.1:0080/c.json", "http://127.0.0.1:80/c.json"},
	}
	for _, c := range cases {
		u := mustParseURL(t, c.in)
		host, err := allowedImportHost(u, []string{"www.characterhub.org"})
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		got, err := trustedImportURL(u, host)
		if err != nil || got.String() != c.want {
			t.Fatalf("%s: got %v, %v; want %s", c.in, got, err, c.want)
		}
	}
	if _, err := trustedImportURL(mustParseURL(t, "http://127.0.0.1:99999/x"), "127.0.0.1"); err == nil {
		t.Fatal("out-of-range port should be refused")
	}
}

func mustParseURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
