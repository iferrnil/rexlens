// Package fsatomic provides the single atomic file-write gateway for rexlens.
// All engine-side modifications (e.g. hunk revert, batch patches) MUST go through WriteFile.
package fsatomic

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// ErrHashMismatch indicates the target file changed on disk since it was read.
var ErrHashMismatch = errors.New("file content hash mismatch")

// ErrNotRegularFile indicates the opened path is not a regular file.
var ErrNotRegularFile = errors.New("not a regular file")

// WriteRequest describes an optimistic-locked atomic file write.
type WriteRequest struct {
	Path         string
	ExpectedHash string // hex-encoded sha256; empty skips optimistic check (new file or forced write)
	Content      []byte
}

// HashBytes returns the lowercase hex SHA-256 digest of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// WriteFile verifies ExpectedHash (if non-empty), writes to a sibling temp file,
// fsyncs the file, atomically renames it into place, and preserves original permissions.
func WriteFile(req WriteRequest) error {
	if req.Path == "" {
		return errors.New("empty target path")
	}

	perm := os.FileMode(0o644)
	info, statErr := os.Lstat(req.Path)
	if statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to overwrite symlink %q", req.Path)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite non-regular file %q: %w", req.Path, ErrNotRegularFile)
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("stat %q: %w", req.Path, statErr)
	}

	if req.ExpectedHash != "" {
		current, err := os.ReadFile(req.Path)
		if err != nil {
			return fmt.Errorf("reading %q for hash check: %w", req.Path, err)
		}
		if got := HashBytes(current); got != req.ExpectedHash {
			return fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, req.ExpectedHash, got)
		}
	}

	dir := filepath.Dir(req.Path)
	tmp, err := os.CreateTemp(dir, ".rexlens-*.tmp")
	if err != nil {
		return fmt.Errorf("creating temp file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(req.Content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing temp file: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("syncing temp file: %w", err)
	}

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("setting permissions on temp file: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing temp file: %w", err)
	}

	if err := os.Rename(tmpPath, req.Path); err != nil {
		return fmt.Errorf("renaming temp file to %q: %w", req.Path, err)
	}
	cleanup = false

	syncDir(dir)

	return nil
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer func() { _ = d.Close() }()
	_ = d.Sync()
}

// WriteJSON ensures parent directory exists, marshals v with 2-space indentation
// and a trailing newline, and writes it atomically via WriteFile.
func WriteJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating dir for %q: %w", path, err)
	}
	payload, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling json for %q: %w", path, err)
	}
	payload = append(payload, '\n')
	if err := WriteFile(WriteRequest{
		Path:    path,
		Content: payload,
	}); err != nil {
		return fmt.Errorf("writing %q: %w", path, err)
	}
	return nil
}

// ReadRootFileLimited opens local inside root, rejects non-regular files, and reads
// at most maxBytes. Returns (nil, true, nil) when the file exceeds maxBytes.
func ReadRootFileLimited(root *os.Root, local string, maxBytes int64) ([]byte, bool, error) {
	statInfo, err := root.Stat(local)
	if err != nil {
		return nil, false, err
	}
	if !statInfo.Mode().IsRegular() {
		return nil, false, ErrNotRegularFile
	}
	if statInfo.Size() > maxBytes {
		return nil, true, nil
	}

	f, err := root.OpenFile(local, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, ErrNotRegularFile
	}
	if info.Size() > maxBytes {
		return nil, true, nil
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, true, nil
	}
	return data, false, nil
}
