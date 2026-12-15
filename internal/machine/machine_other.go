//go:build !linux && !windows

package machine

import "runtime"

func detect() Specs { return Specs{OS: runtime.GOOS} }

func otherGPU() (string, float64) { return "", 0 }
