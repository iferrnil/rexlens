// Package fsatomic provides the single atomic file-write gateway for rexeditor.
// All engine-side modifications (e.g. hunk revert, batch patches) MUST go through WriteFile.
package fsatomic

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrHashMismatch indicates the target file changed on disk since it was read.
var ErrHashMismatch = errors.New("file content hash mismatch")

// WriteRequest describes an optimistic-locked atomic file write.
type WriteRequest struct {
	Path         string
	ExpectedHash string // hex-encoded sha256; empty skips optimistic check (new file or forced write)
	Content      []byte
	Actor        string // e.g. "human", "revert", "agent"
}

// WriteResult reports the new content hash after a successful atomic write.
type WriteResult struct {
	NewHash string
}

// HashBytes returns the lowercase hex SHA-256 digest of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// WriteFile verifies ExpectedHash (if non-empty), writes to a sibling temp file,
// fsyncs the file, atomically renames it into place, and preserves original permissions.
func WriteFile(req WriteRequest) (WriteResult, error) {
	if req.Path == "" {
		return WriteResult{}, errors.New("empty target path")
	}

	perm := os.FileMode(0o644)
	info, statErr := os.Lstat(req.Path)
	if statErr == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return WriteResult{}, fmt.Errorf("refusing to overwrite symlink %q", req.Path)
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return WriteResult{}, fmt.Errorf("stat %q: %w", req.Path, statErr)
	}

	if req.ExpectedHash != "" {
		current, err := os.ReadFile(req.Path)
		if err != nil {
			return WriteResult{}, fmt.Errorf("reading %q for hash check: %w", req.Path, err)
		}
		if got := HashBytes(current); got != req.ExpectedHash {
			return WriteResult{}, fmt.Errorf("%w: expected %s, got %s", ErrHashMismatch, req.ExpectedHash, got)
		}
	}

	dir := filepath.Dir(req.Path)
	tmp, err := os.CreateTemp(dir, ".rexeditor-*.tmp")
	if err != nil {
		return WriteResult{}, fmt.Errorf("creating temp file in %q: %w", dir, err)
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
		return WriteResult{}, fmt.Errorf("writing temp file: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return WriteResult{}, fmt.Errorf("syncing temp file: %w", err)
	}

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return WriteResult{}, fmt.Errorf("setting permissions on temp file: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return WriteResult{}, fmt.Errorf("closing temp file: %w", err)
	}

	if err := os.Rename(tmpPath, req.Path); err != nil {
		return WriteResult{}, fmt.Errorf("renaming temp file to %q: %w", req.Path, err)
	}
	cleanup = false

	syncDir(dir)

	return WriteResult{NewHash: HashBytes(req.Content)}, nil
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer func() { _ = d.Close() }()
	_ = d.Sync()
}
