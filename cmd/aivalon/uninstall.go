package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func validateInstall(folder, exe string) error {
	folder = filepath.Clean(folder)
	if !filepath.IsAbs(folder) || filepath.Dir(folder) == folder {
		return fmt.Errorf("refusing to uninstall from filesystem root or relative path %q", folder)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	h, err := os.Stat(home)
	if err != nil {
		return err
	}
	f, err := os.Stat(folder)
	if err != nil {
		return err
	}
	if os.SameFile(h, f) {
		return errors.New("refusing to uninstall from the home directory")
	}
	regular := func(path string) bool {
		info, err := os.Lstat(path)
		return err == nil && info.Mode().IsRegular()
	}
	name := "aivalon"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if sameName(filepath.Base(exe), name) && sameName(filepath.Dir(exe), folder) && regular(exe) {
		for _, marker := range []string{"run-aivalon.sh", "run-aivalon.ps1", "VERSION"} {
			if regular(filepath.Join(folder, marker)) {
				return nil
			}
		}
	}
	return fmt.Errorf("refusing to uninstall: %q lacks the AIvalon binary or installer marker", folder)
}

// stopOwnInstance stops only the AIvalon started from this folder: never a
// different install that happens to listen on the same address.
func stopOwnInstance(folder string) error {
	path := filepath.Join(folder, "aivalon.instance.json")
	if _, err := os.Lstat(path); err == nil {
		if runInstanceCommand(stop, path) != 0 {
			return errors.New("uninstall aborted: could not stop AIvalon")
		}
		return nil
	}
	// An older AIvalon (no instance file) counts only if its binary is ours.
	if pid := legacyPID(addr); pid > 0 {
		if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil && sameName(filepath.Dir(exe), folder) {
			if err := stopLegacy(addr); err != nil {
				return fmt.Errorf("uninstall aborted: %w", err)
			}
		}
	}
	return nil
}

func sameName(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

func uninstallComfyDir(folder string) (string, error) {
	db := os.Getenv("AIVALON_DB")
	if db == "" {
		return filepath.Join(folder, "comfyui"), nil
	}
	dir, err := filepath.Abs(filepath.Dir(db))
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	return filepath.Join(dir, "comfyui"), nil
}

func installContains(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(rel)
}

// planUninstall only inspects the tree. A nil pair signals an unreadable layout.
func planUninstall(folder string, all bool, exe string) (remove, keep []string) {
	app := []string{"llama.cpp", "run-aivalon.sh", "run-aivalon.ps1", "bin", "linux_install.sh", "windows_install.ps1", "VERSION", "llama-server.log", "llama-models.ini", "aivalon.instance.json"}
	comfyDir, err := uninstallComfyDir(folder)
	if err != nil {
		return nil, nil
	}
	// Descend along the uploads and ComfyUI paths. Collapse app subtrees with nothing to keep.
	var scan func(string, []string) error
	scan = func(dir string, route []string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			n := entry.Name()
			p := filepath.Join(dir, n)
			var dataRoute []string
			switch {
			case len(route) > 0 && sameName(n, route[0]):
				dataRoute = route
			case sameName(p, comfyDir), dir == folder && sameName(n, "comfyui"):
				dataRoute = []string{n, "models"}
			}
			switch {
			case all:
				remove = append(remove, p)
			case len(dataRoute) > 0:
				if len(dataRoute) == 1 || !entry.IsDir() {
					keep = append(keep, p)
					continue
				}
				r, k := len(remove), len(keep)
				if err := scan(p, dataRoute[1:]); err != nil {
					return err
				}
				if len(keep) == k {
					remove = append(remove[:r], p)
				}
			case entry.IsDir() && installContains(p, comfyDir):
				if err := scan(p, nil); err != nil {
					return err
				}
			case dir != folder && len(route) > 0 || sameName(p, exe) ||
				dir == folder && slices.ContainsFunc(app, func(a string) bool { return sameName(n, a) }):
				remove = append(remove, p)
			default:
				keep = append(keep, p)
			}
		}
		return nil
	}
	if err := scan(folder, []string{"web", "static", "uploads"}); err != nil {
		return nil, nil
	}
	if all {
		remove = append(remove, folder)
	}
	return
}

func runUninstall(all, yes bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	folder := filepath.Dir(exe)
	if err := validateInstall(folder, exe); err != nil {
		return err
	}
	comfyDir, err := uninstallComfyDir(folder)
	if err != nil {
		return err
	}
	remove, keep := planUninstall(folder, all, exe)
	if remove == nil {
		return fmt.Errorf("cannot inspect install folder %q", folder)
	}
	outside, err := externalInstallPaths(folder, false)
	if err != nil {
		return err
	}
	fmt.Println("Remove (including directory contents):")
	for _, p := range slices.Concat(outside, remove) {
		fmt.Printf("  %q\n", p)
	}
	fmt.Println("Keep:")
	if len(keep) == 0 {
		fmt.Println("  (none)")
	}
	for _, p := range keep {
		fmt.Printf("  %q\n", p)
	}
	if !installContains(folder, comfyDir) {
		fmt.Printf("ComfyUI is outside the install folder and will be kept at %q.\n", comfyDir)
	}
	if !yes {
		if !interactiveInput() {
			return errors.New("uninstall requires interactive stdin or --yes")
		}
		fmt.Print("Type yes to continue: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil || strings.TrimSpace(line) != "yes" {
			return errors.New("uninstall cancelled")
		}
	}
	if err := validateInstall(folder, exe); err != nil {
		return err
	}
	if err := stopOwnInstance(folder); err != nil {
		return err
	}
	// Shutdown can remove the instance file and SQLite sidecars. Never
	// expand the confirmed removal list if the layout changed meanwhile.
	remaining, _ := planUninstall(folder, all, exe)
	if remaining == nil {
		return fmt.Errorf("cannot recheck install folder %q", folder)
	}
	for _, path := range remaining {
		if !slices.Contains(remove, path) {
			return fmt.Errorf("install layout changed at %q, rerun uninstall", path)
		}
	}
	current, err := externalInstallPaths(folder, false)
	if err != nil {
		return err
	}
	if !slices.Equal(current, outside) {
		return errors.New("installer shortcuts or PATH changed, rerun uninstall")
	}
	if len(outside) > 0 {
		removed, err := externalInstallPaths(folder, true)
		if err != nil {
			return err
		}
		for _, p := range removed {
			fmt.Printf("Removed %q\n", p)
		}
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, p := range remaining {
		if sameName(p, exe) || p == folder {
			continue
		}
		rel, err := filepath.Rel(folder, p)
		if err != nil {
			return err
		}
		if err := root.RemoveAll(rel); err != nil {
			return err
		}
		fmt.Printf("Removed %q\n", p)
	}
	if err := finishUninstall(exe, all); err != nil {
		return err
	}
	if !all {
		fmt.Printf("Kept the database, models and uploads. Re-run the installer in %q to restore AIvalon with your data.\n", folder)
	}
	return nil
}
