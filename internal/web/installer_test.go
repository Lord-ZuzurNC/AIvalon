package web

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func scriptPin(t *testing.T, body []byte, pattern string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + pattern + `[ \t]*=[ \t]*["']([^"']*)["']`).FindSubmatch(body)
	if m == nil {
		t.Fatalf("pin %s not found", pattern)
	}
	return string(m[1])
}

// The installers download dist/ at the AppVersion tag, so their pinned hashes must match dist/.
func TestInstallerPins(t *testing.T) {
	sh, err := os.ReadFile("../../scripts/linux_install.sh")
	if err != nil {
		t.Fatal(err)
	}
	ps, err := os.ReadFile("../../scripts/windows_install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := scriptPin(t, sh, "AIVALON_SHA256"), fileSHA256(t, "../../dist/aivalon-linux-x64.tar.gz"); got != want {
		t.Errorf("linux AIVALON_SHA256 = %s, dist archive is %s", got, want)
	}
	if got, want := scriptPin(t, ps, `\$AivalonSha256`), fileSHA256(t, "../../dist/aivalon-windows-x64.zip"); got != want {
		t.Errorf("windows $AivalonSha256 = %s, dist archive is %s", got, want)
	}
	for _, p := range [][2]string{{"LLAMA_TAG", `\$LlamaTag`}, {"MODEL_REVISION", `\$ModelRevision`}, {"MODEL_SHA256", `\$ModelSha256`}} {
		if a, b := scriptPin(t, sh, p[0]), scriptPin(t, ps, p[1]); a != b {
			t.Errorf("%s = %q in linux_install.sh but %q in windows_install.ps1", p[0], a, b)
		}
	}
	// A shipped installer must carry every pin: an empty one makes it refuse to run.
	hex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, v := range []string{scriptPin(t, sh, "LLAMA_SHA256"), scriptPin(t, ps, `\$LlamaSha256`), scriptPin(t, sh, "MODEL_SHA256")} {
		if !hex.MatchString(v) {
			t.Errorf("missing or malformed SHA-256 pin %q", v)
		}
	}
	if v := scriptPin(t, sh, "LLAMA_TAG"); !regexp.MustCompile(`^b[0-9]+$`).MatchString(v) {
		t.Errorf("malformed LLAMA_TAG %q", v)
	}
	if v := scriptPin(t, sh, "MODEL_REVISION"); !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(v) {
		t.Errorf("missing or malformed MODEL_REVISION %q", v)
	}
	// The Visual C++ runtime has no pinned hash, so its signature must be checked before it runs.
	sig, run := strings.Index(string(ps), "Get-AuthenticodeSignature -LiteralPath $vcRedist"), strings.Index(string(ps), "Start-Process -FilePath $vcRedist")
	if sig < 0 || run < 0 || sig > run || !strings.Contains(string(ps), "O=Microsoft Corporation") {
		t.Error("windows_install.ps1 must check the Microsoft Authenticode signature of vc_redist before running it")
	}
}

func writeTarGz(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []interface{ Close() error }{tw, gz, f} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// Runs linux_install.sh offline: curl is a stub that copies fixtures, and the pins point at them.
func TestLinuxInstallerVerifiesDownloads(t *testing.T) {
	// Git Bash on Windows mangles PATH, so the curl stub could be bypassed for a real download.
	if runtime.GOOS != "linux" {
		t.Skip("linux_install.sh targets Linux")
	}
	for _, tool := range []string{"bash", "tar", "sha256sum", "find"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
	script, err := os.ReadFile("../../scripts/linux_install.sh")
	if err != nil {
		t.Fatal(err)
	}
	tag := scriptPin(t, script, "LLAMA_TAG")
	model := scriptPin(t, script, "MODEL_FILE")

	setup := func(t *testing.T, override map[string]string) (home, install string, run func() ([]byte, error)) {
		root := t.TempDir()
		fixtures, bin := filepath.Join(root, "fixtures"), filepath.Join(root, "bin")
		home, install = filepath.Join(root, "home"), filepath.Join(root, "install")
		for _, d := range []string{fixtures, bin, home, filepath.Join(install, "llama.cpp"), filepath.Join(install, "web/static/uploads")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		llama := filepath.Join(fixtures, "llama-"+tag+"-bin-ubuntu-x64.tar.gz")
		app := filepath.Join(fixtures, "aivalon-linux-x64.tar.gz")
		gguf := filepath.Join(fixtures, model)
		writeTarGz(t, llama, map[string]string{"llama-" + tag + "/llama-server": "#!/bin/sh\n"})
		writeTarGz(t, app, map[string]string{"aivalon": "#!/bin/sh\n", "web/static/app.css": "new"})
		if err := os.WriteFile(gguf, []byte("gguf"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Existing user data and a previous llama.cpp, which must survive.
		for name, body := range map[string]string{"aivalon.db": "db", "web/static/uploads/me.png": "png", "llama.cpp/old": "old"} {
			if err := os.WriteFile(filepath.Join(install, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		pins := map[string]string{
			"LLAMA_SHA256":   fileSHA256(t, llama),
			"AIVALON_SHA256": fileSHA256(t, app),
			"MODEL_SHA256":   fileSHA256(t, gguf),
			"MODEL_REVISION": strings.Repeat("a", 40),
		}
		for k, v := range override {
			pins[k] = v
		}
		patched := script
		for k, v := range pins {
			patched = regexp.MustCompile(`(?m)^`+k+`="[^"]*"`).ReplaceAll(patched, []byte(k+`="`+v+`"`))
		}
		scriptPath := filepath.Join(root, "install.sh")
		curl := "#!/bin/sh\nout=; url=\nwhile [ $# -gt 0 ]; do case \"$1\" in -o) out=$2; shift;; -*) ;; *) url=$1;; esac; shift; done\n" +
			"cp \"$FIXTURES/${url##*/}\" \"$out\"\n"
		if err := os.WriteFile(scriptPath, patched, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(curl), 0o755); err != nil {
			t.Fatal(err)
		}
		run = func() ([]byte, error) {
			// Refuse to start unless curl resolves to the stub: the test must never hit the network.
			cmd := exec.Command("bash", "-c", `[ "$(command -v curl)" = "$1" ] || { echo "curl stub not first in PATH: $(command -v curl)" >&2; exit 97; }; exec bash "$2"`,
				"guard", filepath.Join(bin, "curl"), scriptPath)
			cmd.Stdin = strings.NewReader(install + "\nn\n")
			cmd.Env = append(os.Environ(), "HOME="+home, "FIXTURES="+fixtures, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			return cmd.CombinedOutput()
		}
		return home, install, run
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	keptData := func(t *testing.T, install string) {
		for _, name := range []string{"aivalon.db", "web/static/uploads/me.png"} {
			if !exists(filepath.Join(install, name)) {
				t.Errorf("user data %s was lost", name)
			}
		}
	}

	t.Run("verified", func(t *testing.T) {
		_, install, run := setup(t, nil)
		if out, err := run(); err != nil {
			t.Fatalf("installer failed: %v\n%s", err, out)
		}
		for _, name := range []string{"aivalon", "web/static/app.css", "models/" + model, "llama.cpp/llama-" + tag + "/llama-server", "run-aivalon.sh"} {
			if !exists(filepath.Join(install, name)) {
				t.Errorf("%s not installed", name)
			}
		}
		keptData(t, install)
		// A second run is an upgrade: the verified model is kept, data stays.
		if out, err := run(); err != nil || !strings.Contains(string(out), "Already present and verified") {
			t.Fatalf("re-run: %v\n%s", err, out)
		}
		keptData(t, install)
	})

	for _, tc := range []struct{ pin, notInstalled, kept string }{
		{"LLAMA_SHA256", "aivalon", "llama.cpp/old"},
		{"AIVALON_SHA256", "aivalon", ""},
		{"MODEL_SHA256", "models/" + model, ""},
	} {
		t.Run("tampered "+tc.pin, func(t *testing.T) {
			_, install, run := setup(t, map[string]string{tc.pin: strings.Repeat("0", 64)})
			out, err := run()
			if err == nil || !strings.Contains(string(out), "SHA-256 mismatch") {
				t.Fatalf("installer did not reject the download: %v\n%s", err, out)
			}
			if exists(filepath.Join(install, tc.notInstalled)) {
				t.Errorf("%s installed despite a bad hash", tc.notInstalled)
			}
			if tc.kept != "" && !exists(filepath.Join(install, tc.kept)) {
				t.Errorf("previous %s was replaced", tc.kept)
			}
			if exists(filepath.Join(install, "models", model+".part")) {
				t.Error("rejected model .part left behind")
			}
			keptData(t, install)
		})
	}

	t.Run("missing pin", func(t *testing.T) {
		_, install, run := setup(t, map[string]string{"MODEL_SHA256": ""})
		out, err := run()
		if err == nil || !strings.Contains(string(out), "MODEL_SHA256 is not set") || strings.Contains(string(out), "Install directory") {
			t.Fatalf("installer did not stop before prompting: %v\n%s", err, out)
		}
		if exists(filepath.Join(install, "aivalon")) {
			t.Error("installed despite a missing pin")
		}
	})
}
