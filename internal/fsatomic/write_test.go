package fsatomic

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWriteFileOptimisticLock(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	target := filepath.Join(dir, "sample.txt")

	initial := []byte("hello\n")
	if err := WriteFile(WriteRequest{
		Path:    target,
		Content: initial,
	}); err != nil {
		t.Fatalf("initial write failed: %v", err)
	}

	initialHash := HashBytes(initial)

	// Valid expected hash succeeds.
	updated := []byte("hello world\n")
	if err := WriteFile(WriteRequest{
		Path:         target,
		ExpectedHash: initialHash,
		Content:      updated,
	}); err != nil {
		t.Fatalf("expected matching hash write to succeed, got %v", err)
	}

	// Stale expected hash fails with ErrHashMismatch.
	err := WriteFile(WriteRequest{
		Path:         target,
		ExpectedHash: initialHash,
		Content:      []byte("stale\n"),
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
	if err := WriteJSON(cfgPath, sample{Name: "rexlens", Count: 2}); err != nil {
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

func TestReadRootFileLimitedAndWriteFileRejectFIFO(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo failed: %v", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot failed: %v", err)
	}
	defer func() { _ = root.Close() }()

	if _, _, err := ReadRootFileLimited(root, "pipe.fifo", 1024); !errors.Is(err, ErrNotRegularFile) {
		t.Fatalf("expected ErrNotRegularFile for FIFO read, got %v", err)
	}

	if err := WriteFile(WriteRequest{
		Path:         fifoPath,
		ExpectedHash: HashBytes([]byte("anything")),
		Content:      []byte("data"),
	}); !errors.Is(err, ErrNotRegularFile) {
		t.Fatalf("expected ErrNotRegularFile for FIFO write, got %v", err)
	}
}
