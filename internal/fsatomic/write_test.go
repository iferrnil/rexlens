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

func TestWriteJSONAndReadRootFileLimited(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nested", "state.json")
	type sample struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	if err := WriteJSON(cfgPath, "test", sample{Name: "rexlens", Count: 2}); err != nil {
		t.Fatalf("WriteJSON failed: %v", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot failed: %v", err)
	}
	defer func() { _ = root.Close() }()

	data, truncated, err := ReadRootFileLimited(root, filepath.Join("nested", "state.json"), 1024)
	if err != nil || truncated || len(data) == 0 {
		t.Fatalf("expected readable json under limit, got data=%q truncated=%v err=%v", string(data), truncated, err)
	}

	_, truncated, err = ReadRootFileLimited(root, filepath.Join("nested", "state.json"), 4)
	if err != nil || !truncated {
		t.Fatalf("expected truncated=true when file exceeds maxBytes, got truncated=%v err=%v", truncated, err)
	}

	if _, _, err := ReadRootFileLimited(root, "nested", 1024); err == nil {
		t.Fatal("expected directory open to be rejected as non-regular file")
	}
}
