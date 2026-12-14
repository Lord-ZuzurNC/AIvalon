package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/Lord-ZuzurNC/AIvalon/internal/web"
)

const (
	tokenHeader  = "X-Aivalon-Token"
	statusPath   = "/_aivalon/status"
	shutdownPath = "/_aivalon/shutdown"
)

type llamaInstance struct {
	PID     int  `json:"pid"`
	Port    int  `json:"port"`
	Spawned bool `json:"spawned"`
}

type instance struct {
	PID       int            `json:"pid"`
	Addr      string         `json:"addr"`
	URL       string         `json:"url"`
	Version   string         `json:"version"`
	StartedAt time.Time      `json:"started_at"`
	Token     string         `json:"token"`
	Llama     *llamaInstance `json:"llama"`
}

type llamaStatus struct {
	llamaInstance
	Healthy bool `json:"healthy"`
}

type instanceStatus struct {
	PID       int          `json:"pid"`
	Version   string       `json:"version"`
	Addr      string       `json:"addr"`
	StartedAt time.Time    `json:"started_at"`
	Llama     *llamaStatus `json:"llama"`
}

func instancePath() string {
	return filepath.Join(filepath.Dir(dbPath), "aivalon.instance.json")
}

func httpURL(address string) string {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return ""
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// A server bound to a specific LAN address needs a separate loopback
// listener on the same port for process control.
func separateControlAddr(address string) string {
	host, port, _ := net.SplitHostPort(address)
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.IsLoopback() || ip.IsUnspecified() {
		return ""
	}
	if ip.Unmap().Is4() {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return net.JoinHostPort("::1", port)
}

func newInstance(address string, llama *llamaInstance) (*instance, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	return &instance{
		PID: os.Getpid(), Addr: address, URL: httpURL(address), Version: web.AppVersion,
		StartedAt: time.Now(), Token: hex.EncodeToString(token[:]), Llama: llama,
	}, nil
}

func (i *instance) write(path string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".aivalon.instance-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = protectInstanceFile(f.Name()); err == nil {
		err = json.NewEncoder(f).Encode(i)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

var errInvalidInstance = errors.New("invalid instance record")

func readInstance(path string) (*instance, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var i instance
	if err := json.NewDecoder(io.LimitReader(f, 8192)).Decode(&i); err != nil {
		return nil, fmt.Errorf("%w: %v", errInvalidInstance, err)
	}
	token, err := hex.DecodeString(i.Token)
	address, addrErr := netip.ParseAddrPort(i.Addr)
	if addrErr != nil || address.Port() == 0 || i.PID <= 0 || err != nil || len(token) != 32 || i.URL == "" || i.URL != httpURL(i.Addr) {
		return nil, errInvalidInstance
	}
	return &i, nil
}

func (i *instance) remove(path string) {
	current, err := readInstance(path)
	if err == nil && current.PID == i.PID && current.Token == i.Token {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(os.Stderr, "Removing instance file: %v\n", err)
		}
	}
}

func (i *instance) register(mux *http.ServeMux, healthy func() bool, shutdown func()) {
	authorize := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			if !net.ParseIP(host).IsLoopback() || i.Token == "" ||
				subtle.ConstantTimeCompare([]byte(r.Header.Get(tokenHeader)), []byte(i.Token)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			handler(w, r)
		}
	}
	mux.HandleFunc("GET "+statusPath, authorize(func(w http.ResponseWriter, r *http.Request) {
		status := instanceStatus{PID: i.PID, Addr: i.Addr, Version: i.Version, StartedAt: i.StartedAt}
		if i.Llama != nil {
			status.Llama = &llamaStatus{llamaInstance: *i.Llama, Healthy: healthy()}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(status)
	}))
	mux.HandleFunc("POST "+shutdownPath, authorize(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		shutdown()
	}))
}

var localClient = &http.Client{
	Timeout:       2 * time.Second,
	Transport:     &http.Transport{},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (i *instance) request(method, path string) (*http.Response, error) {
	base := httpURL(i.Addr)
	if control := separateControlAddr(i.Addr); control != "" {
		base = httpURL(control)
	}
	req, err := http.NewRequest(method, base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(tokenHeader, i.Token)
	return localClient.Do(req)
}

func (i *instance) status() (*instanceStatus, error) {
	resp, err := i.request(http.MethodGet, statusPath)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status endpoint returned %s", resp.Status)
	}
	var status instanceStatus
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&status); err != nil {
		return nil, err
	}
	if status.PID != i.PID {
		return nil, errors.New("status endpoint returned a different PID")
	}
	return &status, nil
}
