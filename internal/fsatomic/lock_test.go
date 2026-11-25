package fsatomic

import (
	"path/filepath"
	"sync"
	"testing"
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
