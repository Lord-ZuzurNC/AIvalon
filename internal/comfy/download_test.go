package comfy

import (
	"archive/zip"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestUnpackFlatUVZip(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "uv.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	files := []string{"uv.exe", "uvx.exe"}
	for _, name := range files {
		if _, err := z.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "uv")
	if err := unpack(archive, dest); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if _, err := os.Stat(filepath.Join(dest, name)); err != nil {
			t.Error(err)
		}
	}
}

func TestHuggingFaceCDNRedirect(t *testing.T) {
	origin, err := http.NewRequest(http.MethodGet, "https://huggingface.co/example/model", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"us.aws.cdn.hf.co", true},
		{"cas-bridge.xethub.hf.co", true},
		{"evil.example", false},
		{"hf.co.evil.example", false},
	} {
		t.Run(tc.host, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, "https://"+tc.host+"/model", nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := allowRedirect(req, []*http.Request{origin}); (err == nil) != tc.want {
				t.Errorf("allowRedirect error = %v, want allowed = %v", err, tc.want)
			}
		})
	}
}

func TestUnpackWrappedUVTarball(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "uv.tar.gz")
	if err := fakeArchive(archive, "uv-release/uv", false); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "uv")
	if err := unpack(archive, dest); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "uv")); err != nil || string(data) != "x" {
		t.Errorf("extracted uv = %q, error = %v", data, err)
	}
}
