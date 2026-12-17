//go:build !linux && !windows && !darwin && !freebsd

package comfy

import "errors"

func (realRunner) FreeBytes(string) (uint64, error) {
	return 0, errors.New("disk space check is unavailable on this platform")
}
