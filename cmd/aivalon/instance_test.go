package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestControlAuthorization(t *testing.T) {
	inst := instance{Token: "secret", Llama: &llamaInstance{PID: 20, Port: 9931, Spawned: true}}
	mux := http.NewServeMux()
	stopped := false
	inst.register(mux, func() bool { return true }, func() { stopped = true })
	for _, route := range []struct {
		method, path string
		success      int
	}{
		{"GET", statusPath, 200}, {"POST", shutdownPath, 202},
	} {
		for _, tc := range []struct {
			peer, token string
			allowed     bool
		}{
			{"127.0.0.1:1234", "", false},
			{"127.0.0.1:1234", "wrong", false},
			{"192.168.1.50:1234", "secret", false},
			{"[::1]:1234", "secret", true},
		} {
			r := httptest.NewRequest(route.method, route.path, nil)
			r.RemoteAddr = tc.peer
			r.Header.Set(tokenHeader, tc.token)
			w := httptest.NewRecorder()
			stopped = false
			mux.ServeHTTP(w, r)
			want := http.StatusForbidden
			if tc.allowed {
				want = route.success
			}
			if w.Code != want || stopped != (tc.allowed && route.method == "POST") {
				t.Errorf("%s from %s with token %q: status=%d, stopped=%t", route.method, tc.peer, tc.token, w.Code, stopped)
			}
			if tc.allowed && route.method == "GET" {
				var status instanceStatus
				if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
					t.Fatal(err)
				}
				if status.Llama == nil || status.Llama.llamaInstance != *inst.Llama || !status.Llama.Healthy {
					t.Errorf("unexpected llama status: %+v", status.Llama)
				}
			}
		}
	}
}

func TestInstanceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aivalon.instance.json")
	inst, err := newInstance("127.0.0.1:4140", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := inst.write(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	got, err := readInstance(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.PID != os.Getpid() || got.Token != inst.Token || len(got.Token) != 64 || got.Llama != nil {
		t.Fatalf("unexpected instance record: %+v", got)
	}
	other := *inst
	other.PID++
	other.remove(path)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	inst.remove(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected file removal, got %v", err)
	}
}

func TestParseCommand(t *testing.T) {
	for _, tc := range []struct {
		short, long string
		want        command
	}{
		{"c", "check", check}, {"s", "stop", stop}, {"r", "restart", restart},
		{"v", "version", version}, {"o", "open", open}, {"h", "help", help},
	} {
		for _, arg := range []string{"-" + tc.short, "--" + tc.long} {
			if got := parseCommand([]string{arg}); got != tc.want {
				t.Errorf("%s: got %v, want %v", arg, got, tc.want)
			}
		}
	}
	if parseCommand(nil) != start || parseCommand([]string{"--oops"}) != invalid ||
		parseCommand([]string{"-v", "-c"}) != invalid {
		t.Fatal("unexpected argument handling")
	}
}

func TestRunningInstanceVersion(t *testing.T) {
	for _, tc := range []struct {
		version             string
		wantStart, wantStop bool
	}{
		{"new", false, false}, {"old", true, true},
	} {
		stopped := false
		proceed, err := handleRunning(start, "new", &instance{Version: tc.version}, func() error {
			stopped = true
			return nil
		}, func(string) {})
		if err != nil || proceed != tc.wantStart || stopped != tc.wantStop {
			t.Errorf("%s: proceed=%t, stopped=%t, err=%v", tc.version, proceed, stopped, err)
		}
	}
}
