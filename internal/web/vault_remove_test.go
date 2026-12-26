package web

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveVaultFileStaysInsideUploads(t *testing.T) {
	t.Chdir(t.TempDir())
	uploads := filepath.Join("web", "static", "uploads")
	if err := os.MkdirAll(filepath.Join(uploads, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inside := filepath.Join(uploads, "sub", "a.png")
	write(inside)
	outside := filepath.Join("web", "static", "keep.css")
	write(outside)
	secret := filepath.Join(t.TempDir(), "secret")
	write(secret)
	if err := os.Symlink(filepath.Dir(secret), filepath.Join(uploads, "escape")); err != nil {
		t.Fatal(err)
	}

	if err := removeVaultFile("uploads/sub/a.png?v=123"); err != nil {
		t.Fatalf("inside path: %v", err)
	}
	if _, err := os.Stat(inside); !os.IsNotExist(err) {
		t.Fatalf("inside file still present: %v", err)
	}
	for _, p := range []string{"", "uploads/missing.png", "uploads/sub/a.png"} {
		if err := removeVaultFile(p); err != nil {
			t.Errorf("absent %q: %v", p, err)
		}
	}
	for _, p := range []string{
		"keep.css",
		"uploads/../keep.css",
		"../keep.css",
		"uploads",
		"uploads/",
		secret,
		"uploads/escape/secret",
	} {
		if err := removeVaultFile(p); err == nil {
			t.Errorf("%q: removal outside uploads was not refused", p)
		}
	}
	for _, p := range []string{outside, secret} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
}

func TestRemoveVaultFileWithoutUploadsDir(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := removeVaultFile("uploads/a.png"); err != nil {
		t.Fatalf("missing uploads dir: %v", err)
	}
}
