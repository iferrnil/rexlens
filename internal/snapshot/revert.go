package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/lang/rexeditor/internal/fsatomic"
)

// RevertHunk applies the reverse patch of a single hunk to the working tree file
// and writes the resulting content atomically through fsatomic.WriteFile.
func RevertHunk(ctx context.Context, repoDir string, file FileChange, hunkIdx int) error {
	if file.Binary || file.Truncated {
		return errors.New("cannot revert hunk on binary or truncated file")
	}
	if hunkIdx < 0 || hunkIdx >= len(file.Hunks) {
		return fmt.Errorf("hunk index %d out of range", hunkIdx)
	}

	targetPath, err := ResolveSafeRepoPath(repoDir, file.Path, true)
	if err != nil {
		return fmt.Errorf("resolving %q for hunk revert: %w", file.Path, err)
	}
	original, err := os.ReadFile(targetPath)
	if err != nil {
		return fmt.Errorf("reading %q before hunk revert: %w", file.Path, err)
	}
	expectedHash := fsatomic.HashBytes(original)

	patch, err := buildSingleHunkPatch(file, file.Hunks[hunkIdx])
	if err != nil {
		return fmt.Errorf("building reverse patch for %q: %w", file.Path, err)
	}

	isCRLF := isPredominantlyCRLF(original)
	workContent := original
	if isCRLF {
		workContent = bytes.ReplaceAll(original, []byte("\r\n"), []byte("\n"))
	}

	patched, err := applyReversePatchInTemp(ctx, file.Path, workContent, patch)
	if err != nil {
		return fmt.Errorf("reverting hunk %d of %q: %w", hunkIdx, file.Path, err)
	}
	if isCRLF {
		patched = bytes.ReplaceAll(patched, []byte("\n"), []byte("\r\n"))
	}

	_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:         targetPath,
		ExpectedHash: expectedHash,
		Content:      patched,
		Actor:        "revert",
	})
	if err != nil {
		return fmt.Errorf("writing reverted file %q: %w", file.Path, err)
	}

	return nil
}

func isPredominantlyCRLF(data []byte) bool {
	crlfCount := bytes.Count(data, []byte("\r\n"))
	if crlfCount == 0 {
		return false
	}
	totalLF := bytes.Count(data, []byte("\n"))
	loneLF := totalLF - crlfCount
	return crlfCount >= loneLF
}

// RevertFile restores a file to its BaseRef state via fsatomic.WriteFile,
// or removes it if it was newly added relative to BaseRef.
func RevertFile(ctx context.Context, repoDir, baseRef string, file FileChange) error {
	followLeaf := file.Status != "A" && file.Kind != KindSymlink
	targetPath, err := ResolveSafeRepoPath(repoDir, file.Path, followLeaf)
	if err != nil {
		return fmt.Errorf("resolving %q for file revert: %w", file.Path, err)
	}

	if file.Status == "A" {
		if err := os.Remove(targetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing added file %q: %w", file.Path, err)
		}
		return nil
	}

	if baseRef == "" {
		baseRef = resolveHeadOrEmpty(ctx, repoDir)
	}
	if err := validateGitRef(baseRef); err != nil {
		return err
	}

	srcPath := file.Path
	restorePath := targetPath
	if file.Status == "R" && file.OldPath != "" {
		srcPath = file.OldPath
		oldTarget, oldErr := ResolveSafeRepoPath(repoDir, file.OldPath, file.Kind != KindSymlink)
		if oldErr != nil {
			return fmt.Errorf("resolving %q for rename revert: %w", file.OldPath, oldErr)
		}
		restorePath = oldTarget
	}
	if _, err := ValidateRelPath(srcPath); err != nil {
		return err
	}

	content, err := runGitBytes(ctx, repoDir, nil, "cat-file", "blob", "--end-of-options", baseRef+":"+filepath.ToSlash(srcPath))
	if err != nil {
		return fmt.Errorf("reading base content of %q at %s: %w", srcPath, baseRef, err)
	}

	if err := os.MkdirAll(filepath.Dir(restorePath), 0o755); err != nil {
		return fmt.Errorf("creating parent directory for %q: %w", srcPath, err)
	}

	if file.Kind == KindSymlink {
		if err := os.Remove(restorePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing existing symlink %q: %w", srcPath, err)
		}
		if err := os.Symlink(string(content), restorePath); err != nil {
			return fmt.Errorf("restoring symlink %q: %w", srcPath, err)
		}
	} else {
		_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
			Path:    restorePath,
			Content: content,
			Actor:   "revert",
		})
		if err != nil {
			return fmt.Errorf("restoring %q: %w", srcPath, err)
		}
		if modeOut, modeErr := runGitBytes(ctx, repoDir, nil, "ls-tree", "--end-of-options", baseRef, "--", filepath.ToSlash(srcPath)); modeErr == nil {
			outStr := string(modeOut)
			switch {
			case strings.HasPrefix(outStr, "100755 "):
				if chmodErr := os.Chmod(restorePath, 0o755); chmodErr != nil {
					return fmt.Errorf("restoring executable permission on %q: %w", srcPath, chmodErr)
				}
			case strings.HasPrefix(outStr, "100644 "):
				if chmodErr := os.Chmod(restorePath, 0o644); chmodErr != nil {
					return fmt.Errorf("restoring regular permission on %q: %w", srcPath, chmodErr)
				}
			}
		}
	}

	if file.Status == "R" && file.OldPath != "" && restorePath != targetPath {
		if err := os.Remove(targetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing renamed destination %q: %w", file.Path, err)
		}
	}

	return nil
}

func buildSingleHunkPatch(file FileChange, hunk Hunk) (string, error) {
	if _, err := ValidateRelPath(file.Path); err != nil {
		return "", err
	}
	if file.OldPath != "" {
		if _, err := ValidateRelPath(file.OldPath); err != nil {
			return "", err
		}
	}
	patchPath := filepath.ToSlash(file.Path)

	var sb strings.Builder
	sb.WriteString("diff --git ")
	sb.WriteString(formatPatchSidePath("a/", patchPath))
	sb.WriteByte(' ')
	sb.WriteString(formatPatchSidePath("b/", patchPath))
	sb.WriteByte('\n')
	sb.WriteString("--- ")
	sb.WriteString(formatPatchSidePath("a/", patchPath))
	sb.WriteByte('\n')
	sb.WriteString("+++ ")
	sb.WriteString(formatPatchSidePath("b/", patchPath))
	sb.WriteByte('\n')
	sb.WriteString(hunk.Header)
	sb.WriteByte('\n')

	for _, l := range hunk.Lines {
		switch l.Kind {
		case LineAdd:
			sb.WriteByte('+')
		case LineDel:
			sb.WriteByte('-')
		default:
			sb.WriteByte(' ')
		}
		sb.WriteString(l.Text)
		sb.WriteByte('\n')
		if l.NoNewline {
			sb.WriteString(`\ No newline at end of file`)
			sb.WriteByte('\n')
		}
	}

	return sb.String(), nil
}

func formatPatchSidePath(prefix, rel string) string {
	full := prefix + rel
	if strings.ContainsAny(full, " \t\"\\") {
		return fmt.Sprintf("%q", full)
	}
	return full
}

// applyReversePatchInTemp applies a reverse unified patch inside an isolated temp directory
// so the user's real workspace is only modified via fsatomic.WriteFile after verification.
func applyReversePatchInTemp(ctx context.Context, relPath string, content []byte, patch string) ([]byte, error) {
	local, err := ValidateRelPath(relPath)
	if err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp("", "rexeditor-revert-*")
	if err != nil {
		return nil, fmt.Errorf("creating temp revert dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tmpTarget := filepath.Join(tmpDir, local)
	if err := os.MkdirAll(filepath.Dir(tmpTarget), 0o755); err != nil {
		return nil, fmt.Errorf("creating temp subdirs: %w", err)
	}
	if err := os.WriteFile(tmpTarget, content, 0o644); err != nil {
		return nil, fmt.Errorf("writing temp copy: %w", err)
	}

	// First attempt: strict reverse apply.
	if err := runGitApply(ctx, tmpDir, patch, false); err != nil {
		// Second attempt: tolerate slight context drift with --recount / reduced context.
		if retryErr := runGitApply(ctx, tmpDir, patch, true); retryErr != nil {
			return nil, fmt.Errorf("hunk context drifted and patch failed: %w", retryErr)
		}
	}

	result, err := os.ReadFile(tmpTarget)
	if err != nil {
		return nil, fmt.Errorf("reading patched temp copy: %w", err)
	}
	return result, nil
}

func runGitApply(ctx context.Context, dir, patch string, fuzzy bool) error {
	args := []string{"apply", "--reverse", "--whitespace=nowarn"}
	if fuzzy {
		args = append(args, "-C1", "--recount")
	}

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = isolatedGitApplyEnv(dir)
	cmd.Stdin = strings.NewReader(patch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git apply (%s): %w", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

func isolatedGitApplyEnv(tmpDir string) []string {
	sysEnv := os.Environ()
	out := make([]string, 0, len(sysEnv)+2)
	for _, entry := range sysEnv {
		if strings.HasPrefix(entry, "GIT_DIR=") ||
			strings.HasPrefix(entry, "GIT_WORK_TREE=") ||
			strings.HasPrefix(entry, "GIT_INDEX_FILE=") ||
			strings.HasPrefix(entry, "GIT_COMMON_DIR=") ||
			strings.HasPrefix(entry, "GIT_CEILING_DIRECTORIES=") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "GIT_OPTIONAL_LOCKS=0", "GIT_CEILING_DIRECTORIES="+filepath.Dir(tmpDir))
	return out
}

func runGitBytes(ctx context.Context, repoDir string, env []string, args ...string) ([]byte, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", repoDir)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = gitCommandEnv(env)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.Bytes(), nil
}
