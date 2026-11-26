package snapshot

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ValidateRelPath verifies that relPath is a clean repository-relative path without
// empty segments, drive/root prefixes, control characters, or ".." traversal.
func ValidateRelPath(relPath string) (string, error) {
	if relPath == "" {
		return "", errors.New("empty relative path")
	}
	if strings.ContainsAny(relPath, "\x00\r\n") {
		return "", errors.New("relative path contains forbidden control character")
	}
	local := filepath.FromSlash(relPath)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("path escapes repository root: %q", relPath)
	}
	cleaned := filepath.Clean(local)
	if cleaned == "." {
		return "", errors.New("relative path points to repository root")
	}
	return cleaned, nil
}

// ReadRepoFileLimited safely opens relPath rooted inside repoDir using os.OpenRoot,
// rejects non-regular files (directories, FIFOs, devices, escaping symlinks), and
// reads at most maxBytes. Returns (nil, true, nil) when the file exceeds maxBytes.
func ReadRepoFileLimited(repoDir, relPath string, maxBytes int64) ([]byte, bool, error) {
	local, err := ValidateRelPath(relPath)
	if err != nil {
		return nil, false, err
	}

	root, err := os.OpenRoot(repoDir)
	if err != nil {
		return nil, false, fmt.Errorf("opening repository root %q: %w", repoDir, err)
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(local)
	if err != nil {
		return nil, false, fmt.Errorf("opening %q: %w", relPath, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, false, fmt.Errorf("stat %q: %w", relPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%q is not a regular file", relPath)
	}
	if info.Size() > maxBytes {
		return nil, true, nil
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("reading %q: %w", relPath, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, true, nil
	}
	return data, false, nil
}

// ResolveSafeRepoPath resolves relPath inside repoDir while verifying that no existing
// parent directory (or leaf target when followLeaf is true) escapes canonical repoDir
// via ".." or symlinks.
func ResolveSafeRepoPath(repoDir, relPath string, followLeaf bool) (string, error) {
	local, err := ValidateRelPath(relPath)
	if err != nil {
		return "", err
	}

	canonRoot, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		canonRoot, err = filepath.Abs(repoDir)
		if err != nil {
			return "", fmt.Errorf("resolving repository root %q: %w", repoDir, err)
		}
	}
	canonRoot = filepath.Clean(canonRoot)

	parentRel := filepath.Dir(local)
	if parentRel != "." {
		if err := checkExistingPathWithin(canonRoot, parentRel); err != nil {
			return "", fmt.Errorf("parent directory for %q: %w", relPath, err)
		}
	}

	target := filepath.Join(canonRoot, local)
	if followLeaf {
		if evalTarget, evalErr := filepath.EvalSymlinks(target); evalErr == nil {
			if !isContainedCanonical(evalTarget, canonRoot) {
				return "", fmt.Errorf("target path %q escapes repository root via symlink", relPath)
			}
		} else if !errors.Is(evalErr, os.ErrNotExist) {
			return "", fmt.Errorf("resolving %q: %w", relPath, evalErr)
		}
	}
	return target, nil
}

func checkExistingPathWithin(canonRoot, relDir string) error {
	parts := strings.Split(relDir, string(filepath.Separator))
	cur := canonRoot
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return evalErr
			}
			if !isContainedCanonical(resolved, canonRoot) {
				return errors.New("symlink points outside repository root")
			}
		}
	}
	return nil
}

func isContainedCanonical(path, root string) bool {
	cleanPath := filepath.Clean(path)
	cleanRoot := filepath.Clean(root)
	if cleanPath == cleanRoot {
		return true
	}
	return strings.HasPrefix(cleanPath, cleanRoot+string(filepath.Separator))
}

func validateGitRef(ref string) error {
	if ref == "" {
		return errors.New("empty git ref")
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("invalid git ref starting with '-': %q", ref)
	}
	for _, r := range ref {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("invalid control or whitespace character in git ref %q", ref)
		}
	}
	return nil
}
