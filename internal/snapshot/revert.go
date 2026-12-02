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

	"github.com/lang/rexlens/internal/fsatomic"
)

// RevertHunk applies the reverse patch of a single hunk to the working tree file
// and writes the resulting content atomically through fsatomic.WriteFile.
func RevertHunk(ctx context.Context, repoDir string, file FileChange, hunkIdx int) error {
	if file.Kind == KindSymlink || file.Kind == KindSubmodule || file.Status == "T" || (file.OldKind != "" && file.OldKind != file.Kind) {
		return errors.New("cannot revert individual hunk on symlink, submodule, or typechange; revert entire file instead")
	}
	if file.Status == "A" {
		return errors.New("cannot revert individual hunk on newly added file; revert entire file instead")
	}
	if file.Status == "D" {
		return errors.New("cannot revert individual hunk on deleted file; revert entire file instead")
	}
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

	patch := buildSingleHunkPatch(file, file.Hunks[hunkIdx])

	// Always normalize CRLF to LF before git apply --reverse so mixed CRLF/LF files
	// match the LF-normalized parsed diff, then restore exact original line endings
	// on untouched lines outside the reverted hunk.
	workContent := bytes.ReplaceAll(original, []byte("\r\n"), []byte("\n"))
	patched, err := applyReversePatchInTemp(ctx, file.Path, workContent, patch)
	if err != nil {
		return fmt.Errorf("reverting hunk %d of %q: %w", hunkIdx, file.Path, err)
	}
	patched = restoreLineEndings(original, patched, file.Hunks[hunkIdx])

	if err := fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:         targetPath,
		ExpectedHash: expectedHash,
		Content:      patched,
	}); err != nil {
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

func splitLineEndings(data []byte) [][]byte {
	if len(data) == 0 {
		return nil
	}
	var endings [][]byte
	start := 0
	for i := 0; i < len(data); i++ {
		if data[i] == '\n' {
			if i > start && data[i-1] == '\r' {
				endings = append(endings, []byte("\r\n"))
			} else {
				endings = append(endings, []byte("\n"))
			}
			start = i + 1
		}
	}
	if start < len(data) {
		endings = append(endings, nil)
	}
	return endings
}

// restoreLineEndings preserves the exact original CRLF/LF ending of every untouched line
// before and after hunk, while using the file's dominant ending for reverted lines inside hunk.
func restoreLineEndings(original, patchedLF []byte, hunk Hunk) []byte {
	if !bytes.Contains(original, []byte("\r\n")) {
		return patchedLF
	}
	origEndings := splitLineEndings(original)
	patchedLines := bytes.SplitAfter(patchedLF, []byte("\n"))
	if len(patchedLines) > 0 && len(patchedLines[len(patchedLines)-1]) == 0 {
		patchedLines = patchedLines[:len(patchedLines)-1]
	}

	prefixCount := max(0, hunk.NewStart-1)
	if prefixCount > len(origEndings) {
		prefixCount = len(origEndings)
	}
	if prefixCount > len(patchedLines) {
		prefixCount = len(patchedLines)
	}

	hunkOrigEnd := min(len(origEndings), prefixCount+max(0, hunk.NewCount))
	suffixCount := len(origEndings) - hunkOrigEnd
	if suffixCount > len(patchedLines)-prefixCount {
		suffixCount = max(0, len(patchedLines)-prefixCount)
	}

	defaultCRLF := isPredominantlyCRLF(original)
	var out bytes.Buffer
	out.Grow(len(patchedLF) + len(patchedLines))
	for i, line := range patchedLines {
		hasLF := bytes.HasSuffix(line, []byte("\n"))
		body := bytes.TrimSuffix(line, []byte("\n"))
		out.Write(body)
		if !hasLF {
			continue
		}
		switch {
		case i < prefixCount:
			if bytes.Equal(origEndings[i], []byte("\r\n")) {
				out.WriteString("\r\n")
			} else {
				out.WriteByte('\n')
			}
		case i >= len(patchedLines)-suffixCount:
			origIdx := len(origEndings) - (len(patchedLines) - i)
			if origIdx >= 0 && origIdx < len(origEndings) && bytes.Equal(origEndings[origIdx], []byte("\r\n")) {
				out.WriteString("\r\n")
			} else {
				out.WriteByte('\n')
			}
		default:
			if defaultCRLF {
				out.WriteString("\r\n")
			} else {
				out.WriteByte('\n')
			}
		}
	}
	return out.Bytes()
}

// RevertFile restores a file to its BaseRef state via fsatomic.WriteFile,
// or removes it if it was newly added relative to BaseRef.
func RevertFile(ctx context.Context, repoDir, baseRef string, file FileChange) error {
	if file.Kind == KindSubmodule {
		return fmt.Errorf("cannot revert submodule %q automatically", file.Path)
	}

	targetPath, err := ResolveSafeRepoPath(repoDir, file.Path, false)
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
		oldTarget, oldErr := ResolveSafeRepoPath(repoDir, file.OldPath, false)
		if oldErr != nil {
			return fmt.Errorf("resolving %q for rename revert: %w", file.OldPath, oldErr)
		}
		restorePath = oldTarget
	}

	srcLocal, err := ValidateRelPath(srcPath)
	if err != nil {
		return fmt.Errorf("validating %q for file revert: %w", srcPath, err)
	}
	srcSlash := filepath.ToSlash(srcLocal)

	baseMode := ""
	if modeOut, modeErr := runGitBytes(ctx, repoDir, nil, "ls-tree", "--end-of-options", baseRef, "--", srcSlash); modeErr == nil {
		fields := strings.Fields(string(modeOut))
		if len(fields) > 0 {
			baseMode = fields[0]
		}
	}
	if baseMode == "160000" {
		return fmt.Errorf("cannot revert submodule %q automatically", srcPath)
	}

	content, err := runGitBytes(ctx, repoDir, nil, "cat-file", "blob", "--end-of-options", baseRef+":"+srcSlash)
	if err != nil {
		return fmt.Errorf("reading base content of %q at %s: %w", srcPath, baseRef, err)
	}

	if err := os.MkdirAll(filepath.Dir(restorePath), 0o755); err != nil {
		return fmt.Errorf("creating parent directory for %q: %w", srcPath, err)
	}

	isRename := file.Status == "R" && file.OldPath != "" && restorePath != targetPath
	sameTarget := false
	if isRename {
		if rInfo, rErr := os.Lstat(restorePath); rErr == nil {
			if tInfo, tErr := os.Lstat(targetPath); tErr == nil && os.SameFile(rInfo, tInfo) {
				sameTarget = true
				// Case-only rename on a case-insensitive filesystem (e.g. macOS APFS):
				// rename in place first to restore original filename casing and avoid deleting
				// the restored file in the post-write cleanup step.
				if renErr := os.Rename(targetPath, restorePath); renErr != nil {
					return fmt.Errorf("restoring rename casing %q -> %q: %w", file.Path, srcPath, renErr)
				}
			}
		}
	}

	baseIsSymlink := baseMode == "120000" || (baseMode == "" && (file.OldKind == KindSymlink || (file.OldKind == "" && file.Kind == KindSymlink)))
	if baseIsSymlink {
		if err := atomicWriteSymlink(restorePath, string(content)); err != nil {
			return fmt.Errorf("restoring symlink %q: %w", srcPath, err)
		}
	} else {
		if info, lerr := os.Lstat(restorePath); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			if rmErr := os.Remove(restorePath); rmErr != nil {
				return fmt.Errorf("removing symlink %q before restoring regular file: %w", srcPath, rmErr)
			}
		}
		if err := fsatomic.WriteFile(fsatomic.WriteRequest{
			Path:    restorePath,
			Content: content,
		}); err != nil {
			return fmt.Errorf("restoring %q: %w", srcPath, err)
		}
		if mode, ok := map[string]os.FileMode{"100755": 0o755, "100644": 0o644}[baseMode]; ok {
			if chmodErr := os.Chmod(restorePath, mode); chmodErr != nil {
				return fmt.Errorf("restoring permission %04o on %q: %w", mode, srcPath, chmodErr)
			}
		}
	}

	if isRename && !sameTarget {
		if err := os.Remove(targetPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing renamed destination %q: %w", file.Path, err)
		}
	}

	return nil
}

func atomicWriteSymlink(targetPath, linkTarget string) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".rexlens-sym-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := os.Symlink(linkTarget, tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func buildSingleHunkPatch(file FileChange, hunk Hunk) string {
	patchPath := filepath.ToSlash(file.Path)
	aPath := formatPatchSidePath("a/", patchPath)
	bPath := formatPatchSidePath("b/", patchPath)

	var sb strings.Builder
	fmt.Fprintf(&sb, "diff --git %s %s\n--- %s\n+++ %s\n%s\n", aPath, bPath, aPath, bPath, hunk.Header)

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

	return sb.String()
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
	local := filepath.Clean(filepath.FromSlash(relPath))
	tmpDir, err := os.MkdirTemp("", "rexlens-revert-*")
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
