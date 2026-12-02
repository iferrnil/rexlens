// Package snapshot captures worktree git trees via a temporary GIT_INDEX_FILE
// (without touching the user's real staging area) and computes scoped diffs.
package snapshot

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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

// ChangesFilter selects a read-only sub-view of 1:Changes (ScopeUncommitted).
type ChangesFilter string

// Supported 1:Changes sub-filter modes.
const (
	ChangesAll      ChangesFilter = "all"
	ChangesStaged   ChangesFilter = "staged"
	ChangesUnstaged ChangesFilter = "unstaged"
)

// NormalizeChangesFilter maps empty or unknown filters to ChangesAll.
func NormalizeChangesFilter(f ChangesFilter) ChangesFilter {
	switch f {
	case ChangesStaged, ChangesUnstaged:
		return f
	default:
		return ChangesAll
	}
}

// NextChangesFilter cycles 1:Changes sub-filters: all -> staged -> unstaged -> all.
func NextChangesFilter(f ChangesFilter) ChangesFilter {
	switch NormalizeChangesFilter(f) {
	case ChangesAll:
		return ChangesStaged
	case ChangesStaged:
		return ChangesUnstaged
	default:
		return ChangesAll
	}
}

// ParseChangesFilter parses a 1:Changes sub-filter name, case-insensitively.
func ParseChangesFilter(raw string) (ChangesFilter, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(ChangesAll):
		return ChangesAll, true
	case string(ChangesStaged):
		return ChangesStaged, true
	case string(ChangesUnstaged):
		return ChangesUnstaged, true
	default:
		return "", false
	}
}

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
	Branch         string       `json:"branch,omitempty"`
	BaseName       string       `json:"baseName,omitempty"`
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
}

var baseDiffArgs = []string{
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
}

func buildDiffSummary(scope Scope, baseRef, headRef, label string, files []FileChange, truncated bool, allFiles []string) DiffSummary {
	totalAdd, totalDel := 0, 0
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
		Truncated:      truncated,
		Files:          files,
		AllFiles:       allFiles,
	}
}

// ComputeDiff calculates structured file changes and hunks for the requested scope.
func ComputeDiff(ctx context.Context, repoDir string, scope Scope) (DiffSummary, error) {
	rc := resolveRepoContext(ctx, repoDir)
	switch scope {
	case ScopeLastTurn:
		hist, err := loadTurnHistoryFrom(rc.stateDir)
		if err != nil {
			return DiffSummary{}, err
		}
		return computeTurnDiff(ctx, rc.root, hist, len(hist.Turns)-1)
	case ScopeUncommitted:
		return ComputeUncommittedDiff(ctx, rc.root, ChangesAll)
	case ScopeBranch:
		return computeBranchDiff(ctx, rc.root, "")
	default:
		return DiffSummary{}, fmt.Errorf("unsupported diff scope %q", scope)
	}
}

// ComputeUncommittedDiff computes 1:Changes for all, staged-only (HEAD->INDEX), or
// unstaged-only (INDEX->WORKTREE + untracked) changes without touching .git/index.
func ComputeUncommittedDiff(ctx context.Context, repoDir string, filter ChangesFilter) (DiffSummary, error) {
	rc := resolveRepoContext(ctx, repoDir)
	switch NormalizeChangesFilter(filter) {
	case ChangesStaged:
		baseRef := resolveHeadOrEmpty(ctx, rc.root)
		// --cached must precede --end-of-options so Git interprets it as a diff option.
		args := append(slices.Clone(baseDiffArgs[:len(baseDiffArgs)-1]), "--cached", "--end-of-options", baseRef, "--")
		files, summaryTruncated, err := streamGitDiffWithLimits(ctx, rc.root, defaultDiffLimits, args...)
		if err != nil {
			return DiffSummary{}, fmt.Errorf("running staged git diff: %w", err)
		}
		slices.SortFunc(files, func(a, b FileChange) int {
			return cmp.Compare(a.Path, b.Path)
		})
		return buildDiffSummary(ScopeUncommitted, baseRef, "INDEX", string(ChangesStaged), files, summaryTruncated, listCachedRepoFiles(ctx, rc.root)), nil
	case ChangesUnstaged:
		args := append(slices.Clone(baseDiffArgs), "--")
		files, summaryTruncated, err := streamGitDiffWithLimits(ctx, rc.root, defaultDiffLimits, args...)
		if err != nil {
			return DiffSummary{}, fmt.Errorf("running unstaged git diff: %w", err)
		}
		seen := make(map[string]bool, len(files))
		for _, f := range files {
			seen[f.Path] = true
		}
		untrackedLimit := max(defaultDiffLimits.maxFiles, defaultDiffLimits.maxUntracked)
		if untrackedLimit > 0 {
			untrackedLimit++
		}
		allFiles, untracked := listRepoFilesAndUntracked(ctx, rc.root, nil, untrackedLimit)
		var untrackedTruncated bool
		files, untrackedTruncated = appendUntrackedFiles(rc.root, files, seen, untracked, defaultDiffLimits)
		summaryTruncated = summaryTruncated || untrackedTruncated
		slices.SortFunc(files, func(a, b FileChange) int {
			return cmp.Compare(a.Path, b.Path)
		})
		return buildDiffSummary(ScopeUncommitted, "INDEX", "WORKTREE", string(ChangesUnstaged), files, summaryTruncated, allFiles), nil
	default:
		baseRef := resolveHeadOrEmpty(ctx, rc.root)
		return diffWorktreeAgainstBase(ctx, rc.root, ScopeUncommitted, baseRef, "")
	}
}

// ComputeBranchDiff computes the branch diff comparing the live worktree against either
// an explicit baseOverride ref (when non-empty) or the auto-detected default branch base.
func ComputeBranchDiff(ctx context.Context, repoDir, baseOverride string) (DiffSummary, error) {
	return computeBranchDiff(ctx, ResolveRepoRoot(ctx, repoDir), baseOverride)
}

func computeBranchDiff(ctx context.Context, root, baseOverride string) (DiffSummary, error) {
	trimmed := strings.TrimSpace(baseOverride)
	var baseRef, baseName, curBranch, label string
	if trimmed == "" {
		baseRef, baseName, curBranch, label = resolveBranchBase(ctx, root)
	} else {
		var err error
		baseRef, baseName, curBranch, label, err = resolveExplicitBranchBase(ctx, root, trimmed)
		if err != nil {
			return DiffSummary{}, err
		}
	}
	summary, err := diffWorktreeAgainstBase(ctx, root, ScopeBranch, baseRef, label)
	if err != nil {
		return DiffSummary{}, err
	}
	summary.Branch = curBranch
	summary.BaseName = baseName
	return summary, nil
}

// ComputeRangeDiff computes a read-only structured diff for a Git range specification
// such as "A..B", "A...B", or a single base ref "A" (compared against HEAD).
func ComputeRangeDiff(ctx context.Context, repoDir, rangeSpec string) (DiffSummary, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	spec := strings.TrimSpace(rangeSpec)
	if spec == "" {
		return DiffSummary{}, errors.New("empty git diff range")
	}
	defaultRef := func(s string) string { return cmp.Or(strings.TrimSpace(s), "HEAD") }

	var leftRef, rightRef, sep string
	if left, right, ok := strings.Cut(spec, "..."); ok {
		leftRef, rightRef, sep = defaultRef(left), defaultRef(right), "..."
	} else if left, right, ok := strings.Cut(spec, ".."); ok {
		leftRef, rightRef, sep = defaultRef(left), defaultRef(right), ".."
	} else {
		leftRef, rightRef, sep = spec, "HEAD", ".."
	}

	resolvedLeft, err := resolveCommitRef(ctx, root, leftRef)
	if err != nil {
		return DiffSummary{}, err
	}
	resolvedRight, err := resolveCommitRef(ctx, root, rightRef)
	if err != nil {
		return DiffSummary{}, err
	}
	baseRef := resolvedLeft
	if sep == "..." {
		mbOut, err := runGit(ctx, root, nil, "merge-base", "--end-of-options", leftRef, rightRef)
		if err != nil {
			return DiffSummary{}, fmt.Errorf("resolving merge-base for %s...%s: %w", leftRef, rightRef, err)
		}
		baseRef = strings.TrimSpace(mbOut)
		if baseRef == "" {
			return DiffSummary{}, fmt.Errorf("empty merge-base for %s...%s", leftRef, rightRef)
		}
	}
	return diffTrees(ctx, root, ScopeRange, baseRef, resolvedRight, leftRef+sep+rightRef)
}

// ParseDiffStream parses a unified diff stream (e.g. from stdin or `gh pr diff`)
// into a standalone ScopeStdin DiffSummary without requiring a Git repository.
func ParseDiffStream(r io.Reader, label string) (DiffSummary, error) {
	if r == nil {
		return DiffSummary{}, errors.New("nil diff stream")
	}
	files, truncated, _, err := parseUnifiedDiffReaderWithLimits(r, defaultDiffLimits)
	if err != nil {
		return DiffSummary{}, fmt.Errorf("parsing unified diff stream: %w", err)
	}
	slices.SortFunc(files, func(a, b FileChange) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return buildDiffSummary(ScopeStdin, "", "", cmp.Or(strings.TrimSpace(label), "stdin"), files, truncated, nil), nil
}

// ListCommits returns up to limit recent commits from the repository's Git history.
func ListCommits(ctx context.Context, repoDir string, limit int) []CommitInfo {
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
		"--format=%H%x1f%h%x1f%s",
	)
	if err != nil {
		return []CommitInfo{}
	}

	commits := []CommitInfo{}
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x1f")
		if len(parts) < 3 {
			continue
		}
		commits = append(commits, CommitInfo{
			Hash:      parts[0],
			ShortHash: parts[1],
			Subject:   parts[2],
		})
	}
	return commits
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
	args := append(slices.Clone(baseDiffArgs), baseRef, "--")
	files, summaryTruncated, err := streamGitDiffWithLimits(ctx, root, limits, args...)
	if err != nil {
		return DiffSummary{}, fmt.Errorf("running git diff: %w", err)
	}
	deletedPaths := make(map[string]bool)
	for _, f := range files {
		if f.Status == "D" {
			deletedPaths[f.Path] = true
		}
	}
	untrackedLimit := max(limits.maxFiles, limits.maxUntracked)
	if untrackedLimit > 0 {
		untrackedLimit++
	}
	allFiles, untracked := listRepoFilesAndUntracked(ctx, root, deletedPaths, untrackedLimit)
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
	reconcile := func(idx int) {
		if merged, changed := diffBaseBlobVsWorktreeFile(ctx, root, baseRef, files[idx].Path); changed {
			reconciled[idx] = merged
			keep[idx] = true
		}
	}
	if len(pending) == 1 {
		reconcile(pending[0])
	} else if len(pending) > 1 {
		workers := min(len(pending), min(8, max(2, runtime.GOMAXPROCS(0))))
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for _, idx := range pending {
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				reconcile(idx)
			})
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

	var untrackedTruncated bool
	files, untrackedTruncated = appendUntrackedFiles(root, files, seen, untracked, limits)
	summaryTruncated = summaryTruncated || untrackedTruncated

	slices.SortFunc(files, func(a, b FileChange) int {
		return cmp.Compare(a.Path, b.Path)
	})

	return buildDiffSummary(scope, baseRef, "WORKTREE", label, files, summaryTruncated, allFiles), nil
}

func appendUntrackedFiles(root string, files []FileChange, seen map[string]bool, untracked []string, limits diffLimits) ([]FileChange, bool) {
	truncated := false
	untrackedRead := 0
	for _, relPath := range untracked {
		if seen[relPath] {
			continue
		}
		if limits.maxFiles > 0 && len(files) >= limits.maxFiles {
			truncated = true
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
			truncated = true
			continue
		}
		if fc, ok := buildUntrackedFileChange(root, relPath); ok {
			files = append(files, fc)
			seen[relPath] = true
		}
		untrackedRead++
	}
	return files, truncated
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

	if isTruncatedLines(data) {
		return FileChange{
			Path:      relPath,
			Status:    "A",
			Kind:      KindFile,
			Truncated: true,
			Hunks:     []Hunk{},
		}, true
	}

	rawLines := decodePreviewText(data)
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
	args := append(slices.Clone(baseDiffArgs), baseRef, headRef, "--")
	files, summaryTruncated, err := streamGitDiffWithLimits(ctx, root, defaultDiffLimits, args...)
	if err != nil {
		return DiffSummary{}, fmt.Errorf("running git diff: %w", err)
	}
	return buildDiffSummary(scope, baseRef, headRef, label, files, summaryTruncated, listRepoFiles(ctx, root)), nil
}

func streamGitDiffWithLimits(ctx context.Context, root string, limits diffLimits, args ...string) ([]FileChange, bool, error) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := gitCmd(cmdCtx, root, nil, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}

	files, truncated, stoppedEarly, parseErr := parseUnifiedDiffReaderWithLimits(stdout, limits)
	_ = stdout.Close()
	if stoppedEarly {
		cancel()
		_ = cmd.Wait()
		if parseErr != nil {
			return nil, false, parseErr
		}
		return files, truncated, nil
	}
	waitErr := cmd.Wait()
	if parseErr != nil {
		return nil, false, parseErr
	}
	if waitErr != nil {
		return nil, false, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), waitErr)
	}
	return files, truncated, nil
}

const maxAllRepoFiles = 10000

// listRepoFilesAndUntracked returns tracked+untracked repository paths (capped at 10,000)
// and bounded untracked non-ignored paths (always preserving any path present in deletedPaths)
// in a single `git ls-files -z -t` invocation.
func listRepoFilesAndUntracked(ctx context.Context, repoDir string, deletedPaths map[string]bool, maxUntracked int) ([]string, []string) {
	return listRepoFilesInternal(ctx, repoDir, true, deletedPaths, maxUntracked, true)
}

// listRepoFiles returns tracked and non-ignored untracked repository paths (capped at 10,000).
func listRepoFiles(ctx context.Context, repoDir string) []string {
	all, _ := listRepoFilesInternal(ctx, repoDir, false, nil, 0, true)
	return all
}

// listCachedRepoFiles returns only index-tracked repository paths (capped at 10,000),
// excluding untracked worktree files that do not exist in the Git index.
func listCachedRepoFiles(ctx context.Context, repoDir string) []string {
	all, _ := listRepoFilesInternal(ctx, repoDir, false, nil, 0, false)
	return all
}

func listRepoFilesInternal(ctx context.Context, repoDir string, wantUntracked bool, deletedPaths map[string]bool, maxUntracked int, includeOthers bool) ([]string, []string) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	lsArgs := []string{"-C", repoDir, "ls-files", "-z", "-t", "--cached"}
	if includeOthers {
		lsArgs = append(lsArgs, "--others", "--exclude-standard")
	}
	cmd := exec.CommandContext(cmdCtx, "git", lsArgs...)
	cmd.Env = gitCommandEnv(nil)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return []string{}, nil
	}
	if err := cmd.Start(); err != nil {
		return []string{}, nil
	}

	if wantUntracked && maxUntracked <= 0 {
		maxUntracked = maxAllRepoFiles
	}
	result := make([]string, 0, 256)
	var untracked []string
	if wantUntracked {
		untracked = make([]string, 0, min(32, maxUntracked))
	}
	remainingDeleted := len(deletedPaths)
	var seenDeleted map[string]bool
	if remainingDeleted > 0 {
		seenDeleted = make(map[string]bool, remainingDeleted)
	}
	extraUntracked := 0
	stoppedEarly := false

	reader := bufio.NewReaderSize(stdout, 32*1024)
	for {
		entry, readErr := reader.ReadBytes(0)
		entry = bytes.TrimSuffix(entry, []byte{0})
		if len(entry) >= 3 && entry[1] == ' ' {
			tag := entry[0]
			rel := filepath.ToSlash(string(entry[2:]))
			if len(result) < maxAllRepoFiles {
				result = append(result, rel)
			}
			if wantUntracked && tag == '?' {
				if deletedPaths[rel] {
					if !seenDeleted[rel] {
						seenDeleted[rel] = true
						remainingDeleted--
						untracked = append(untracked, rel)
					}
				} else if extraUntracked < maxUntracked {
					extraUntracked++
					untracked = append(untracked, rel)
				}
			}
		}
		if readErr != nil {
			break
		}
		if len(result) >= maxAllRepoFiles && (!wantUntracked || (extraUntracked >= maxUntracked && remainingDeleted == 0)) {
			stoppedEarly = true
			break
		}
	}
	_ = stdout.Close()
	if stoppedEarly {
		cancel()
		_ = cmd.Wait()
		return result, untracked
	}
	if waitErr := cmd.Wait(); waitErr != nil {
		return []string{}, nil
	}
	return result, untracked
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
	if err := validateGitRef(ref); err != nil {
		return nil, false, false, err
	}
	local, err := ValidateRelPath(relPath)
	if err != nil {
		return nil, false, false, err
	}

	spec := ref + ":" + filepath.ToSlash(local)
	data, truncated, err := runGitBytesLimited(ctx, repoDir, nil, maxFileBytes, "cat-file", "blob", "--end-of-options", spec)
	if err != nil {
		return nil, false, false, fmt.Errorf("reading %q at %s: %w", relPath, ref, err)
	}
	lines, isBin, isTrunc := finalizePreviewBytes(data, truncated)
	return lines, isBin, isTrunc, nil
}

// ReadIndexFilePreview reads a staged file's exact blob from the Git index (":path")
// without modifying the index, keeping Staged full-file context accurate.
func ReadIndexFilePreview(ctx context.Context, repoDir, relPath string) ([]string, bool, bool, error) {
	local, err := ValidateRelPath(relPath)
	if err != nil {
		return nil, false, false, err
	}
	spec := ":" + filepath.ToSlash(local)
	data, truncated, err := runGitBytesLimited(ctx, repoDir, nil, maxFileBytes, "cat-file", "blob", "--end-of-options", spec)
	if err != nil {
		return nil, false, false, fmt.Errorf("reading staged %q from index: %w", relPath, err)
	}
	lines, isBin, isTrunc := finalizePreviewBytes(data, truncated)
	return lines, isBin, isTrunc, nil
}

func isBinaryBytes(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0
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
