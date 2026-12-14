//go:build !linux && !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func processRunning(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func signalProcess(pid int, force bool) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer p.Release()
	if force {
		return p.Kill()
	}
	return p.Signal(syscall.SIGTERM)
}

func isAivalonProcess(int) bool    { return false }
func ownsSidecar(int, int) bool    { return false }
func listeningPID(string) int      { return 0 }
func legacyPID(string) int         { return 0 }
func legacyStopHint(string) string { return "`pkill -x aivalon`" }
func childPIDs(int) []int          { return nil }
func listeningPorts(int) []int     { return nil }

func addressInUse(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }

// CreateTemp already creates the file with mode 0600.
func protectInstanceFile(string) error { return nil }
