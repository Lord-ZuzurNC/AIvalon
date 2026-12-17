//go:build !windows

package comfy

func removalError(err error) error { return err }
