// Package snapshot captures worktree git trees via a temporary GIT_INDEX_FILE
// (without touching the user's real staging area) and computes scoped diffs.
package snapshot

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lang/rexeditor/internal/fsatomic"
)

// emptyTreeHash is Git's well-known SHA-1 for an empty tree object.
const emptyTreeHash = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

const maxTurnHistory = 50

// Scope selects the comparison range for diff calculation.
type Scope string

// Supported diff scopes.
const (
	ScopeLastTurn    Scope = "last-turn"
	ScopeUncommitted Scope = "uncommitted"
	ScopeBranch      Scope = "branch"
	ScopeCommit      Scope = "commit"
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
	Binary    bool     `json:"binary,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Additions int      `json:"additions"`
	Deletions int      `json:"deletions"`
	Hunks     []Hunk   `json:"hunks"`
}

// DiffSummary is the top-level JSON payload emitted by `rexeditor diff`.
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

// TurnHistory persists per-repository turn snapshots under <repo>/.git/rexeditor/turns.json.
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

type repoContext struct {
	root     string
	gitDir   string
	stateDir string
}

func resolveRepoContext(ctx context.Context, dir string) repoContext {
	if dir == "" {
		dir = "."
	}
	root := dir
	gitDir := ""
	out, err := runGit(ctx, dir, nil, "rev-parse", "--show-toplevel", "--absolute-git-dir")
	if err == nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) >= 1 && strings.TrimSpace(lines[0]) != "" {
			root = strings.TrimSpace(lines[0])
		}
		if len(lines) >= 2 && strings.TrimSpace(lines[1]) != "" {
			gitDir = strings.TrimSpace(lines[1])
		}
	}
	if gitDir == "" {
		gitDir = filepath.Join(root, ".git")
	}
	return repoContext{
		root:     root,
		gitDir:   gitDir,
		stateDir: filepath.Join(gitDir, "rexeditor"),
	}
}

// ResolveRepoRoot returns the top-level directory of the Git repository containing dir.
// If git resolution fails, it returns dir unchanged.
func ResolveRepoRoot(ctx context.Context, dir string) string {
	return resolveRepoContext(ctx, dir).root
}

// GitDir returns the absolute Git directory path for repoDir, supporting worktrees
// and subdirectories. Falls back to <repoDir>/.git if git resolution fails.
func GitDir(ctx context.Context, repoDir string) string {
	return resolveRepoContext(ctx, repoDir).gitDir
}

// StateDir returns <git-dir>/rexeditor for repoDir, properly isolating Git worktrees
// (where .git is a file pointing to .git/worktrees/<name>) and nested subdirectories.
func StateDir(ctx context.Context, repoDir string) string {
	return resolveRepoContext(ctx, repoDir).stateDir
}

// HeadHash returns the resolved commit hash for HEAD, or "" on an unborn branch.
func HeadHash(ctx context.Context, repoDir string) string {
	out, err := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ComputeFingerprint returns a fast, lightweight digest of HEAD + working-tree status +
// size/mtime of every dirty file + rexeditor state files (turns/comments) so editing an
// already-modified file immediately invalidates the fingerprint while idle repos stay cheap.
func ComputeFingerprint(ctx context.Context, repoDir string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	rc := resolveRepoContext(ctx, repoDir)
	head, _ := runGit(ctx, rc.root, nil, "rev-parse", "--verify", "HEAD")
	statusBytes, stErr := runGitStatusBytes(ctx, rc.root, "status", "--porcelain=v1", "-z", "-uall")
	if stErr != nil || ctx.Err() != nil {
		return ""
	}

	var meta strings.Builder
	meta.WriteString(strings.TrimSpace(head))
	meta.WriteByte('|')
	meta.Write(statusBytes)

	// Stat every dirty/untracked path so subsequent edits to an already-modified file change the fingerprint.
	entries := bytes.Split(statusBytes, []byte{0})
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		x := entry[0]
		y := entry[1]
		rel := string(entry[3:])
		// Under -z, renames and copies emit "XY new\0old\0"; skip the secondary old path entry.
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
		local := filepath.FromSlash(rel)
		if !filepath.IsLocal(local) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(rc.root, local)); err == nil {
			fmt.Fprintf(&meta, "|%s:%d:%d", rel, info.Size(), info.ModTime().UnixNano())
		}
	}

	for _, name := range []string{"turns.json", "comments.json"} {
		if info, err := os.Stat(filepath.Join(rc.stateDir, name)); err == nil {
			fmt.Fprintf(&meta, "|%s:%d:%d", name, info.Size(), info.ModTime().UnixNano())
		}
	}
	return fsatomic.HashBytes([]byte(meta.String()))
}

func runGitStatusBytes(ctx context.Context, root string, args ...string) ([]byte, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", root)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = gitCommandEnv(nil)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.Bytes(), nil
}

// CaptureTree snapshots the entire working tree (tracked + untracked, honoring .gitignore)
// into a Git tree object using a temporary GIT_INDEX_FILE, never modifying the real index.
func CaptureTree(ctx context.Context, repoDir string) (string, error) {
	return captureTree(ctx, resolveRepoContext(ctx, repoDir))
}

func captureTree(ctx context.Context, rc repoContext) (string, error) {
	tmpDir, err := os.MkdirTemp("", "rexeditor-index-*")
	if err != nil {
		return "", fmt.Errorf("creating temp git index dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	tmpIndex := filepath.Join(tmpDir, "index")

	// Seed the temp index from the real .git/index stat cache (read-only) so git add -A
	// skips re-hashing unchanged files; fall back to an empty temp index if unavailable.
	realIndex := filepath.Join(rc.gitDir, "index")
	if src, openErr := os.Open(realIndex); openErr == nil {
		dst, dstErr := os.OpenFile(tmpIndex, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if dstErr == nil {
			if _, cpErr := io.Copy(dst, src); cpErr != nil {
				_ = dst.Close()
				_ = os.Remove(tmpIndex)
			} else if closeErr := dst.Close(); closeErr != nil {
				_ = os.Remove(tmpIndex)
			}
		}
		_ = src.Close()
	}

	env := append(os.Environ(), "GIT_INDEX_FILE="+tmpIndex)

	if _, err := runGit(ctx, rc.root, env, "add", "-A"); err != nil {
		return "", fmt.Errorf("staging worktree into temp index: %w", err)
	}

	tree, err := runGit(ctx, rc.root, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("writing temp git tree: %w", err)
	}

	return strings.TrimSpace(tree), nil
}

// RecordTurnStart appends a new turn baseline snapshot to <git-dir>/rexeditor/turns.json under a file lock.
func RecordTurnStart(ctx context.Context, repoDir string, agent ...string) (TurnRecord, error) {
	rc := resolveRepoContext(ctx, repoDir)
	agentName := ""
	if len(agent) > 0 {
		agentName = agent[0]
	}

	tree, err := captureTree(ctx, rc)
	if err != nil {
		return TurnRecord{}, err
	}

	var rec TurnRecord
	lockPath := filepath.Join(rc.stateDir, "turns.json.lock")
	err = fsatomic.WithLockContext(ctx, lockPath, func() error {
		hist, loadErr := loadTurnHistoryFrom(rc.stateDir)
		if loadErr != nil {
			return loadErr
		}

		now := time.Now().UTC()
		if n := len(hist.Turns); n > 0 && hist.Turns[n-1].EndTree == "" {
			hist.Turns[n-1].EndTree = tree
			hist.Turns[n-1].EndedAt = now
		}

		nextIdx := 1
		if n := len(hist.Turns); n > 0 {
			nextIdx = hist.Turns[n-1].Index + 1
		}

		rec = TurnRecord{
			Index:     nextIdx,
			Agent:     agentName,
			StartTree: tree,
			StartedAt: now,
		}
		hist.Turns = append(hist.Turns, rec)
		if len(hist.Turns) > maxTurnHistory {
			hist.Turns = hist.Turns[len(hist.Turns)-maxTurnHistory:]
		}

		return saveTurnHistoryTo(rc.stateDir, hist)
	})
	if err != nil {
		return TurnRecord{}, err
	}
	return rec, nil
}

// RecordTurnEnd closes the latest turn snapshot under a file lock, self-healing if turn-start was missed.
func RecordTurnEnd(ctx context.Context, repoDir string, agent ...string) (TurnRecord, error) {
	rc := resolveRepoContext(ctx, repoDir)
	agentName := ""
	if len(agent) > 0 {
		agentName = agent[0]
	}

	endTree, err := captureTree(ctx, rc)
	if err != nil {
		return TurnRecord{}, err
	}

	var rec TurnRecord
	lockPath := filepath.Join(rc.stateDir, "turns.json.lock")
	err = fsatomic.WithLockContext(ctx, lockPath, func() error {
		hist, loadErr := loadTurnHistoryFrom(rc.stateDir)
		if loadErr != nil {
			return loadErr
		}

		now := time.Now().UTC()
		if n := len(hist.Turns); n > 0 && hist.Turns[n-1].EndTree == "" {
			hist.Turns[n-1].EndTree = endTree
			hist.Turns[n-1].EndedAt = now
			if hist.Turns[n-1].Agent == "" && agentName != "" {
				hist.Turns[n-1].Agent = agentName
			}
			rec = hist.Turns[n-1]
			return saveTurnHistoryTo(rc.stateDir, hist)
		}

		startTree := resolveHeadOrEmpty(ctx, rc.root)
		nextIdx := 1
		if n := len(hist.Turns); n > 0 {
			if hist.Turns[n-1].EndTree != "" && gitTreeExists(ctx, rc.root, hist.Turns[n-1].EndTree) {
				startTree = hist.Turns[n-1].EndTree
			}
			nextIdx = hist.Turns[n-1].Index + 1
		}

		rec = TurnRecord{
			Index:     nextIdx,
			Agent:     agentName,
			StartTree: startTree,
			EndTree:   endTree,
			StartedAt: now,
			EndedAt:   now,
		}
		hist.Turns = append(hist.Turns, rec)
		if len(hist.Turns) > maxTurnHistory {
			hist.Turns = hist.Turns[len(hist.Turns)-maxTurnHistory:]
		}

		return saveTurnHistoryTo(rc.stateDir, hist)
	})
	if err != nil {
		return TurnRecord{}, err
	}
	return rec, nil
}

// LoadTurnHistory loads the per-repository/worktree turn history.
func LoadTurnHistory(repoDir string) (TurnHistory, error) {
	return loadTurnHistoryFrom(StateDir(context.Background(), repoDir))
}

func loadTurnHistoryFrom(stateDir string) (TurnHistory, error) {
	path := filepath.Join(stateDir, "turns.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return TurnHistory{Turns: []TurnRecord{}}, nil
		}
		return TurnHistory{}, fmt.Errorf("reading turn history %q: %w", path, err)
	}

	var hist TurnHistory
	if err := json.Unmarshal(data, &hist); err != nil {
		return TurnHistory{}, fmt.Errorf("parsing turn history %q: %w", path, err)
	}
	if hist.Turns == nil {
		hist.Turns = []TurnRecord{}
	}
	return hist, nil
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
		baseRef, label := resolveBranchBase(ctx, root)
		return diffWorktreeAgainstBase(ctx, root, ScopeBranch, baseRef, label)
	default:
		return DiffSummary{}, fmt.Errorf("unsupported diff scope %q", scope)
	}
}

// ComputeTurnDiff computes the diff for a specific 0-based turn index in TurnHistory.
func ComputeTurnDiff(ctx context.Context, repoDir string, turnPos int) (DiffSummary, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	hist, err := LoadTurnHistory(root)
	if err != nil {
		return DiffSummary{}, err
	}
	if len(hist.Turns) == 0 {
		return ComputeDiff(ctx, root, ScopeUncommitted)
	}
	if turnPos < 0 {
		turnPos = 0
	}
	if turnPos >= len(hist.Turns) {
		turnPos = len(hist.Turns) - 1
	}

	turn := hist.Turns[turnPos]
	agentTag := ""
	if turn.Agent != "" {
		agentTag = " · " + turn.Agent
	}
	label := fmt.Sprintf("Turn %d/%d%s · %s", turnPos+1, len(hist.Turns), agentTag, turn.StartedAt.Local().Format("15:04"))

	if turn.EndTree == "" || turnPos == len(hist.Turns)-1 {
		baseRef := turn.StartTree
		if !gitTreeExists(ctx, root, baseRef) {
			baseRef = resolveHeadOrEmpty(ctx, root)
			label += " (pruned, vs HEAD)"
		}
		// Compare directly against the live worktree without staging temp loose objects.
		return diffWorktreeAgainstBase(ctx, root, ScopeLastTurn, baseRef, label)
	}
	if !gitTreeExists(ctx, root, turn.StartTree) || !gitTreeExists(ctx, root, turn.EndTree) {
		return DiffSummary{}, fmt.Errorf("turn snapshot pruned by git gc")
	}
	return diffTrees(ctx, root, ScopeLastTurn, turn.StartTree, turn.EndTree, label)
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
	if err := validateGitRef(baseRef); err != nil {
		return DiffSummary{}, err
	}
	files, err := streamGitDiff(
		ctx,
		root,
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

	for _, relPath := range untracked {
		if seen[relPath] {
			continue
		}
		if fc, ok := buildUntrackedFileChange(root, relPath); ok {
			files = append(files, fc)
			seen[relPath] = true
		}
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

	tmpDir, err := os.MkdirTemp("", "rexeditor-nodiff-*")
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
	files, err := streamGitDiff(
		ctx,
		root,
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
		Files:          files,
		AllFiles:       listRepoFiles(ctx, root),
	}, nil
}

func streamGitDiff(ctx context.Context, root string, args ...string) ([]FileChange, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", root)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = gitCommandEnv(nil)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	files, parseErr := ParseUnifiedDiffReader(stdout)
	_ = stdout.Close()
	waitErr := cmd.Wait()
	if parseErr != nil {
		return nil, parseErr
	}
	if waitErr != nil {
		return nil, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), waitErr)
	}
	return files, nil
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

// ReadFilePreview reads a working-tree file for syntax-highlighted preview in the TUI.
func ReadFilePreview(repoDir, relPath string) ([]string, bool, bool, error) {
	data, truncated, err := ReadRepoFileLimited(repoDir, relPath, maxFileBytes)
	if err != nil {
		return nil, false, false, err
	}
	if truncated {
		return nil, false, true, nil
	}
	if isBinaryBytes(data) {
		return nil, true, false, nil
	}
	if isTruncatedLines(data) {
		return nil, false, true, nil
	}
	return decodePreviewText(data), false, false, nil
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

	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	spec := ref + ":" + filepath.ToSlash(relPath)
	cmd := exec.CommandContext(cmdCtx, "git", "-C", repoDir, "cat-file", "blob", "--end-of-options", spec)
	cmd.Env = gitCommandEnv(nil)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, false, fmt.Errorf("opening pipe for %q at %s: %w", relPath, ref, err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, false, false, fmt.Errorf("starting git cat-file for %q: %w", relPath, err)
	}

	data, readErr := io.ReadAll(io.LimitReader(stdout, maxFileBytes+1))
	_ = stdout.Close()
	if int64(len(data)) > maxFileBytes {
		cancel()
		_ = cmd.Wait()
		return nil, false, true, nil
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, false, fmt.Errorf("reading %q at %s: %w", relPath, ref, readErr)
	}
	if waitErr != nil {
		return nil, false, false, fmt.Errorf("reading %q at %s (%s): %w", relPath, ref, strings.TrimSpace(stderr.String()), waitErr)
	}
	if isBinaryBytes(data) {
		return nil, true, false, nil
	}
	if isTruncatedLines(data) {
		return nil, false, true, nil
	}
	return decodePreviewText(data), false, false, nil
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

func resolveHeadOrEmpty(ctx context.Context, repoDir string) string {
	out, err := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return emptyTreeHash
	}
	return strings.TrimSpace(out)
}

func resolveBranchBase(ctx context.Context, repoDir string) (string, string) {
	curBranch := "HEAD"
	if out, err := runGit(ctx, repoDir, nil, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		if trimmed := strings.TrimSpace(out); trimmed != "" {
			curBranch = trimmed
		}
	}

	candidates := []string{"main", "master", "origin/main", "origin/master"}
	if sym, err := runGit(ctx, repoDir, nil, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if def := strings.TrimSpace(sym); def != "" {
			dedup := []string{def}
			for _, c := range candidates {
				if c != def {
					dedup = append(dedup, c)
				}
			}
			candidates = dedup
		}
	}

	baseRef := ""
	baseName := ""
	for _, candidate := range candidates {
		if err := validateGitRef(candidate); err != nil {
			continue
		}
		out, err := runGit(ctx, repoDir, nil, "merge-base", "--end-of-options", "HEAD", candidate)
		if err == nil {
			if base := strings.TrimSpace(out); base != "" {
				baseRef = base
				baseName = candidate
				break
			}
		}
	}
	if baseRef == "" {
		baseRef = resolveHeadOrEmpty(ctx, repoDir)
		baseName = "HEAD"
	}

	ahead := 0
	if baseRef != emptyTreeHash {
		if cntOut, err := runGit(ctx, repoDir, nil, "rev-list", "--count", baseRef+"..HEAD"); err == nil {
			if n, convErr := strconv.Atoi(strings.TrimSpace(cntOut)); convErr == nil && n >= 0 {
				ahead = n
			}
		}
	}

	var label string
	switch {
	case ahead == 0 && (curBranch == baseName || baseName == "HEAD"):
		label = fmt.Sprintf("On %s (0 branch commits — same as All Changes)", curBranch)
	case ahead == 0:
		label = fmt.Sprintf("%s → %s (0 commits ahead)", curBranch, baseName)
	case ahead == 1:
		label = fmt.Sprintf("%s → %s (1 commit)", curBranch, baseName)
	default:
		label = fmt.Sprintf("%s → %s (%d commits)", curBranch, baseName, ahead)
	}
	return baseRef, label
}

func saveTurnHistoryTo(stateDir string, hist TurnHistory) error {
	path := filepath.Join(stateDir, "turns.json")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return fmt.Errorf("creating turn history dir: %w", err)
	}

	payload, err := json.MarshalIndent(hist, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling turn history: %w", err)
	}
	payload = append(payload, '\n')

	_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:    path,
		Content: payload,
		Actor:   "snapshot",
	})
	if err != nil {
		return fmt.Errorf("saving turn history: %w", err)
	}
	return nil
}

func gitCommandEnv(env []string) []string {
	var base []string
	if env != nil {
		base = make([]string, len(env), len(env)+1)
		copy(base, env)
	} else {
		sysEnv := os.Environ()
		base = make([]string, len(sysEnv), len(sysEnv)+1)
		copy(base, sysEnv)
	}
	return append(base, "GIT_OPTIONAL_LOCKS=0")
}

func gitTreeExists(ctx context.Context, repoDir, ref string) bool {
	if ref == "" || validateGitRef(ref) != nil {
		return false
	}
	if ref == emptyTreeHash {
		return true
	}
	_, err := runGit(ctx, repoDir, nil, "cat-file", "-e", "--end-of-options", ref+"^{tree}")
	return err == nil
}

func runGitBytesLimited(ctx context.Context, repoDir string, env []string, limitBytes int64, args ...string) ([]byte, bool, error) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", repoDir)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(cmdCtx, "git", fullArgs...)
	cmd.Env = gitCommandEnv(env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, limitBytes+1))
	_ = stdout.Close()
	if int64(len(data)) > limitBytes {
		cancel()
		_ = cmd.Wait()
		return nil, true, nil
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, false, readErr
	}
	if waitErr != nil {
		return nil, false, fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), waitErr)
	}
	return data, false, nil
}

func runGit(ctx context.Context, repoDir string, env []string, args ...string) (string, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", repoDir)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = gitCommandEnv(env)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.String(), nil
}
