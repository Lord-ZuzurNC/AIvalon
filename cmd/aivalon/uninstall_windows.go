package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func interactiveInput() bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) == nil
}

func externalInstallPaths(folder string, apply bool) ([]string, error) {
	const script = `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
$dir = $env:AIVALON_UNINSTALL_DIR
$apply = $env:AIVALON_UNINSTALL_APPLY -eq 'true'
$desktop = [Environment]::GetFolderPath('Desktop')
if ($desktop) {
  $link = Join-Path $desktop 'AIvalon.lnk'
  if (Test-Path -LiteralPath $link -PathType Leaf) {
    $shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($link)
    $launcher = Join-Path $dir 'run-aivalon.ps1'
    if ($shortcut.Arguments -eq ('-NoProfile -ExecutionPolicy Bypass -File "' + $launcher + '"') -and
        $shortcut.TargetPath -eq (Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe')) {
      if ($apply) { Remove-Item -LiteralPath $link }
      $link
    }
  }
}
$bin = Join-Path $dir 'bin'
$path = [Environment]::GetEnvironmentVariable('Path','User')
$entries = @($path -split ';')
$keep = @($entries | Where-Object {
  [Environment]::ExpandEnvironmentVariables($_.Trim().Trim('"')).TrimEnd('\') -ne $bin
})
if ($keep.Count -lt $entries.Count) {
  if ($apply) { [Environment]::SetEnvironmentVariable('Path', ($keep -join ';'), 'User') }
  "User Path entry: $bin"
}`
	cmd := exec.Command("powershell", "-NoProfile", "-Command", script)
	cmd.Env = append(os.Environ(), "AIVALON_UNINSTALL_DIR="+folder, fmt.Sprintf("AIVALON_UNINSTALL_APPLY=%t", apply))
	b, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("checking Windows installation: %w: %s", err, b)
	}
	output := strings.TrimSpace(string(b))
	if output == "" {
		return nil, nil
	}
	return strings.Split(output, "\r\n"), nil
}

func finishUninstall(exe string, all bool) error {
	folder := filepath.Dir(exe)
	// Expand paths once in cmd, with delayed expansion disabled. Start outside
	// the install directory so the helper doesn't hold it open.
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(system, "cmd.exe"))
	cmd.Dir = system
	cmd.Env = append(os.Environ(), "AIVALON_EXE="+exe, "AIVALON_DIR="+folder)
	line := `cmd.exe /d /v:off /c ping -n 3 127.0.0.1 >nul & del /f /q "%AIVALON_EXE%"`
	if all {
		line += ` & rmdir "%AIVALON_DIR%"`
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line, CreationFlags: windows.DETACHED_PROCESS, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Printf("Scheduled removal of %q after exit.\n", exe)
	if all {
		fmt.Printf("Scheduled removal of %q after exit.\n", folder)
	}
	return cmd.Process.Release()
}
