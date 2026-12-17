package comfy

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Lord-ZuzurNC/AIvalon/internal/imagegen"
)

type fakeRunner struct {
	commands []string
	envs     [][]string
	urls     []string
	hashes   []string
	free     uint64
	fail     string
}

func (r *fakeRunner) Run(_ context.Context, _ string, env []string, name string, args ...string) error {
	command := strings.Join(append([]string{strings.TrimSuffix(filepath.Base(name), ".exe")}, args...), " ")
	r.commands = append(r.commands, command)
	r.envs = append(r.envs, env)
	if r.fail != "" && strings.Contains(command, r.fail) {
		return errors.New("fake command failed")
	}
	return nil
}

func (r *fakeRunner) FreeBytes(string) (uint64, error) { return r.free, nil }

func (r *fakeRunner) Download(_ context.Context, url, dest, hash string, _ func(done, total int64)) error {
	r.urls = append(r.urls, url)
	r.hashes = append(r.hashes, hash)
	switch {
	case strings.HasSuffix(url, ".sha256"):
		return os.WriteFile(dest, []byte(strings.Repeat("a", 64)+"  uv-asset\n"), 0600)
	case strings.HasSuffix(url, ".tar.gz"):
		return fakeArchive(dest, "uv-release/uv", false)
	case strings.HasSuffix(url, ".zip"):
		return fakeArchive(dest, "uv-release/uv.exe", true)
	case strings.Contains(url, "/zipball/"):
		return fakeArchive(dest, "ComfyUI-release/main.py", true)
	default:
		return os.WriteFile(dest, []byte("fake model"), 0600)
	}
}

func fakeArchive(dest, entry string, zipped bool) error {
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	if zipped {
		z := zip.NewWriter(f)
		if _, err := z.Create(entry); err != nil {
			return err
		}
		return z.Close()
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: entry, Mode: 0755, Size: 1}); err != nil {
		return err
	}
	if _, err := io.WriteString(tw, "x"); err != nil {
		return err
	}
	return errors.Join(tw.Close(), gz.Close())
}

func testInstaller(t *testing.T) (Installer, *fakeRunner) {
	t.Helper()
	r := &fakeRunner{free: 100_000_000_000}
	return Installer{
		Dir: filepath.Join(t.TempDir(), "comfyui"), Backend: imagegen.BackendNVIDIA, Runner: r,
		Model: imagegen.ImageModel{ID: "test", File: "model", URL: "https://huggingface.co/example/model", SHA256: strings.Repeat("b", 64), SizeGB: 2},
	}, r
}

func TestInstallRunsStepsInOrder(t *testing.T) {
	i, r := testInstaller(t)
	var steps []InstallStep
	if err := i.Run(t.Context(), func(step InstallStep) { steps = append(steps, step) }); err != nil {
		t.Fatal(err)
	}
	want := []InstallStep{"space", "uv", "python", "comfyui", "torch", "requirements", "model", "smoke"}
	if !reflect.DeepEqual(steps, want) {
		t.Fatalf("steps = %v, want %v", steps, want)
	}
	if len(r.commands) < 4 {
		t.Fatalf("commands = %v", r.commands)
	}
	for n, want := range []string{"uv python install 3.13", "uv venv --python 3.13", "--extra-index-url https://download.pytorch.org/whl/cu130", "uv pip install -r ComfyUI/requirements.txt"} {
		if !strings.Contains(r.commands[n], want) {
			t.Errorf("command %d = %q, want %q", n, r.commands[n], want)
		}
	}
	if r.hashes[1] != strings.Repeat("a", 64) {
		t.Errorf("uv archive checksum = %q", r.hashes[1])
	}
}

func TestInstallResumesAfterFailure(t *testing.T) {
	i, r := testInstaller(t)
	r.fail = "torch"
	if err := i.Run(t.Context(), nil); err == nil {
		t.Fatal("expected torch failure")
	}
	r.fail = ""
	r.commands, r.urls = nil, nil
	var steps []InstallStep
	if err := i.Run(t.Context(), func(step InstallStep) { steps = append(steps, step) }); err != nil {
		t.Fatal(err)
	}
	want := []InstallStep{"torch", "requirements", "model", "smoke"}
	if !reflect.DeepEqual(steps, want) || len(r.urls) != 1 || r.urls[0] != i.Model.URL {
		t.Fatalf("resumed steps = %v, downloads = %v", steps, r.urls)
	}
}

func TestPartFileNotInstalled(t *testing.T) {
	i, r := testInstaller(t)
	dir := filepath.Join(i.Dir, "models", "checkpoints")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, i.Model.File+".part"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	var steps []InstallStep
	if err := i.Run(t.Context(), func(step InstallStep) { steps = append(steps, step) }); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 8 || steps[6] != "model" || r.urls[len(r.urls)-1] != i.Model.URL {
		t.Fatalf("steps = %v, downloads = %v", steps, r.urls)
	}
}

func TestInstallRefusesLowDisk(t *testing.T) {
	i, r := testInstaller(t)
	r.free = 1_000_000_000
	err := i.Run(t.Context(), nil)
	if err == nil || !strings.Contains(err.Error(), "12.0 GB") || len(r.urls) != 0 {
		t.Fatalf("error = %v, downloads = %v", err, r.urls)
	}
}

func TestUVEnvStaysInsideDir(t *testing.T) {
	i, r := testInstaller(t)
	if err := i.Run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	for _, env := range r.envs {
		got := make(map[string]string)
		for _, entry := range env {
			key, value, _ := strings.Cut(entry, "=")
			got[key] = value
		}
		for key, value := range map[string]string{
			"UV_PYTHON_INSTALL_DIR": filepath.Join(i.Dir, "python"),
			"UV_CACHE_DIR":          filepath.Join(i.Dir, "cache"),
			"UV_NO_CONFIG":          "1",
			"UV_MANAGED_PYTHON":     "1",
		} {
			if got[key] != value {
				t.Errorf("%s = %q, want %q", key, got[key], value)
			}
		}
	}
}

func TestRemoveRefusesWithoutState(t *testing.T) {
	dir := t.TempDir()
	if err := Remove(dir); err == nil {
		t.Fatal("removed directory without state")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
}

type downloadTestTransport func(*http.Request) (*http.Response, error)

func (f downloadTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDownloadResumesAndChecksSHA256(t *testing.T) {
	for _, contents := range []string{"good", "wrong"} {
		t.Run(contents, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "checkpoint")
			part := dest + ".part"
			if err := os.WriteFile(part, []byte("tiny "), 0600); err != nil {
				t.Fatal(err)
			}
			transport := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = transport })
			http.DefaultTransport = downloadTestTransport(func(r *http.Request) (*http.Response, error) {
				if got := r.Header.Get("Range"); got != "bytes=5-" {
					t.Errorf("Range = %q, want bytes=5-", got)
				}
				size := 5 + len(contents)
				return &http.Response{
					StatusCode: http.StatusPartialContent, ContentLength: int64(len(contents)),
					Header: http.Header{"Content-Range": {fmt.Sprintf("bytes 5-%d/%d", size-1, size)}},
					Body:   io.NopCloser(strings.NewReader(contents)),
				}, nil
			})
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte("tiny good")))
			err := (realRunner{}).Download(t.Context(), "https://huggingface.co/example/checkpoint", dest, hash, nil)
			if contents == "good" {
				b, readErr := os.ReadFile(dest)
				if err != nil || readErr != nil || string(b) != "tiny good" {
					t.Fatalf("downloaded %q, download error %v, read error %v", b, err, readErr)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
					t.Fatalf("expected checksum mismatch, got %v", err)
				}
				if _, err := os.Stat(dest); !os.IsNotExist(err) {
					t.Fatalf("invalid download was published: %v", err)
				}
			}
			if _, err := os.Stat(part); !os.IsNotExist(err) {
				t.Fatalf("partial file remains: %v", err)
			}
		})
	}
}

func TestInstallFreeSpaceCreditsPartialModel(t *testing.T) {
	i, r := testInstaller(t)
	// Use a 2 KB model with half its bytes already on disk.
	i.Model.SizeGB = 0.000002
	r.free = 10_000_001_000
	dir := filepath.Join(i.Dir, "models", "checkpoints")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	part, err := os.Create(filepath.Join(dir, i.Model.File+".part"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(part.Truncate(1000), part.Close()); err != nil {
		t.Fatal(err)
	}
	if err := i.Run(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if len(r.urls) == 0 || r.urls[len(r.urls)-1] != i.Model.URL {
		t.Fatalf("downloads = %v, want model download", r.urls)
	}
}
