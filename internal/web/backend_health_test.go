package web

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/db"
	"github.com/Lord-ZuzurNC/AIvalon/internal/i18n"
)

func TestHostPort(t *testing.T) {
	cases := []struct {
		url      string
		wantHost string
		wantPort string
	}{
		{"http://127.0.0.1:11434/v1", "127.0.0.1", "11434"},
		{"http://127.0.0.1/v1", "127.0.0.1", "80"},
		{"https://api.example.com/v1", "api.example.com", "443"},
	}
	for _, c := range cases {
		host, port, err := hostPort(c.url)
		if err != nil {
			t.Fatalf("hostPort(%q): %v", c.url, err)
		}
		if host != c.wantHost || port != c.wantPort {
			t.Fatalf("hostPort(%q) = %q, %q; want %q, %q", c.url, host, port, c.wantHost, c.wantPort)
		}
	}
}

func TestHostPort_Invalid(t *testing.T) {
	if _, _, err := hostPort("not a url, no host at all"); err == nil {
		t.Fatal("expected a hostless string to error")
	}
}

func TestPingBackend(t *testing.T) {
	// A real listener: pingBackend must succeed against it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	if err := pingBackend("http://" + ln.Addr().String() + "/v1"); err != nil {
		t.Fatalf("expected ping to succeed against a real listener: %v", err)
	}

	// An address nothing listens on: pingBackend must fail.
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadAddr := deadLn.Addr().String()
	deadLn.Close() // free the port, nothing listens on it anymore

	if err := pingBackend("http://" + deadAddr + "/v1"); err == nil {
		t.Fatal("expected ping to fail against a closed port")
	}
}

// TestTestBackendConnection_ImageKind locks in the A1111/Forge-specific
// path: no bare /models route exists on that API, so an "image" profile
// must probe /sdapi/v1/sd-models and read "title" (not "model_name") —
// title is the exact string override_settings.sd_model_checkpoint wants.
func TestTestBackendConnection_ImageKind(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		json.NewEncoder(w).Encode([]map[string]string{
			{"title": "Juggernaut-XL_v9_RunDiffusionPhoto_v2.safetensors", "model_name": "Juggernaut-XL_v9_RunDiffusionPhoto_v2"},
		})
	}))
	defer srv.Close()

	models, err := testBackendConnection(db.BackendProfile{Kind: "image", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("testBackendConnection: %v", err)
	}
	if gotPath != "/sdapi/v1/sd-models" {
		t.Fatalf("probed path = %q, want /sdapi/v1/sd-models", gotPath)
	}
	if len(models) != 1 || models[0] != "Juggernaut-XL_v9_RunDiffusionPhoto_v2.safetensors" {
		t.Fatalf("models = %v, want the one title", models)
	}
}

// TestTestBackendConnection_LLMKind confirms the pre-existing /models
// behaviour is untouched by the image-kind branch above.
func TestTestBackendConnection_LLMKind(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"id": "llama3"}},
		})
	}))
	defer srv.Close()

	models, err := testBackendConnection(db.BackendProfile{Kind: "llm", BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("testBackendConnection: %v", err)
	}
	if gotPath != "/models" {
		t.Fatalf("probed path = %q, want /models", gotPath)
	}
	if len(models) != 1 || models[0] != "llama3" {
		t.Fatalf("models = %v, want [llama3]", models)
	}
}

// TestProfileTest_ThreadsKindFromForm is the regression test for the
// real bug: testBackendConnection branching on Kind is useless if the
// "Test connection" HTTP handler never reads "kind" off the form in
// the first place. ProfileTest must build its probe profile with the
// form's kind, not leave it at the Go zero value "".
func TestProfileTest_ThreadsKindFromForm(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		json.NewEncoder(w).Encode([]map[string]string{{"title": "ponyDiffusionV6XL.safetensors"}})
	}))
	defer srv.Close()

	form := url.Values{"kind": {"image"}, "base_url": {srv.URL}}
	req := httptest.NewRequest(http.MethodPost, "/settings/backend-profiles/test", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()

	(SettingsHandlers{}).ProfileTest(w, req)

	if gotPath != "/sdapi/v1/sd-models" {
		t.Fatalf("ProfileTest probed %q, want /sdapi/v1/sd-models — kind=image from the form never reached the profile", gotPath)
	}
}

func TestBackendProbeURL(t *testing.T) {
	for base, want := range map[string]string{
		"http://127.0.0.1:8080/v1":  "http://127.0.0.1:8080/v1/models",
		"http://127.0.0.1:8080/v1/": "http://127.0.0.1:8080/v1/models",
		"https://api.example.com":   "https://api.example.com/models",
	} {
		u, err := backendProbeURL(base, "models")
		if err != nil || u.String() != want {
			t.Fatalf("backendProbeURL(%q) = %v, %v; want %q", base, u, err, want)
		}
	}
	for _, bad := range []string{"file:///etc/passwd", "gopher://127.0.0.1/", "127.0.0.1:8080", "http:///v1", "",
		"http://user:pass@127.0.0.1:8080/v1", "http://127.0.0.1:8080/v1?x=1", "http://127.0.0.1:8080/v1?", "http://127.0.0.1:8080/v1#frag"} {
		if _, err := backendProbeURL(bad, "models"); err == nil {
			t.Fatalf("backendProbeURL(%q) should be rejected", bad)
		}
	}
}

func TestProbeModels_RedirectStaysOnBackendHost(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect left the backend host; Authorization=%q", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	otherURL, _ := url.Parse(other.URL)
	// localhost vs 127.0.0.1: same machine, different host name.
	target := "http://localhost:" + otherURL.Port() + "/models"
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	}))
	defer backend.Close()
	_, err := probeModels(db.BackendProfile{BaseURL: backend.URL + "/v1", APIKey: "secret"}, testTimeout, nil)
	if err == nil || !strings.Contains(err.Error(), "outside its origin") {
		t.Fatalf("expected the cross-host redirect to be refused, got %v", err)
	}
}

func TestProbeModels_SameHostRedirectFollowed(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			http.Redirect(w, r, "/v2/models", http.StatusFound)
			return
		}
		w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	defer backend.Close()
	models, err := probeModels(db.BackendProfile{BaseURL: backend.URL + "/v1"}, testTimeout, nil)
	if err != nil || len(models) != 1 || models[0] != "m1" {
		t.Fatalf("same-host redirect should be followed, got %v, %v", models, err)
	}
}

func TestSameBackendOrigin(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"http://127.0.0.1:8080/v1", "http://127.0.0.1:8080/v2/", true},
		{"http://LocalHost/v1", "http://localhost:80/v1", true},
		{"https://api.example.com/v1", "https://api.example.com:443/x", true},
		{"https://api.example.com/v1", "http://api.example.com/v1", false},
		{"http://127.0.0.1:8080/v1", "http://127.0.0.1:8081/v1", false},
		{"https://api.example.com/v1", "https://evil.example/v1", false},
		{"", "", false},
		{"ftp://h/x", "ftp://h/x", false},
	} {
		if got := sameBackendOrigin(c.a, c.b); got != c.want {
			t.Errorf("sameBackendOrigin(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestCheckBackendRedirect_StrictOrigin(t *testing.T) {
	origin, _ := url.Parse("https://api.example.com/v1/models")
	for next, ok := range map[string]bool{
		"https://api.example.com/v2/models":     true,
		"http://api.example.com/v1/models":      false, // downgrade
		"https://api.example.com:8443/v1":       false, // port change
		"https://other.example.com/v1/models":   false,
		"https://user:pw@api.example.com:444/x": false,
	} {
		u, _ := url.Parse(next)
		err := checkBackendRedirect(origin, &http.Request{URL: u}, nil)
		if (err == nil) != ok {
			t.Errorf("redirect to %s: err=%v, want allowed=%v", next, err, ok)
		}
		if err != nil && strings.Contains(err.Error(), "pw") {
			t.Errorf("redirect error leaks password: %v", err)
		}
	}
}

func newKeyedProfileDB(t *testing.T, baseURL string) (SettingsHandlers, db.BackendProfile) {
	t.Helper()
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlDB.Close() })
	id, err := db.CreateBackendProfile(sqlDB, db.BackendProfile{Name: "Remote", Kind: "llm", BaseURL: baseURL, APIKey: "stored-secret"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := db.GetBackendProfile(sqlDB, id)
	if err != nil {
		t.Fatal(err)
	}
	return SettingsHandlers{DB: sqlDB}, p
}

func postProfileTest(h SettingsHandlers, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/settings/backend-profiles/test", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ProfileTest(w, req)
	return w
}

func TestProfileTest_StoredKeyBoundToOrigin(t *testing.T) {
	var gotAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	defer srv.Close()
	h, p := newKeyedProfileDB(t, srv.URL+"/v1")
	id := strconv.FormatInt(p.ID, 10)

	// Same origin, other path: the stored key still tests before saving.
	postProfileTest(h, url.Values{"id": {id}, "kind": {"llm"}, "base_url": {srv.URL + "/v2"}})
	if len(gotAuth) != 1 || gotAuth[0] != "Bearer stored-secret" {
		t.Fatalf("same-origin test should reuse the stored key, got %q", gotAuth)
	}

	// Another port on the same host: the key must not be sent.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("stored key probe reached a new origin; Authorization=%q", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	w := postProfileTest(h, url.Values{"id": {id}, "kind": {"llm"}, "base_url": {other.URL + "/v1"}})
	if !strings.Contains(w.Body.String(), "Enter the API key again") {
		t.Fatalf("origin change should explain the key was not reused, got %s", w.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "/settings/backend-profiles/test", strings.NewReader(url.Values{"id": {id}, "kind": {"llm"}, "base_url": {other.URL + "/v1"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = req.WithContext(i18n.WithLang(req.Context(), "fr"))
	w = httptest.NewRecorder()
	h.ProfileTest(w, req)
	if !strings.Contains(w.Body.String(), "Saisissez à nouveau la clé API") {
		t.Fatalf("FR refusal should be localized, got %s", w.Body.String())
	}

	// A freshly typed key is used as-is.
	gotAuth = nil
	postProfileTest(h, url.Values{"id": {id}, "kind": {"llm"}, "base_url": {srv.URL + "/v1"}, "api_key": {"typed"}})
	if len(gotAuth) != 1 || gotAuth[0] != "Bearer typed" {
		t.Fatalf("typed key should be used, got %q", gotAuth)
	}
}

func postProfileUpdate(h SettingsHandlers, id int64, lang string, v url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", strconv.FormatInt(id, 10))
	if lang != "" {
		r = r.WithContext(i18n.WithLang(r.Context(), lang))
	}
	w := httptest.NewRecorder()
	h.Update(w, r)
	return w
}

func TestUpdate_StoredKeyBoundToOrigin(t *testing.T) {
	const orig = "https://api.example.com/v1"
	for _, c := range []struct {
		name, lang, wantMsg string
		values              url.Values
	}{
		{"new host", "", "Enter the API key again", url.Values{"base_url": {"https://evil.example/v1"}}},
		{"downgrade", "fr", "Saisissez à nouveau la clé API", url.Values{"base_url": {"http://api.example.com/v1"}}},
		{"new port", "", "Enter the API key again", url.Values{"base_url": {"https://api.example.com:8443/v1"}}},
		{"userinfo", "fr", "ni nom d’utilisateur", url.Values{"base_url": {"https://u:p@api.example.com/v1"}, "api_key": {"k"}}},
		{"bad scheme", "", "http:// or https://", url.Values{"base_url": {"file:///etc/passwd"}, "api_key": {"k"}}},
	} {
		h, p := newKeyedProfileDB(t, orig)
		c.values.Set("name", "Renamed")
		w := postProfileUpdate(h, p.ID, c.lang, c.values)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.wantMsg) {
			t.Errorf("%s: got %d %q, want 400 with %q", c.name, w.Code, w.Body.String(), c.wantMsg)
		}
		if got, _ := db.GetBackendProfile(h.DB, p.ID); got.Name != p.Name || got.BaseURL != orig || got.APIKey != "stored-secret" {
			t.Errorf("%s: profile modified: %+v", c.name, got)
		}
	}

	for _, c := range []struct {
		name             string
		values           url.Values
		wantURL, wantKey string
	}{
		{"same origin keeps key", url.Values{"base_url": {"https://api.example.com/v2"}}, "https://api.example.com/v2", "stored-secret"},
		{"new origin with new key", url.Values{"base_url": {"https://other.example/v1"}, "api_key": {"new"}}, "https://other.example/v1", "new"},
	} {
		h, p := newKeyedProfileDB(t, orig)
		if w := postProfileUpdate(h, p.ID, "", c.values); w.Code != http.StatusSeeOther {
			t.Fatalf("%s: got %d %s", c.name, w.Code, w.Body.String())
		}
		if got, _ := db.GetBackendProfile(h.DB, p.ID); got.BaseURL != c.wantURL || got.APIKey != c.wantKey {
			t.Errorf("%s: got URL %q key %q", c.name, got.BaseURL, got.APIKey)
		}
	}
}

func TestSavableBaseURL(t *testing.T) {
	// Loopback HTTP and blank (ComfyUI image profiles) stay savable.
	for _, ok := range []string{"", "http://127.0.0.1:8080/v1", "http://localhost:11434/v1", "https://api.example.com/v1"} {
		if !savableBaseURL(ok) {
			t.Errorf("%q should be savable", ok)
		}
	}
	for _, bad := range []string{"ftp://h/v1", "file:///etc/passwd", "javascript:alert(1)", "127.0.0.1:8080", "http://user@h/v1", "https://u:p@h/v1", "http:///v1", "https://:8080/v1"} {
		if savableBaseURL(bad) {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestLoopbackTestBase(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:8080/v1":   "http://127.0.0.1:8080/v1",
		"http://LOCALHOST:11434/v1/": "http://localhost:11434/v1/",
		"https://localhost/v1":       "https://localhost:443/v1",
		"http://[::1]:1234":          "http://[::1]:1234/",
	} {
		u, _ := url.Parse(raw)
		if got, ok := loopbackTestBase(u); !ok || got != want {
			t.Errorf("%q: got %q %v, want %q", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"http://127.0.0.2:8080/v1", "http://localhost.example/v1", "http://127.0.0.1:0/v1",
		"http://127.0.0.1:8080/v1/../x", "http://127.0.0.1:8080/a%2Fb", "http://127.0.0.1:8080/a%20b", "https://api.example.com/v1"} {
		u, _ := url.Parse(raw)
		if got, ok := loopbackTestBase(u); ok {
			t.Errorf("%q should be refused, got %q", raw, got)
		}
	}
}

// Unsaved remote URLs are refused before any request; a saved remote
// profile is probed at its stored URL. The transport stub keeps both offline.
func TestProfileTest_RemoteRequiresSavedURL(t *testing.T) {
	const remote = "https://api.example.com/v1"
	var got []string
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = replyTestTransport(func(r *http.Request) (*http.Response, error) {
		got = append(got, r.URL.String()+" "+r.Header.Get("Authorization"))
		w := httptest.NewRecorder()
		w.Write([]byte(`{"data":[{"id":"m1"}]}`))
		return w.Result(), nil
	})
	h, p := newKeyedProfileDB(t, remote)
	id := strconv.FormatInt(p.ID, 10)

	for _, c := range []struct {
		lang, want string
		form       url.Values
	}{
		{"en", "Save this profile before testing it", url.Values{"kind": {"llm"}, "base_url": {remote}}},
		{"fr", "Enregistrez ce profil avant de le tester", url.Values{"kind": {"llm"}, "base_url": {"https://api.example.com/v2"}, "id": {id}, "api_key": {"k"}}},
	} {
		req := httptest.NewRequest(http.MethodPost, "/settings/backend-profiles/test", strings.NewReader(c.form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ProfileTest(w, req.WithContext(i18n.WithLang(req.Context(), c.lang)))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%v: got %d %s", c.form, w.Code, w.Body.String())
		}
	}
	if len(got) != 0 {
		t.Fatalf("refused tests sent requests: %q", got)
	}

	w := postProfileTest(h, url.Values{"id": {id}, "kind": {"llm"}, "base_url": {remote}})
	if len(got) != 1 || got[0] != remote+"/models Bearer stored-secret" || !strings.Contains(w.Body.String(), "m1") {
		t.Fatalf("saved remote profile: requests %q, body %s", got, w.Body.String())
	}
}
