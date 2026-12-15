//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func externalInstallPaths(folder string, apply bool) (paths []string, err error) {
	if runtime.GOOS != "linux" {
		return nil, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	launcher := filepath.Join(folder, "run-aivalon.sh")
	// Match the installer's printf %q without evaluating the shim.
	quoted, err := exec.Command("/bin/bash", "-c", `printf %q "$1"`, "bash", launcher).Output()
	if err != nil {
		return nil, err
	}
	for _, file := range []struct{ name, line string }{
		{".local/bin/aivalon", `exec ` + string(quoted) + ` "$@"`},
		{".local/share/applications/aivalon.desktop", `Exec="` + launcher + `"`},
	} {
		path := filepath.Join(home, file.name)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if slices.Contains(strings.Split(string(b), "\n"), file.line) {
			if apply {
				if err := os.Remove(path); err != nil {
					return nil, err
				}
			}
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func finishUninstall(exe string, all bool) error {
	if err := os.Remove(exe); err != nil {
		return err
	}
	fmt.Printf("Removed %q\n", exe)
	if all {
		folder := filepath.Dir(exe)
		if err := os.Remove(folder); err != nil {
			return err
		}
		fmt.Printf("Removed %q\n", folder)
	}
	return nil
}
