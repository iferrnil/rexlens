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

	targetPath := filepath.Join(repoDir, file.Path)
	original, err := os.ReadFile(targetPath)
	if err != nil {
		return fmt.Errorf("reading %q before hunk revert: %w", file.Path, err)
	}
	expectedHash := fsatomic.HashBytes(original)

	patch := buildSingleHunkPatch(file, file.Hunks[hunkIdx])

	patched, err := applyReversePatchInTemp(ctx, file.Path, original, patch)
	if err != nil {
		return fmt.Errorf("reverting hunk %d of %q: %w", hunkIdx, file.Path, err)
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

// RevertFile restores a file to its BaseRef state via fsatomic.WriteFile,
// or removes it if it was newly added relative to BaseRef.
func RevertFile(ctx context.Context, repoDir, baseRef string, file FileChange) error {
	targetPath := filepath.Join(repoDir, file.Path)

	if file.Status == "A" {
		if err := os.Remove(targetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing added file %q: %w", file.Path, err)
		}
		return nil
	}

	if baseRef == "" {
		baseRef = resolveHeadOrEmpty(ctx, repoDir)
	}

	srcPath := file.Path
	if file.OldPath != "" {
		srcPath = file.OldPath
	}

	content, err := runGitBytes(ctx, repoDir, nil, "show", baseRef+":"+srcPath)
	if err != nil {
		return fmt.Errorf("reading base content of %q at %s: %w", srcPath, baseRef, err)
	}

	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return fmt.Errorf("creating parent directory for %q: %w", file.Path, err)
	}

	_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:    targetPath,
		Content: content,
		Actor:   "revert",
	})
	if err != nil {
		return fmt.Errorf("restoring %q: %w", file.Path, err)
	}

	return nil
}

func buildSingleHunkPatch(file FileChange, hunk Hunk) string {
	oldPath := file.Path
	if file.OldPath != "" {
		oldPath = file.OldPath
	}

	var sb strings.Builder
	sb.WriteString("diff --git a/")
	sb.WriteString(oldPath)
	sb.WriteString(" b/")
	sb.WriteString(file.Path)
	sb.WriteByte('\n')
	sb.WriteString("--- a/")
	sb.WriteString(oldPath)
	sb.WriteByte('\n')
	sb.WriteString("+++ b/")
	sb.WriteString(file.Path)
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
	}

	return sb.String()
}

// applyReversePatchInTemp applies a reverse unified patch inside an isolated temp directory
// so the user's real workspace is only modified via fsatomic.WriteFile after verification.
func applyReversePatchInTemp(ctx context.Context, relPath string, content []byte, patch string) ([]byte, error) {
	tmpDir, err := os.MkdirTemp("", "rexeditor-revert-*")
	if err != nil {
		return nil, fmt.Errorf("creating temp revert dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	tmpTarget := filepath.Join(tmpDir, relPath)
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
	cmd.Stdin = strings.NewReader(patch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git apply (%s): %w", strings.TrimSpace(stderr.String()), err)
	}
	return nil
}

func runGitBytes(ctx context.Context, repoDir string, env []string, args ...string) ([]byte, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", repoDir)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	if env != nil {
		cmd.Env = env
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.Bytes(), nil
}
