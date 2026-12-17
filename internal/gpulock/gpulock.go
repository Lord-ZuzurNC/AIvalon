// Package gpulock coordinates app-wide access to the GPU.
package gpulock

import (
	"context"
	"sync"
)

var gpu struct {
	sync.Mutex
	shared        int
	exclusiveDone chan struct{}
}

// Shared acquires shared access, waiting for exclusive access to end or for ctx to be canceled.
func Shared(ctx context.Context) (release func(), err error) {
	for {
		gpu.Lock()
		if err := ctx.Err(); err != nil {
			gpu.Unlock()
			return nil, err
		}
		done := gpu.exclusiveDone
		if done == nil {
			gpu.shared++
			gpu.Unlock()
			return releaseShared, nil
		}
		gpu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
		}
	}
}

// TryShared acquires shared access if there is no exclusive holder.
func TryShared() (release func(), ok bool) {
	gpu.Lock()
	defer gpu.Unlock()
	if gpu.exclusiveDone != nil {
		return nil, false
	}
	gpu.shared++
	return releaseShared, true
}

func releaseShared() {
	gpu.Lock()
	defer gpu.Unlock()
	gpu.shared--
}

// TryExclusive acquires exclusive access if there are no other holders.
func TryExclusive() (release func(), ok bool) {
	gpu.Lock()
	defer gpu.Unlock()
	if gpu.shared != 0 || gpu.exclusiveDone != nil {
		return nil, false
	}
	gpu.exclusiveDone = make(chan struct{})
	return func() {
		gpu.Lock()
		defer gpu.Unlock()
		close(gpu.exclusiveDone)
		gpu.exclusiveDone = nil
	}, true
}

// ExclusiveHeld reports whether there is an exclusive holder.
func ExclusiveHeld() bool {
	gpu.Lock()
	defer gpu.Unlock()
	return gpu.exclusiveDone != nil
}

// SharedHeld reports whether there are any shared holders.
func SharedHeld() bool {
	gpu.Lock()
	defer gpu.Unlock()
	return gpu.shared != 0
}
