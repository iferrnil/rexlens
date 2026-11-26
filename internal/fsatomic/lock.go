package fsatomic

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

var pathMu sync.Map // map[string]*sync.Mutex

func mutexFor(path string) *sync.Mutex {
	key, err := filepath.Abs(path)
	if err != nil {
		key = filepath.Clean(path)
	}
	if v, ok := pathMu.Load(key); ok {
		return v.(*sync.Mutex)
	}
	mu := &sync.Mutex{}
	actual, _ := pathMu.LoadOrStore(key, mu)
	return actual.(*sync.Mutex)
}

// WithLock acquires both an in-process per-path mutex and an OS advisory file lock (flock)
// on lockPath, executes fn, and releases both locks. Safe across goroutines and processes.
func WithLock(lockPath string, fn func() error) error {
	mu := mutexFor(lockPath)
	mu.Lock()
	defer mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return fmt.Errorf("creating lock dir for %q: %w", lockPath, err)
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("opening lock file %q: %w", lockPath, err)
	}
	defer func() { _ = f.Close() }()

	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		return fmt.Errorf("acquiring flock on %q: %w", lockPath, err)
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()

	return fn()
}
