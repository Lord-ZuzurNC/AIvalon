//go:build !linux && !windows

package procgroup

import (
	"os"
	"syscall"
)

// Non-Linux Unix (macOS, BSD): same process-group approach as Linux, minus
// Pdeathsig (Linux-only). Compiles, but only Linux is actually tested.
func SysProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

func Terminate(p *os.Process) { syscall.Kill(-p.Pid, syscall.SIGTERM) }
func Kill(p *os.Process)      { syscall.Kill(-p.Pid, syscall.SIGKILL) }
