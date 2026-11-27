package fsatomic

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

var pathMu sync.Map // map[string]chan struct{}

func lockChanFor(path string) chan struct{} {
	key, err := filepath.Abs(path)
	if err != nil {
		key = filepath.Clean(path)
	}
	if v, ok := pathMu.Load(key); ok {
		return v.(chan struct{})
	}
	ch := make(chan struct{}, 1)
	actual, _ := pathMu.LoadOrStore(key, ch)
	return actual.(chan struct{})
}

// WithLock acquires both an in-process per-path mutex and an OS advisory file lock (flock)
// on lockPath, executes fn, and releases both locks. Safe across goroutines and processes.
func WithLock(lockPath string, fn func() error) error {
	return WithLockContext(context.Background(), lockPath, fn)
}

// WithLockContext behaves like WithLock while respecting ctx cancellation/deadlines
// while waiting for lock acquisition.
func WithLockContext(ctx context.Context, lockPath string, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	ch := lockChanFor(lockPath)
	select {
	case ch <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("waiting for in-process lock on %q: %w", lockPath, ctx.Err())
	}
	defer func() { <-ch }()

	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return fmt.Errorf("creating lock dir for %q: %w", lockPath, err)
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("opening lock file %q: %w", lockPath, err)
	}
	defer func() { _ = f.Close() }()

	backoff := 10 * time.Millisecond
	const maxBackoff = 50 * time.Millisecond
	for {
		flockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if flockErr == nil {
			break
		}
		if errors.Is(flockErr, syscall.EINTR) {
			continue
		}
		if errors.Is(flockErr, syscall.EWOULDBLOCK) {
			select {
			case <-ctx.Done():
				return fmt.Errorf("waiting for flock on %q: %w", lockPath, ctx.Err())
			case <-time.After(backoff):
			}
			if backoff < maxBackoff {
				backoff = min(maxBackoff, backoff*2)
			}
			continue
		}
		return fmt.Errorf("acquiring flock on %q: %w", lockPath, flockErr)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()

	return fn()
}
