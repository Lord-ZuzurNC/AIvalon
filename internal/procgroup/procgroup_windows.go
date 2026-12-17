//go:build windows

package procgroup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

// CREATE_NEW_PROCESS_GROUP isolates sidecars from AIvalon's console Ctrl+C.
func SysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func Terminate(p *os.Process) { Kill(p) }

func Kill(p *os.Process) {
	if dir, err := windows.GetSystemDirectory(); err == nil {
		cmd := exec.Command(filepath.Join(dir, "taskkill.exe"), "/T", "/F", "/PID", strconv.Itoa(p.Pid))
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if err := cmd.Run(); err == nil {
			return
		}
	}
	p.Kill()
}
