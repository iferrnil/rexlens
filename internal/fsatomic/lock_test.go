package fsatomic

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestWithLockSerializesConcurrentWriters(t *testing.T) {
	t.Parallel()

	lockPath := filepath.Join(t.TempDir(), "state.lock")
	counter := 0

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				err := WithLock(lockPath, func() error {
					counter++
					return nil
				})
				if err != nil {
					t.Errorf("WithLock failed: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	if counter != 80 {
		t.Fatalf("expected counter=80, got %d", counter)
	}
}

func TestWithLockContextCancelsWhileInProcessLockHeld(t *testing.T) {
	t.Parallel()

	lockPath := filepath.Join(t.TempDir(), "inproc.lock")
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		done <- WithLock(lockPath, func() error {
			close(entered)
			<-release
			return nil
		})
	}()

	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	err := WithLockContext(ctx, lockPath, func() error { return nil })
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded waiting on in-process lock, got %v", err)
	}
	if holderErr := <-done; holderErr != nil {
		t.Fatalf("holder lock failed: %v", holderErr)
	}
}
