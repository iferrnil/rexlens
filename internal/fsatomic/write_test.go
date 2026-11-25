package fsatomic

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileOptimisticLock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	target := filepath.Join(dir, "sample.txt")

	initial := []byte("hello\n")
	res, err := WriteFile(WriteRequest{
		Path:    target,
		Content: initial,
		Actor:   "test",
	})
	if err != nil {
		t.Fatalf("initial write failed: %v", err)
	}

	if res.NewHash != HashBytes(initial) {
		t.Fatalf("unexpected hash: got %s, want %s", res.NewHash, HashBytes(initial))
	}

	// Valid expected hash succeeds.
	updated := []byte("hello world\n")
	if _, err := WriteFile(WriteRequest{
		Path:         target,
		ExpectedHash: res.NewHash,
		Content:      updated,
		Actor:        "test",
	}); err != nil {
		t.Fatalf("expected matching hash write to succeed, got %v", err)
	}

	// Stale expected hash fails with ErrHashMismatch.
	_, err = WriteFile(WriteRequest{
		Path:         target,
		ExpectedHash: res.NewHash,
		Content:      []byte("stale\n"),
		Actor:        "test",
	})
	if !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("expected ErrHashMismatch, got %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("reading target: %v", err)
	}
	if string(got) != string(updated) {
		t.Fatalf("file content corrupted: got %q, want %q", string(got), string(updated))
	}
}
