package comfy

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

func removalError(err error) error {
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return fmt.Errorf("%w: %w", ErrEngineStillRunning, err)
	}
	return err
}
