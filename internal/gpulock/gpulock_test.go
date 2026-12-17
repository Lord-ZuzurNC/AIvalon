package gpulock

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestExclusiveRefusedWhileShared(t *testing.T) {
	release, ok := TryShared()
	if !ok {
		t.Fatal("could not acquire shared GPU lock")
	}
	defer release()
	if exclusive, ok := TryExclusive(); ok {
		exclusive()
		t.Fatal("acquired exclusive GPU lock while shared")
	}
}

func TestSharedBlocksUntilExclusiveReleased(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release, ok := TryExclusive()
		if !ok {
			t.Fatal("could not acquire exclusive GPU lock")
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			unlock, err := Shared(ctx)
			if err == nil {
				unlock()
			}
			done <- err
		}()
		synctest.Wait()
		select {
		case err := <-done:
			release()
			t.Fatalf("Shared returned before exclusive release: %v", err)
		default:
		}
		release()
		if err := <-done; err != nil {
			t.Fatalf("Shared after exclusive release: %v", err)
		}
	})
}

func TestSharedHonoursContextCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release, ok := TryExclusive()
		if !ok {
			t.Fatal("could not acquire exclusive GPU lock")
		}
		defer release()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			unlock, err := Shared(ctx)
			if err == nil {
				unlock()
			}
			done <- err
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Shared returned %v, want context.Canceled", err)
			}
		default:
			t.Fatal("Shared is still blocked after cancellation")
		}
	})
}

func TestTryExclusiveThenTryShared(t *testing.T) {
	release, ok := TryExclusive()
	if !ok {
		t.Fatal("could not acquire exclusive GPU lock")
	}
	defer release()
	if shared, ok := TryShared(); ok {
		shared()
		t.Fatal("acquired shared GPU lock while exclusive")
	}
}
