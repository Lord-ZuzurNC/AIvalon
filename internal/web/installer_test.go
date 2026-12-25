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
	for _, p := range [][2]string{{"LLAMA_TAG", `\$LlamaTag`}, {"MODEL_REVISION", `\$ModelRevision`}, {"MODEL_SHA256", `\$ModelSha256`},
		{"MODEL_FILE", `\$ModelFile`}, {"LEGACY_MODEL_REVISION", `\$LegacyModelRevision`}, {"LEGACY_MODEL_SHA256", `\$LegacyModelSha256`},
		{"LEGACY_MODEL_FILE", `\$LegacyModelFile`}} {
		if a, b := scriptPin(t, sh, p[0]), scriptPin(t, ps, p[1]); a != b {
			t.Errorf("%s = %q in linux_install.sh but %q in windows_install.ps1", p[0], a, b)
		}
	}
	// Same Hugging Face repository on both platforms; the revision and file are compared above.
	for _, p := range [][2]string{{"MODEL_URL", `\$ModelUrl`}, {"LEGACY_MODEL_URL", `\$LegacyModelUrl`}} {
		if a, b := strings.Split(scriptPin(t, sh, p[0]), "/resolve/")[0], strings.Split(scriptPin(t, ps, p[1]), "/resolve/")[0]; a != b {
			t.Errorf("%s repository = %q in linux_install.sh but %q in windows_install.ps1", p[0], a, b)
		}
	}
	// New installs download the GGUF the app points a fresh database at (firstRunModel in cmd/aivalon).
	if got := scriptPin(t, sh, "MODEL_FILE"); got != "qwen-4b-2507-rp-mahou.Q4_K_M.gguf" {
		t.Errorf("MODEL_FILE = %q, want the first-run roleplay model", got)
	}
	// A shipped installer must carry every pin: an empty one makes it refuse to run.
	hex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, v := range []string{scriptPin(t, sh, "LLAMA_SHA256"), scriptPin(t, sh, "LLAMA_CUDA_SHA256"), scriptPin(t, sh, "LLAMA_CUDART_SHA256"),
		scriptPin(t, sh, "LLAMA_VULKAN_SHA256"), scriptPin(t, sh, "LLAMA_SYCL_SHA256"), scriptPin(t, ps, `\$LlamaSha256`), scriptPin(t, ps, `\$LlamaCudaSha256`), scriptPin(t, ps, `\$CudartSha256`),
		scriptPin(t, ps, `\$LlamaRocmSha256`), scriptPin(t, ps, `\$LlamaSyclSha256`), scriptPin(t, sh, "MODEL_SHA256"), scriptPin(t, sh, "LEGACY_MODEL_SHA256")} {
		if !hex.MatchString(v) {
			t.Errorf("missing or malformed SHA-256 pin %q", v)
		}
	}
	if v := scriptPin(t, sh, "LLAMA_TAG"); !regexp.MustCompile(`^b[0-9]+$`).MatchString(v) {
		t.Errorf("malformed LLAMA_TAG %q", v)
	}
	for _, pin := range []string{"MODEL_REVISION", "LEGACY_MODEL_REVISION"} {
		if v := scriptPin(t, sh, pin); !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(v) {
			t.Errorf("missing or malformed %s %q", pin, v)
		}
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
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("linux_install.sh targets Linux x86_64")
	}
	for _, tool := range []string{"bash", "tar", "sha256sum", "find", "timeout", "sort"} {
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
	legacyModel := scriptPin(t, script, "LEGACY_MODEL_FILE")

	// hardware mocks the machine: the nvidia-smi driver version ("" = no answer), the PCI vendors
	// of the GPUs, and what each GPU build's llama-server prints for --list-devices (absent = fails).
	type hardware struct {
		driver  string
		vendors []string
		devices map[string]string
	}
	server := func(backend string, devices map[string]string) string {
		if backend == "cpu" {
			return "#!/bin/sh\n# backend=cpu\necho 'Available devices:'\n"
		}
		out, ok := devices[backend]
		if !ok {
			return "#!/bin/sh\n# backend=" + backend + "\nexit 1\n"
		}
		return "#!/bin/sh\n# backend=" + backend + "\ncat <<'EOF'\nAvailable devices:\n" + out + "\nEOF\n"
	}
	setup := func(t *testing.T, override map[string]string, hw hardware) (home, install string, run func() ([]byte, error)) {
		root := t.TempDir()
		fixtures, bin := filepath.Join(root, "fixtures"), filepath.Join(root, "bin")
		home, install = filepath.Join(root, "home"), filepath.Join(root, "install")
		for _, d := range []string{fixtures, bin, home, filepath.Join(install, "llama.cpp"), filepath.Join(install, "web/static/uploads")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		llama := filepath.Join(fixtures, "llama-"+tag+"-bin-ubuntu-x64.tar.gz")
		cuda := filepath.Join(fixtures, "llama-"+tag+"-bin-ubuntu-cuda-12.8-x64.tar.gz")
		cudart := filepath.Join(fixtures, "cudart-llama-"+tag+"-bin-ubuntu-cuda-12.8-x64.tar.gz")
		vulkan := filepath.Join(fixtures, "llama-"+tag+"-bin-ubuntu-vulkan-x64.tar.gz")
		sycl := filepath.Join(fixtures, "llama-"+tag+"-bin-ubuntu-sycl-fp16-x64.tar.gz")
		app := filepath.Join(fixtures, "aivalon-linux-x64.tar.gz")
		gguf := filepath.Join(fixtures, model)
		for backend, path := range map[string]string{"cpu": llama, "cuda": cuda, "vulkan": vulkan, "sycl": sycl} {
			writeTarGz(t, path, map[string]string{"llama-" + tag + "/llama-server": server(backend, hw.devices)})
		}
		writeTarGz(t, cudart, map[string]string{"cudart/libcudart.so.12": "lib"})
		// The fake app reports the environment the launcher gave it.
		writeTarGz(t, app, map[string]string{"aivalon": "#!/bin/sh\necho \"llama=$AIVALON_LLAMA_BIN ld=$LD_LIBRARY_PATH\"\n", "web/static/app.css": "new"})
		legacyGGUF := filepath.Join(fixtures, legacyModel)
		for path, body := range map[string]string{gguf: "gguf", legacyGGUF: "qwen"} {
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		nvidia := "#!/bin/sh\nexit 9\n"
		if hw.driver != "" {
			nvidia = "#!/bin/sh\necho " + hw.driver + "\n"
		}
		for i, v := range hw.vendors {
			card := filepath.Join(root, "drm", fmt.Sprintf("card%d", i), "device")
			if err := os.MkdirAll(card, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(card, "vendor"), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		// Stubs shadow the host's real GPU tools and desktop notifications.
		for name, body := range map[string]string{"nvidia-smi": nvidia, "notify-send": "#!/bin/sh\n"} {
			if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// Existing user data and a previous llama.cpp, which must survive.
		for name, body := range map[string]string{"aivalon.db": "db", "web/static/uploads/me.png": "png", "llama.cpp/old": "old"} {
			if err := os.WriteFile(filepath.Join(install, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		pins := map[string]string{
			"LLAMA_SHA256":          fileSHA256(t, llama),
			"LLAMA_CUDA_SHA256":     fileSHA256(t, cuda),
			"LLAMA_CUDART_SHA256":   fileSHA256(t, cudart),
			"LLAMA_VULKAN_SHA256":   fileSHA256(t, vulkan),
			"LLAMA_SYCL_SHA256":     fileSHA256(t, sycl),
			"AIVALON_SHA256":        fileSHA256(t, app),
			"MODEL_SHA256":          fileSHA256(t, gguf),
			"MODEL_REVISION":        strings.Repeat("a", 40),
			"LEGACY_MODEL_SHA256":   fileSHA256(t, legacyGGUF),
			"LEGACY_MODEL_REVISION": strings.Repeat("b", 40),
			"GPU_VENDOR_FILES":      filepath.Join(root, "drm", "card*", "device", "vendor"),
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

	installedBackend := func(t *testing.T, install string) string {
		body, err := os.ReadFile(filepath.Join(install, "llama.cpp/llama-"+tag+"/llama-server"))
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`# backend=(\w+)`).FindSubmatch(body)
		if m == nil {
			t.Fatalf("unknown llama-server installed:\n%s", body)
		}
		return string(m[1])
	}
	// Runs the generated launcher, which execs the fake app that echoes its environment.
	launch := func(t *testing.T, install string) string {
		cmd := exec.Command(filepath.Join(install, "run-aivalon.sh"))
		cmd.Env = append(os.Environ(), "AIVALON_OPEN_BROWSER=0", "LD_LIBRARY_PATH=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("launcher failed: %v\n%s", err, out)
		}
		return string(out)
	}

	t.Run("verified", func(t *testing.T) {
		_, install, run := setup(t, nil, hardware{})
		if out, err := run(); err != nil {
			t.Fatalf("installer failed: %v\n%s", err, out)
		}
		for _, name := range []string{"aivalon", "web/static/app.css", "models/" + model, "llama.cpp/llama-" + tag + "/llama-server", "run-aivalon.sh"} {
			if !exists(filepath.Join(install, name)) {
				t.Errorf("%s not installed", name)
			}
		}
		keptData(t, install)
		if got := installedBackend(t, install); got != "cpu" {
			t.Errorf("installed the %s build on a machine without a GPU", got)
		}
		bin := filepath.Join(install, "llama.cpp/llama-"+tag)
		if got := launch(t, install); !strings.Contains(got, "llama="+bin+"/llama-server ld="+bin+"\n") {
			t.Errorf("launcher environment = %q", got)
		}
		// A second run is an upgrade: the verified model is kept, data stays.
		if out, err := run(); err != nil || !strings.Contains(string(out), "Already present and verified") {
			t.Fatalf("re-run: %v\n%s", err, out)
		}
		keptData(t, install)
	})

	// aivalon.db marks an existing install: only there does a lone legacy model stay the model.
	// No run deletes a model already in models/.
	for _, tc := range []struct {
		name          string
		db            bool
		before, after map[string]string // models/ contents
		absent        string
	}{
		{"fresh install", false, nil, map[string]string{model: "gguf"}, legacyModel},
		{"fresh install beside a legacy model", false, map[string]string{legacyModel: "user"}, map[string]string{model: "gguf", legacyModel: "user"}, ""},
		{"upgrade keeps the legacy model", true, map[string]string{legacyModel: "qwen"}, map[string]string{legacyModel: "qwen"}, model},
		{"upgrade replaces a damaged legacy model", true, map[string]string{legacyModel: "bad"}, map[string]string{legacyModel: "qwen"}, model},
		{"upgrade with both models", true, map[string]string{model: "gguf", legacyModel: "qwen"}, map[string]string{model: "gguf", legacyModel: "qwen"}, ""},
		{"upgrade replaces a damaged new model", true, map[string]string{model: "bad", legacyModel: "qwen"}, map[string]string{model: "gguf", legacyModel: "qwen"}, ""},
		{"upgrade without a model", true, nil, map[string]string{model: "gguf"}, legacyModel},
	} {
		t.Run("model "+tc.name, func(t *testing.T) {
			_, install, run := setup(t, nil, hardware{})
			if !tc.db {
				if err := os.Remove(filepath.Join(install, "aivalon.db")); err != nil {
					t.Fatal(err)
				}
			}
			models := filepath.Join(install, "models")
			if err := os.MkdirAll(models, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, body := range tc.before {
				if err := os.WriteFile(filepath.Join(models, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := run(); err != nil {
				t.Fatalf("installer failed: %v\n%s", err, out)
			}
			for name, want := range tc.after {
				if got, err := os.ReadFile(filepath.Join(models, name)); err != nil || string(got) != want {
					t.Errorf("models/%s = %q (%v), want %q", name, got, err, want)
				}
			}
			if tc.absent != "" && exists(filepath.Join(models, tc.absent)) {
				t.Errorf("models/%s downloaded", tc.absent)
			}
		})
	}

	// A legacy model that fails its pin is rejected and the user's copy stays.
	t.Run("tampered LEGACY_MODEL_SHA256", func(t *testing.T) {
		_, install, run := setup(t, map[string]string{"LEGACY_MODEL_SHA256": strings.Repeat("0", 64)}, hardware{})
		legacy := filepath.Join(install, "models", legacyModel)
		if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacy, []byte("bad"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := run()
		if err == nil || !strings.Contains(string(out), "SHA-256 mismatch for "+legacyModel+".part") {
			t.Fatalf("installer did not reject the legacy model: %v\n%s", err, out)
		}
		if got, _ := os.ReadFile(legacy); string(got) != "bad" || exists(legacy+".part") || exists(filepath.Join(install, "models", model)) {
			t.Errorf("legacy model replaced (%q), .part left or new model downloaded", got)
		}
		keptData(t, install)
	})

	for _, tc := range []struct{ pin, notInstalled, kept string }{
		{"LLAMA_SHA256", "aivalon", "llama.cpp/old"},
		{"AIVALON_SHA256", "aivalon", ""},
		{"MODEL_SHA256", "models/" + model, ""},
	} {
		t.Run("tampered "+tc.pin, func(t *testing.T) {
			_, install, run := setup(t, map[string]string{tc.pin: strings.Repeat("0", 64)}, hardware{})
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
		_, install, run := setup(t, map[string]string{"MODEL_SHA256": ""}, hardware{})
		out, err := run()
		if err == nil || !strings.Contains(string(out), "MODEL_SHA256 is not set") || strings.Contains(string(out), "Install directory") {
			t.Fatalf("installer did not stop before prompting: %v\n%s", err, out)
		}
		if exists(filepath.Join(install, "aivalon")) {
			t.Error("installed despite a missing pin")
		}
	})

	cudaGPU := map[string]string{"cuda": "  CUDA0: NVIDIA Test GPU (8192 MiB, 8000 MiB free)"}
	for _, tc := range []struct {
		name    string
		hw      hardware
		want    string // installed build
		outputs []string
		absent  []string
	}{
		{"nvidia", hardware{driver: "575.57.08", devices: cudaGPU}, "cuda", []string{"CUDA0: NVIDIA Test GPU"}, nil},
		{"nvidia without a visible device", hardware{driver: "575.57.08"}, "cpu", []string{"Falling back from the cuda build"}, nil},
		{"nvidia driver too old for CUDA 12.8", hardware{driver: "550.54.15", devices: cudaGPU}, "cpu", []string{"older than 570.26"}, []string{"(cuda)"}},
		{"nvidia card without driver", hardware{vendors: []string{"0x10de"}, devices: cudaGPU}, "cpu", []string{"nvidia-smi does not answer"}, []string{"(cuda)"}},
		{"amd", hardware{vendors: []string{"0x1002"}, devices: map[string]string{"vulkan": "  Vulkan0: AMD Radeon Test (RADV NAVI) (16368 MiB, 16000 MiB free)"}}, "vulkan", nil, nil},
		{"software vulkan then intel", hardware{vendors: []string{"0x1002", "0x8086"}, devices: map[string]string{
			"vulkan": "  Vulkan0: llvmpipe (LLVM 19.1.7, 256 bits) (32000 MiB, 32000 MiB free)",
			"sycl":   "  SYCL0: Intel(R) Arc(TM) A770 Graphics (15473 MiB, 15473 MiB free)",
		}}, "sycl", []string{"sees no usable Vulkan GPU", "SYCL0: Intel(R) Arc(TM)"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, install, run := setup(t, nil, tc.hw)
			out, err := run()
			if err != nil {
				t.Fatalf("installer failed: %v\n%s", err, out)
			}
			if got := installedBackend(t, install); got != tc.want {
				t.Errorf("installed the %s build, want %s\n%s", got, tc.want, out)
			}
			for _, s := range tc.outputs {
				if !strings.Contains(string(out), s) {
					t.Errorf("output lacks %q\n%s", s, out)
				}
			}
			for _, s := range tc.absent {
				if strings.Contains(string(out), s) {
					t.Errorf("output has %q\n%s", s, out)
				}
			}
			if exists(filepath.Join(install, "llama.cpp/old")) {
				t.Error("previous llama.cpp was not replaced")
			}
			if tc.want == "cuda" {
				bin := filepath.Join(install, "llama.cpp/llama-"+tag)
				if got := launch(t, install); !strings.Contains(got, "ld="+bin+":"+filepath.Join(install, "llama.cpp/cudart")+"\n") {
					t.Errorf("launcher does not put the CUDA runtime on the library path: %q", got)
				}
			}
			keptData(t, install)
		})
	}

	// An integrity error on a GPU build stops the install: it must never fall back silently.
	t.Run("tampered GPU build", func(t *testing.T) {
		_, install, run := setup(t, map[string]string{"LLAMA_CUDART_SHA256": strings.Repeat("0", 64)}, hardware{driver: "575.57.08", devices: cudaGPU})
		out, err := run()
		if err == nil || !strings.Contains(string(out), "SHA-256 mismatch") || strings.Contains(string(out), "Falling back") {
			t.Fatalf("installer did not stop on the bad hash: %v\n%s", err, out)
		}
		if !exists(filepath.Join(install, "llama.cpp/old")) || exists(filepath.Join(install, "aivalon")) {
			t.Error("previous llama.cpp replaced or install continued despite a bad hash")
		}
		if m, _ := filepath.Glob(filepath.Join(install, ".llama.cpp.stage.*")); len(m) > 0 {
			t.Errorf("stage left behind: %v", m)
		}
		keptData(t, install)
	})
}
