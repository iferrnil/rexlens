// Package snapshot captures worktree git trees via a temporary GIT_INDEX_FILE
// (without touching the user's real staging area) and computes scoped diffs.
package snapshot

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Scope selects the comparison range for diff calculation.
type Scope string

// Supported diff scopes.
const (
	ScopeLastTurn    Scope = "last-turn"
	ScopeUncommitted Scope = "uncommitted"
	ScopeBranch      Scope = "branch"
	ScopeCommit      Scope = "commit"
	ScopeRange       Scope = "range"
	ScopeStdin       Scope = "stdin"
)

// FileKind distinguishes regular files from symlinks and submodules.
type FileKind string

// Supported changed-entry kinds.
const (
	KindFile      FileKind = "file"
	KindSymlink   FileKind = "symlink"
	KindSubmodule FileKind = "submodule"
)

// FileChange is the language-neutral JSON model for a single changed path.
type FileChange struct {
	Path      string   `json:"path"`
	OldPath   string   `json:"oldPath,omitempty"`
	Status    string   `json:"status"`
	Kind      FileKind `json:"kind"`
	OldKind   FileKind `json:"oldKind,omitempty"`
	Binary    bool     `json:"binary,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Additions int      `json:"additions"`
	Deletions int      `json:"deletions"`
	Hunks     []Hunk   `json:"hunks"`
}

// DiffSummary is the top-level JSON payload emitted by `rexlens diff`.
type DiffSummary struct {
	Scope          Scope        `json:"scope"`
	BaseRef        string       `json:"baseRef,omitempty"`
	HeadRef        string       `json:"headRef,omitempty"`
	Label          string       `json:"label,omitempty"`
	TotalFiles     int          `json:"totalFiles"`
	TotalAdditions int          `json:"totalAdditions"`
	TotalDeletions int          `json:"totalDeletions"`
	Truncated      bool         `json:"truncated,omitempty"`
	Files          []FileChange `json:"files"`
	AllFiles       []string     `json:"allFiles,omitempty"`
}

// TurnRecord stores a single agent turn's start and end worktree tree hashes.
type TurnRecord struct {
	Index     int       `json:"index"`
	Agent     string    `json:"agent,omitempty"`
	StartTree string    `json:"startTree"`
	EndTree   string    `json:"endTree,omitempty"`
	StartedAt time.Time `json:"startedAt"`
	EndedAt   time.Time `json:"endedAt,omitempty"`
}

// TurnHistory persists per-repository turn snapshots under <repo>/.git/rexlens/turns.json.
type TurnHistory struct {
	Turns []TurnRecord `json:"turns"`
}

// CommitInfo describes a single Git commit in Commit Tree mode.
type CommitInfo struct {
	Hash      string `json:"hash"`
	ShortHash string `json:"shortHash"`
	Subject   string `json:"subject"`
	Author    string `json:"author"`
	RelTime   string `json:"relTime"`
}

// ComputeDiff calculates structured file changes and hunks for the requested scope.
func ComputeDiff(ctx context.Context, repoDir string, scope Scope) (DiffSummary, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	switch scope {
	case ScopeLastTurn:
		hist, err := LoadTurnHistory(root)
		if err != nil {
			return DiffSummary{}, err
		}
		if len(hist.Turns) > 0 {
			return ComputeTurnDiff(ctx, root, len(hist.Turns)-1)
		}
		// Fallback to uncommitted when no turn snapshot exists yet.
		return ComputeDiff(ctx, root, ScopeUncommitted)
	case ScopeUncommitted:
		baseRef := resolveHeadOrEmpty(ctx, root)
		return diffWorktreeAgainstBase(ctx, root, ScopeUncommitted, baseRef, "")
	case ScopeBranch:
		return ComputeBranchDiff(ctx, root, "")
	default:
		return DiffSummary{}, fmt.Errorf("unsupported diff scope %q", scope)
	}
}

// ComputeBranchDiff computes the branch diff comparing the live worktree against either
// an explicit baseOverride ref (when non-empty) or the auto-detected default branch base.
func ComputeBranchDiff(ctx context.Context, repoDir, baseOverride string) (DiffSummary, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	trimmed := strings.TrimSpace(baseOverride)
	if trimmed == "" {
		baseRef, label := resolveBranchBase(ctx, root)
		return diffWorktreeAgainstBase(ctx, root, ScopeBranch, baseRef, label)
	}
	baseRef, label, err := resolveExplicitBranchBase(ctx, root, trimmed)
	if err != nil {
		return DiffSummary{}, err
	}
	return diffWorktreeAgainstBase(ctx, root, ScopeBranch, baseRef, label)
}

// ComputeRangeDiff computes a read-only structured diff for a Git range specification
// such as "A..B", "A...B", or a single base ref "A" (compared against HEAD).
func ComputeRangeDiff(ctx context.Context, repoDir, rangeSpec string) (DiffSummary, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	spec := strings.TrimSpace(rangeSpec)
	if spec == "" {
		return DiffSummary{}, errors.New("empty git diff range")
	}

	if left, right, ok := strings.Cut(spec, "..."); ok {
		leftRef := strings.TrimSpace(left)
		rightRef := strings.TrimSpace(right)
		if leftRef == "" {
			leftRef = "HEAD"
		}
		if rightRef == "" {
			rightRef = "HEAD"
		}
		if err := validateGitRef(leftRef); err != nil {
			return DiffSummary{}, err
		}
		if err := validateGitRef(rightRef); err != nil {
			return DiffSummary{}, err
		}
		if _, err := resolveCommitRef(ctx, root, leftRef); err != nil {
			return DiffSummary{}, err
		}
		resolvedRight, err := resolveCommitRef(ctx, root, rightRef)
		if err != nil {
			return DiffSummary{}, err
		}
		mbOut, err := runGit(ctx, root, nil, "merge-base", "--end-of-options", leftRef, rightRef)
		if err != nil {
			return DiffSummary{}, fmt.Errorf("resolving merge-base for %s...%s: %w", leftRef, rightRef, err)
		}
		baseRef := strings.TrimSpace(mbOut)
		if baseRef == "" {
			return DiffSummary{}, fmt.Errorf("empty merge-base for %s...%s", leftRef, rightRef)
		}
		return diffTrees(ctx, root, ScopeRange, baseRef, resolvedRight, leftRef+"..."+rightRef)
	}

	if left, right, ok := strings.Cut(spec, ".."); ok {
		leftRef := strings.TrimSpace(left)
		rightRef := strings.TrimSpace(right)
		if leftRef == "" {
			leftRef = "HEAD"
		}
		if rightRef == "" {
			rightRef = "HEAD"
		}
		resolvedLeft, err := resolveCommitRef(ctx, root, leftRef)
		if err != nil {
			return DiffSummary{}, err
		}
		resolvedRight, err := resolveCommitRef(ctx, root, rightRef)
		if err != nil {
			return DiffSummary{}, err
		}
		return diffTrees(ctx, root, ScopeRange, resolvedLeft, resolvedRight, leftRef+".."+rightRef)
	}

	resolvedBase, err := resolveCommitRef(ctx, root, spec)
	if err != nil {
		return DiffSummary{}, err
	}
	resolvedHead, err := resolveCommitRef(ctx, root, "HEAD")
	if err != nil {
		return DiffSummary{}, err
	}
	return diffTrees(ctx, root, ScopeRange, resolvedBase, resolvedHead, spec+"..HEAD")
}

// ParseDiffStream parses a unified diff stream (e.g. from stdin or `gh pr diff`)
// into a standalone ScopeStdin DiffSummary without requiring a Git repository.
func ParseDiffStream(r io.Reader, label string) (DiffSummary, error) {
	if r == nil {
		return DiffSummary{}, errors.New("nil diff stream")
	}
	files, truncated, err := parseUnifiedDiffReaderWithLimits(r, defaultDiffLimits)
	if err != nil {
		return DiffSummary{}, fmt.Errorf("parsing unified diff stream: %w", err)
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})
	totalAdd, totalDel := 0, 0
	for _, f := range files {
		totalAdd += f.Additions
		totalDel += f.Deletions
	}
	lbl := strings.TrimSpace(label)
	if lbl == "" {
		lbl = "stdin"
	}
	return DiffSummary{
		Scope:          ScopeStdin,
		Label:          lbl,
		TotalFiles:     len(files),
		TotalAdditions: totalAdd,
		TotalDeletions: totalDel,
		Truncated:      truncated,
		Files:          files,
	}, nil
}

// ListCommits returns up to limit recent commits from the repository's Git history.
func ListCommits(ctx context.Context, repoDir string, limit int) ([]CommitInfo, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	if limit <= 0 {
		limit = 30
	}

	out, err := runGit(
		ctx,
		root,
		nil,
		"log",
		fmt.Sprintf("-n%d", limit),
		"--format=%H%x1f%h%x1f%s%x1f%an%x1f%ar",
	)
	if err != nil {
		return []CommitInfo{}, nil
	}

	commits := []CommitInfo{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) < 5 {
			continue
		}
		commits = append(commits, CommitInfo{
			Hash:      parts[0],
			ShortHash: parts[1],
			Subject:   parts[2],
			Author:    parts[3],
			RelTime:   parts[4],
		})
	}
	return commits, nil
}

// ComputeCommitDiff computes the structured diff introduced by a single Git commit.
func ComputeCommitDiff(ctx context.Context, repoDir string, commitHash string) (DiffSummary, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	if commitHash == "" {
		return DiffSummary{Scope: ScopeCommit, Files: []FileChange{}, AllFiles: listRepoFiles(ctx, root)}, nil
	}
	if err := validateGitRef(commitHash); err != nil {
		return DiffSummary{}, err
	}

	parentRef := emptyTreeHash
	if out, err := runGit(ctx, root, nil, "rev-parse", "--verify", "--end-of-options", commitHash+"^"); err == nil {
		if p := strings.TrimSpace(out); p != "" {
			parentRef = p
		}
	}

	short := commitHash
	if len(short) > 7 {
		short = short[:7]
	}
	return diffTrees(ctx, root, ScopeCommit, parentRef, commitHash, short)
}

func diffWorktreeAgainstBase(ctx context.Context, root string, scope Scope, baseRef, label string) (DiffSummary, error) {
	return diffWorktreeAgainstBaseWithLimits(ctx, root, scope, baseRef, label, defaultDiffLimits)
}

func diffWorktreeAgainstBaseWithLimits(ctx context.Context, root string, scope Scope, baseRef, label string, limits diffLimits) (DiffSummary, error) {
	if err := validateGitRef(baseRef); err != nil {
		return DiffSummary{}, err
	}
	files, summaryTruncated, err := streamGitDiffWithLimits(
		ctx,
		root,
		limits,
		"-c", "core.quotepath=false",
		"diff",
		"--unified=3",
		"--no-color",
		"--no-ext-diff",
		"--no-textconv",
		"--src-prefix=a/",
		"--dst-prefix=b/",
		"--find-renames",
		"--end-of-options",
		baseRef,
		"--",
	)
	if err != nil {
		return DiffSummary{}, fmt.Errorf("running git diff: %w", err)
	}
	allFiles, untracked := listRepoFilesAndUntracked(ctx, root)
	untrackedSet := make(map[string]bool, len(untracked))
	for _, u := range untracked {
		untrackedSet[u] = true
	}

	reconciled := make([]FileChange, len(files))
	keep := make([]bool, len(files))
	pending := make([]int, 0)
	seen := make(map[string]bool, len(files))
	for i, f := range files {
		seen[f.Path] = true
		// When diffing a tree snapshot against the live worktree, git diff reports a file that
		// existed in baseRef but is untracked in the real index as Status "D" even though it still
		// exists on disk. Reconcile those paths against baseRef blob vs live file content.
		if f.Status == "D" && untrackedSet[f.Path] {
			pending = append(pending, i)
			continue
		}
		reconciled[i] = f
		keep[i] = true
	}
	if len(pending) == 1 {
		idx := pending[0]
		if merged, changed := diffBaseBlobVsWorktreeFile(ctx, root, baseRef, files[idx].Path); changed {
			reconciled[idx] = merged
			keep[idx] = true
		}
	} else if len(pending) > 1 {
		workers := min(len(pending), min(8, max(2, runtime.GOMAXPROCS(0))))
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for _, idx := range pending {
			wg.Add(1)
			sem <- struct{}{}
			go func(fileIdx int) {
				defer wg.Done()
				defer func() { <-sem }()
				if merged, changed := diffBaseBlobVsWorktreeFile(ctx, root, baseRef, files[fileIdx].Path); changed {
					reconciled[fileIdx] = merged
					keep[fileIdx] = true
				}
			}(idx)
		}
		wg.Wait()
	}

	compact := make([]FileChange, 0, len(files))
	for i := range reconciled {
		if keep[i] {
			compact = append(compact, reconciled[i])
		}
	}
	files = compact

	untrackedRead := 0
	for _, relPath := range untracked {
		if seen[relPath] {
			continue
		}
		if limits.maxFiles > 0 && len(files) >= limits.maxFiles {
			summaryTruncated = true
			break
		}
		if limits.maxUntracked > 0 && untrackedRead >= limits.maxUntracked {
			files = append(files, FileChange{
				Path:      relPath,
				Status:    "A",
				Kind:      KindFile,
				Truncated: true,
				Hunks:     []Hunk{},
			})
			seen[relPath] = true
			summaryTruncated = true
			continue
		}
		if fc, ok := buildUntrackedFileChange(root, relPath); ok {
			files = append(files, fc)
			seen[relPath] = true
		}
		untrackedRead++
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})

	totalAdd := 0
	totalDel := 0
	for _, f := range files {
		totalAdd += f.Additions
		totalDel += f.Deletions
	}

	return DiffSummary{
		Scope:          scope,
		BaseRef:        baseRef,
		HeadRef:        "WORKTREE",
		Label:          label,
		TotalFiles:     len(files),
		TotalAdditions: totalAdd,
		TotalDeletions: totalDel,
		Truncated:      summaryTruncated,
		Files:          files,
		AllFiles:       allFiles,
	}, nil
}

func diffBaseBlobVsWorktreeFile(ctx context.Context, root, baseRef, relPath string) (FileChange, bool) {
	baseData, baseTrunc, baseErr := runGitBytesLimited(ctx, root, nil, maxFileBytes, "cat-file", "blob", "--end-of-options", baseRef+":"+filepath.ToSlash(relPath))
	if baseErr != nil {
		return buildUntrackedFileChange(root, relPath)
	}
	if baseTrunc {
		return FileChange{
			Path:      relPath,
			Status:    "M",
			Kind:      KindFile,
			Truncated: true,
			Hunks:     []Hunk{},
		}, true
	}

	if fullPath, safeErr := ResolveSafeRepoPath(root, relPath, false); safeErr == nil {
		if info, lstatErr := os.Lstat(fullPath); lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			target, readErr := os.Readlink(fullPath)
			if readErr != nil || string(baseData) == target {
				return FileChange{}, false
			}
			return FileChange{
				Path:   relPath,
				Status: "M",
				Kind:   KindSymlink,
				Hunks: []Hunk{{
					Header: "@@ -1 +1 @@",
					Lines: []DiffLine{
						{Kind: LineDel, OldLine: 1, Text: string(baseData)},
						{Kind: LineAdd, NewLine: 1, Text: target},
					},
				}},
				Additions: 1,
				Deletions: 1,
			}, true
		}
	}

	liveData, truncated, liveErr := ReadRepoFileLimited(root, relPath, maxFileBytes)
	if liveErr != nil {
		return FileChange{}, false
	}
	if truncated {
		return FileChange{
			Path:      relPath,
			Status:    "M",
			Kind:      KindFile,
			Truncated: true,
			Hunks:     []Hunk{},
		}, true
	}
	if bytes.Equal(baseData, liveData) {
		return FileChange{}, false
	}
	if isBinaryBytes(baseData) || isBinaryBytes(liveData) {
		return FileChange{
			Path:   relPath,
			Status: "M",
			Kind:   KindFile,
			Binary: true,
			Hunks:  []Hunk{},
		}, true
	}

	tmpDir, err := os.MkdirTemp("", "rexlens-nodiff-*")
	if err != nil {
		return buildUntrackedFileChange(root, relPath)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	oldPath := filepath.Join(tmpDir, "old")
	newPath := filepath.Join(tmpDir, "new")
	if err := os.WriteFile(oldPath, baseData, 0o600); err != nil {
		return buildUntrackedFileChange(root, relPath)
	}
	if err := os.WriteFile(newPath, liveData, 0o600); err != nil {
		return buildUntrackedFileChange(root, relPath)
	}

	cmd := exec.CommandContext(ctx, "git", "diff", "--no-index", "--unified=3", "--no-color", "--no-ext-diff", "--no-textconv", "--", oldPath, newPath)
	cmd.Env = gitCommandEnv(nil)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	// git diff --no-index exits 1 when differences exist, 0 when equal.
	_ = cmd.Run()

	parsed := ParseUnifiedDiff(stdout.String())
	if len(parsed) == 0 {
		return FileChange{}, false
	}
	fc := parsed[0]
	fc.Path = relPath
	fc.OldPath = ""
	fc.Status = "M"
	fc.Kind = KindFile
	return fc, true
}

func buildUntrackedFileChange(root, relPath string) (FileChange, bool) {
	fullPath := filepath.Join(root, filepath.FromSlash(relPath))
	info, err := os.Lstat(fullPath)
	if err != nil {
		return FileChange{}, false
	}

	if info.Mode()&os.ModeSymlink != 0 {
		target, linkErr := os.Readlink(fullPath)
		if linkErr != nil {
			return FileChange{}, false
		}
		return FileChange{
			Path:      relPath,
			Status:    "A",
			Kind:      KindSymlink,
			Additions: 1,
			Hunks: []Hunk{{
				Header:   "@@ -0,0 +1,1 @@",
				OldStart: 0,
				OldCount: 0,
				NewStart: 1,
				NewCount: 1,
				Lines: []DiffLine{{
					Kind:    LineAdd,
					NewLine: 1,
					Text:    target,
				}},
			}},
		}, true
	}

	if info.IsDir() {
		if _, gitErr := os.Stat(filepath.Join(fullPath, ".git")); gitErr == nil {
			return FileChange{
				Path:   relPath,
				Status: "A",
				Kind:   KindSubmodule,
				Hunks:  []Hunk{},
			}, true
		}
		return FileChange{}, false
	}

	if !info.Mode().IsRegular() {
		return FileChange{}, false
	}
	data, truncated, err := ReadRepoFileLimited(root, relPath, maxFileBytes)
	if err != nil {
		return FileChange{}, false
	}
	if truncated {
		return FileChange{
			Path:      relPath,
			Status:    "A",
			Kind:      KindFile,
			Truncated: true,
			Hunks:     []Hunk{},
		}, true
	}
	if isBinaryBytes(data) {
		return FileChange{
			Path:   relPath,
			Status: "A",
			Kind:   KindFile,
			Binary: true,
			Hunks:  []Hunk{},
		}, true
	}
	if len(data) == 0 {
		return FileChange{
			Path:   relPath,
			Status: "A",
			Kind:   KindFile,
			Hunks:  []Hunk{},
		}, true
	}

	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	rawLines := strings.Split(text, "\n")
	if len(rawLines) > maxFileLines {
		return FileChange{
			Path:      relPath,
			Status:    "A",
			Kind:      KindFile,
			Truncated: true,
			Hunks:     []Hunk{},
		}, true
	}

	diffLines := make([]DiffLine, len(rawLines))
	for i, line := range rawLines {
		diffLines[i] = DiffLine{
			Kind:    LineAdd,
			NewLine: i + 1,
			Text:    line,
		}
	}

	return FileChange{
		Path:      relPath,
		Status:    "A",
		Kind:      KindFile,
		Additions: len(diffLines),
		Hunks: []Hunk{{
			Header:   fmt.Sprintf("@@ -0,0 +1,%d @@", len(diffLines)),
			OldStart: 0,
			OldCount: 0,
			NewStart: 1,
			NewCount: len(diffLines),
			Lines:    diffLines,
		}},
	}, true
}

func diffTrees(ctx context.Context, root string, scope Scope, baseRef, headRef, label string) (DiffSummary, error) {
	if err := validateGitRef(baseRef); err != nil {
		return DiffSummary{}, err
	}
	if err := validateGitRef(headRef); err != nil {
		return DiffSummary{}, err
	}
	files, summaryTruncated, err := streamGitDiffWithLimits(
		ctx,
		root,
		defaultDiffLimits,
		"-c", "core.quotepath=false",
		"diff",
		"--unified=3",
		"--no-color",
		"--no-ext-diff",
		"--no-textconv",
		"--src-prefix=a/",
		"--dst-prefix=b/",
		"--find-renames",
		"--end-of-options",
		baseRef,
		headRef,
		"--",
	)
	if err != nil {
		return DiffSummary{}, fmt.Errorf("running git diff: %w", err)
	}

	totalAdd := 0
	totalDel := 0
	for _, f := range files {
		totalAdd += f.Additions
		totalDel += f.Deletions
	}

	return DiffSummary{
		Scope:          scope,
		BaseRef:        baseRef,
		HeadRef:        headRef,
		Label:          label,
		TotalFiles:     len(files),
		TotalAdditions: totalAdd,
		TotalDeletions: totalDel,
		Truncated:      summaryTruncated,
		Files:          files,
		AllFiles:       listRepoFiles(ctx, root),
	}, nil
}

func streamGitDiffWithLimits(ctx context.Context, root string, limits diffLimits, args ...string) ([]FileChange, bool, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", root)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = gitCommandEnv(nil)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}

	files, truncated, parseErr := parseUnifiedDiffReaderWithLimits(stdout, limits)
	_ = stdout.Close()
	waitErr := cmd.Wait()
	if parseErr != nil {
		return nil, false, parseErr
	}
	if waitErr != nil {
		return nil, false, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), waitErr)
	}
	return files, truncated, nil
}

// listRepoFilesAndUntracked returns tracked+untracked repository paths (capped at 10,000)
// and all untracked non-ignored paths in a single `git ls-files -z -t` invocation.
func listRepoFilesAndUntracked(ctx context.Context, repoDir string) ([]string, []string) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, "git", "-C", repoDir, "ls-files", "-z", "-t", "--cached", "--others", "--exclude-standard")
	cmd.Env = gitCommandEnv(nil)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return []string{}, nil
	}
	if err := cmd.Start(); err != nil {
		return []string{}, nil
	}

	const maxAllFiles = 10000
	result := make([]string, 0, 256)
	untracked := make([]string, 0, 32)
	reader := bufio.NewReaderSize(stdout, 32*1024)
	for {
		entry, readErr := reader.ReadBytes(0)
		entry = bytes.TrimSuffix(entry, []byte{0})
		if len(entry) >= 3 && entry[1] == ' ' {
			tag := entry[0]
			rel := filepath.ToSlash(string(entry[2:]))
			if len(result) < maxAllFiles {
				result = append(result, rel)
			}
			if tag == '?' {
				untracked = append(untracked, rel)
			}
		}
		if readErr != nil {
			break
		}
	}
	_ = stdout.Close()
	if waitErr := cmd.Wait(); waitErr != nil {
		return []string{}, nil
	}
	return result, untracked
}

// listRepoFiles returns tracked and non-ignored untracked repository paths (capped at 10,000).
func listRepoFiles(ctx context.Context, repoDir string) []string {
	all, _ := listRepoFilesAndUntracked(ctx, repoDir)
	return all
}

func finalizePreviewBytes(data []byte, truncated bool) ([]string, bool, bool) {
	if truncated {
		return nil, false, true
	}
	if isBinaryBytes(data) {
		return nil, true, false
	}
	if isTruncatedLines(data) {
		return nil, false, true
	}
	return decodePreviewText(data), false, false
}

// ReadFilePreview reads a working-tree file for syntax-highlighted preview in the TUI.
func ReadFilePreview(repoDir, relPath string) ([]string, bool, bool, error) {
	data, truncated, err := ReadRepoFileLimited(repoDir, relPath, maxFileBytes)
	if err != nil {
		return nil, false, false, err
	}
	lines, isBin, isTrunc := finalizePreviewBytes(data, truncated)
	return lines, isBin, isTrunc, nil
}

// ReadCommitFilePreview reads a file's exact content at a given Git commit/tree ref
// so Commit Tree full-file context never drifts against the live working tree.
func ReadCommitFilePreview(ctx context.Context, repoDir, ref, relPath string) ([]string, bool, bool, error) {
	if ref == "" || relPath == "" {
		return nil, false, false, errors.New("missing commit ref or path")
	}
	if err := validateGitRef(ref); err != nil {
		return nil, false, false, err
	}
	if _, err := ValidateRelPath(relPath); err != nil {
		return nil, false, false, err
	}

	spec := ref + ":" + filepath.ToSlash(relPath)
	data, truncated, err := runGitBytesLimited(ctx, repoDir, nil, maxFileBytes, "cat-file", "blob", "--end-of-options", spec)
	if err != nil {
		return nil, false, false, fmt.Errorf("reading %q at %s: %w", relPath, ref, err)
	}
	lines, isBin, isTrunc := finalizePreviewBytes(data, truncated)
	return lines, isBin, isTrunc, nil
}

func isBinaryBytes(data []byte) bool {
	probe := data
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	return bytes.IndexByte(probe, 0) >= 0
}

func isTruncatedLines(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	trimmed := bytes.TrimSuffix(data, []byte{'\n'})
	return bytes.Count(trimmed, []byte{'\n'})+1 > maxFileLines
}

func decodePreviewText(data []byte) []string {
	if len(data) == 0 {
		return []string{}
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
