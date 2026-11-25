// Package snapshot captures worktree git trees via a temporary GIT_INDEX_FILE
// (without touching the user's real staging area) and computes scoped diffs.
package snapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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

// ResolveRepoRoot returns the top-level directory of the Git repository containing dir.
// If git resolution fails, it returns dir unchanged.
func ResolveRepoRoot(ctx context.Context, dir string) string {
	out, err := runGit(ctx, dir, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return dir
	}
	if root := strings.TrimSpace(out); root != "" {
		return root
	}
	return dir
}

// StateDir returns <git-dir>/rexeditor for repoDir, properly isolating Git worktrees
// (where .git is a file pointing to .git/worktrees/<name>) and nested subdirectories.
func StateDir(ctx context.Context, repoDir string) string {
	out, err := runGit(ctx, repoDir, nil, "rev-parse", "--absolute-git-dir")
	if err == nil {
		if gitDir := strings.TrimSpace(out); gitDir != "" {
			return filepath.Join(gitDir, "rexeditor")
		}
	}
	return filepath.Join(repoDir, ".git", "rexeditor")
}

// ComputeFingerprint returns a fast, lightweight digest of HEAD + working-tree status +
// size/mtime of every dirty file + rexeditor state files (turns/comments) so editing an
// already-modified file immediately invalidates the fingerprint while idle repos stay cheap.
func ComputeFingerprint(ctx context.Context, repoDir string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	root := ResolveRepoRoot(ctx, repoDir)
	stateDir := StateDir(ctx, root)

	head, _ := runGit(ctx, root, nil, "rev-parse", "--verify", "HEAD")
	status, _ := runGit(ctx, root, nil, "status", "--porcelain=v1", "-unormal")

	var meta strings.Builder
	meta.WriteString(strings.TrimSpace(head))
	meta.WriteByte('|')
	meta.WriteString(status)

	// Stat every dirty/untracked path so subsequent edits to an already-modified file change the fingerprint.
	for _, line := range strings.Split(status, "\n") {
		if len(line) < 4 {
			continue
		}
		rel := strings.TrimSpace(line[3:])
		if idx := strings.Index(rel, " -> "); idx >= 0 {
			rel = rel[idx+4:]
		}
		rel = unquoteGitPath(rel)
		if info, err := os.Stat(filepath.Join(root, rel)); err == nil {
			fmt.Fprintf(&meta, "|%s:%d:%d", rel, info.Size(), info.ModTime().UnixNano())
		}
	}

	for _, name := range []string{"turns.json", "comments.json"} {
		if info, err := os.Stat(filepath.Join(stateDir, name)); err == nil {
			fmt.Fprintf(&meta, "|%s:%d:%d", name, info.Size(), info.ModTime().UnixNano())
		}
	}
	return fsatomic.HashBytes([]byte(meta.String()))
}

// CaptureTree snapshots the entire working tree (tracked + untracked, honoring .gitignore)
// into a Git tree object using a temporary GIT_INDEX_FILE, never modifying the real index.
func CaptureTree(ctx context.Context, repoDir string) (string, error) {
	root := ResolveRepoRoot(ctx, repoDir)

	tmpFile, err := os.CreateTemp("", "rexeditor-index-*")
	if err != nil {
		return "", fmt.Errorf("creating temp git index: %w", err)
	}
	tmpIndex := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpIndex)
		return "", fmt.Errorf("closing temp git index: %w", err)
	}
	_ = os.Remove(tmpIndex)
	defer func() { _ = os.Remove(tmpIndex) }()

	env := append(os.Environ(), "GIT_INDEX_FILE="+tmpIndex)

	if _, err := runGit(ctx, root, env, "add", "-A"); err != nil {
		return "", fmt.Errorf("staging worktree into temp index: %w", err)
	}

	tree, err := runGit(ctx, root, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("writing temp git tree: %w", err)
	}

	return strings.TrimSpace(tree), nil
}

// RecordTurnStart appends a new turn baseline snapshot to <git-dir>/rexeditor/turns.json under a file lock.
func RecordTurnStart(ctx context.Context, repoDir string, agent ...string) (TurnRecord, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	stateDir := StateDir(ctx, root)
	tree, err := CaptureTree(ctx, root)
	if err != nil {
		return TurnRecord{}, err
	}

	agentName := ""
	if len(agent) > 0 {
		agentName = agent[0]
	}

	var rec TurnRecord
	lockPath := filepath.Join(stateDir, "turns.json.lock")
	err = fsatomic.WithLock(lockPath, func() error {
		hist, loadErr := loadTurnHistoryFrom(stateDir)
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

		return saveTurnHistoryTo(stateDir, hist)
	})
	if err != nil {
		return TurnRecord{}, err
	}
	return rec, nil
}

// RecordTurnEnd closes the latest turn snapshot under a file lock, self-healing if turn-start was missed.
func RecordTurnEnd(ctx context.Context, repoDir string, agent ...string) (TurnRecord, error) {
	root := ResolveRepoRoot(ctx, repoDir)
	stateDir := StateDir(ctx, root)
	endTree, err := CaptureTree(ctx, root)
	if err != nil {
		return TurnRecord{}, err
	}

	agentName := ""
	if len(agent) > 0 {
		agentName = agent[0]
	}

	var rec TurnRecord
	lockPath := filepath.Join(stateDir, "turns.json.lock")
	err = fsatomic.WithLock(lockPath, func() error {
		hist, loadErr := loadTurnHistoryFrom(stateDir)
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
			return saveTurnHistoryTo(stateDir, hist)
		}

		startTree := resolveHeadOrEmpty(ctx, root)
		nextIdx := 1
		if n := len(hist.Turns); n > 0 {
			if hist.Turns[n-1].EndTree != "" {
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

		return saveTurnHistoryTo(stateDir, hist)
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
		workTree, err := CaptureTree(ctx, root)
		if err != nil {
			return DiffSummary{}, fmt.Errorf("capturing worktree snapshot: %w", err)
		}
		baseRef := resolveHeadOrEmpty(ctx, root)
		return diffTrees(ctx, root, ScopeUncommitted, baseRef, workTree, "")
	case ScopeBranch:
		workTree, err := CaptureTree(ctx, root)
		if err != nil {
			return DiffSummary{}, fmt.Errorf("capturing worktree snapshot: %w", err)
		}
		baseRef, label := resolveBranchBase(ctx, root)
		return diffTrees(ctx, root, ScopeBranch, baseRef, workTree, label)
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
	headTree := turn.EndTree
	if headTree == "" || turnPos == len(hist.Turns)-1 {
		// For the latest active turn, compare against live worktree so in-progress edits appear immediately.
		if live, err := CaptureTree(ctx, root); err == nil {
			headTree = live
		}
	}
	if headTree == "" {
		headTree = turn.StartTree
	}

	agentTag := ""
	if turn.Agent != "" {
		agentTag = " · " + turn.Agent
	}
	label := fmt.Sprintf("Turn %d/%d%s · %s", turnPos+1, len(hist.Turns), agentTag, turn.StartedAt.Local().Format("15:04"))
	return diffTrees(ctx, root, ScopeLastTurn, turn.StartTree, headTree, label)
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

	parentRef := emptyTreeHash
	if out, err := runGit(ctx, root, nil, "rev-parse", "--verify", commitHash+"^"); err == nil {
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

func diffTrees(ctx context.Context, root string, scope Scope, baseRef, headRef, label string) (DiffSummary, error) {
	rawDiff, err := runGit(
		ctx,
		root,
		nil,
		"diff",
		"--unified=3",
		"--no-color",
		"--find-renames",
		baseRef,
		headRef,
	)
	if err != nil {
		return DiffSummary{}, fmt.Errorf("running git diff: %w", err)
	}

	files := ParseUnifiedDiff(rawDiff)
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

// listRepoFiles returns tracked and non-ignored untracked repository paths (capped at 10,000).
func listRepoFiles(ctx context.Context, repoDir string) []string {
	out, err := runGitBytes(ctx, repoDir, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil || len(out) == 0 {
		return []string{}
	}

	const maxAllFiles = 10000
	parts := bytes.Split(out, []byte{0})
	result := make([]string, 0, min(len(parts), maxAllFiles))
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		result = append(result, string(p))
		if len(result) >= maxAllFiles {
			break
		}
	}
	return result
}

// ReadFilePreview reads a working-tree file for syntax-highlighted preview in the TUI.
func ReadFilePreview(repoDir, relPath string) ([]string, bool, bool, error) {
	fullPath := filepath.Join(repoDir, relPath)
	info, err := os.Stat(fullPath)
	if err != nil {
		return nil, false, false, fmt.Errorf("stat %q: %w", relPath, err)
	}
	if info.Size() > maxFileBytes {
		return nil, false, true, nil
	}

	data, err := os.ReadFile(fullPath)
	if err != nil {
		return nil, false, false, fmt.Errorf("reading %q: %w", relPath, err)
	}
	return decodePreviewBytes(data), isBinaryBytes(data), isTruncatedLines(data), nil
}

// ReadCommitFilePreview reads a file's exact content at a given Git commit/tree ref
// so Commit Tree full-file context never drifts against the live working tree.
func ReadCommitFilePreview(ctx context.Context, repoDir, ref, relPath string) ([]string, bool, bool, error) {
	if ref == "" || relPath == "" {
		return nil, false, false, errors.New("missing commit ref or path")
	}
	data, err := runGitBytes(ctx, repoDir, nil, "show", ref+":"+relPath)
	if err != nil {
		return nil, false, false, fmt.Errorf("reading %q at %s: %w", relPath, ref, err)
	}
	if int64(len(data)) > maxFileBytes {
		return nil, false, true, nil
	}
	if isBinaryBytes(data) {
		return nil, true, false, nil
	}
	lines := decodePreviewBytes(data)
	if len(lines) > maxFileLines {
		return nil, false, true, nil
	}
	return lines, false, false, nil
}

func isBinaryBytes(data []byte) bool {
	probe := data
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	return bytes.IndexByte(probe, 0) >= 0
}

func isTruncatedLines(data []byte) bool {
	return bytes.Count(data, []byte{'\n'})+1 > maxFileLines
}

func decodePreviewBytes(data []byte) []string {
	if isBinaryBytes(data) || isTruncatedLines(data) {
		return nil
	}
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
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
		out, err := runGit(ctx, repoDir, nil, "merge-base", "HEAD", candidate)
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

func runGit(ctx context.Context, repoDir string, env []string, args ...string) (string, error) {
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
		return "", fmt.Errorf("git %s (%s): %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.String(), nil
}
