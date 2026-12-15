package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestParseUninstall(t *testing.T) {
	for _, args := range []string{"-u", "--uninstall", "-u --all", "--uninstall --yes", "-u -y --all", "--uninstall --all --yes"} {
		if parseCommand(strings.Fields(args)) != uninstall {
			t.Errorf("rejected %s", args)
		}
	}
	for _, args := range []string{"-u --all --yes -y", "-u --all --all", "-u -y --yes", "-u -s", "-s -y", "--all", "--yes -u", "-u --unknown"} {
		if parseCommand(strings.Fields(args)) != invalid {
			t.Errorf("accepted %s", args)
		}
	}
}

func installFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPlanUninstall(t *testing.T) {
	dir := t.TempDir()
	exe := installFile(t, dir, "aivalon", "")
	app := []string{"aivalon", "VERSION", "linux_install.sh", "windows_install.ps1", "run-aivalon.sh", "run-aivalon.ps1", "llama-server.log", "llama-models.ini", "aivalon.instance.json", "bin", "llama.cpp", "web/templates", "web/static/css"}
	data := []string{"models", "aivalon.db", "aivalon.db-wal", "aivalon.db-shm", "web/static/uploads", "notes"}
	for _, name := range slices.Concat(app, data) {
		switch name {
		case "models", "web/static/uploads", "bin", "llama.cpp", "web/templates", "web/static/css":
			name += "/file"
		}
		installFile(t, dir, name, "")
	}
	checkPaths := func(got, want []string) {
		t.Helper()
		var paths []string
		for _, n := range want {
			paths = append(paths, filepath.Join(dir, n))
		}
		slices.Sort(paths)
		slices.Sort(got)
		if !slices.Equal(got, paths) {
			t.Errorf("got %v, want %v", got, paths)
		}
	}
	remove, keep := planUninstall(dir, false, exe)
	checkPaths(remove, app)
	checkPaths(keep, data)
	remove, keep = planUninstall(dir, true, exe)
	checkPaths(remove, append(app[:len(app)-2:len(app)-2], "web", "models", "aivalon.db", "aivalon.db-wal", "aivalon.db-shm", "notes", "."))
	checkPaths(keep, nil)
}

func TestValidateInstall(t *testing.T) {
	dir := t.TempDir()
	name := "aivalon"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	if validateInstall(dir, exe) == nil {
		t.Fatal("empty folder accepted")
	}
	installFile(t, dir, name, "")
	if validateInstall(dir, exe) == nil {
		t.Fatal("missing marker accepted")
	}
	installFile(t, dir, "VERSION", "")
	if err := validateInstall(dir, exe); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	if err := validateInstall(dir, exe); err == nil || !strings.Contains(err.Error(), "home") {
		t.Fatalf("home: %v", err)
	}
	root := filepath.VolumeName(dir) + string(os.PathSeparator)
	if err := validateInstall(root, filepath.Join(root, name)); err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("root: %v", err)
	}
}

func TestUninstallLinuxPaths(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux installer")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "my app")
	shim := installFile(t, home, ".local/bin/aivalon", "#!/usr/bin/env bash\nexec "+strings.ReplaceAll(dir, " ", "\\ ")+"/run-aivalon.sh \"$@\"\n")
	desktop := installFile(t, home, ".local/share/applications/aivalon.desktop", "Exec=\""+dir+"/run-aivalon.sh\"\n")
	paths, err := externalInstallPaths(dir, false)
	if err != nil || !slices.Equal(paths, []string{shim, desktop}) {
		t.Fatalf("%v: %v", paths, err)
	}
	paths, err = externalInstallPaths(dir+"2", false)
	if err != nil || len(paths) != 0 {
		t.Fatalf("other install: %v: %v", paths, err)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, filepath.Join(dir, "web")); err != nil {
		t.Fatal(err)
	}
	remove, keep := planUninstall(dir, false, filepath.Join(dir, "aivalon"))
	if len(remove) != 0 || !slices.Equal(keep, []string{filepath.Join(dir, "web")}) {
		t.Fatalf("followed web symlink: %v %v", remove, keep)
	}
}
