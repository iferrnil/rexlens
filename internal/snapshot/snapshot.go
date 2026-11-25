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
	"strings"
	"time"

	"github.com/lang/rexeditor/internal/fsatomic"
)

// emptyTreeHash is Git's well-known SHA-1 for an empty tree object.
const emptyTreeHash = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// Scope selects the comparison range for diff calculation.
type Scope string

// Supported diff scopes.
const (
	ScopeLastTurn    Scope = "last-turn"
	ScopeUncommitted Scope = "uncommitted"
	ScopeBranch      Scope = "branch"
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
	TotalFiles     int          `json:"totalFiles"`
	TotalAdditions int          `json:"totalAdditions"`
	TotalDeletions int          `json:"totalDeletions"`
	Truncated      bool         `json:"truncated,omitempty"`
	Files          []FileChange `json:"files"`
	AllFiles       []string     `json:"allFiles,omitempty"`
}

// TurnState persists the temporary git tree hashes for Last Turn diffing.
type TurnState struct {
	StartTree string    `json:"startTree"`
	EndTree   string    `json:"endTree,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// CaptureTree snapshots the entire working tree (tracked + untracked, honoring .gitignore)
// into a Git tree object using a temporary GIT_INDEX_FILE, never modifying the real index.
func CaptureTree(ctx context.Context, repoDir string) (string, error) {
	tmpFile, err := os.CreateTemp("", "rexeditor-index-*")
	if err != nil {
		return "", fmt.Errorf("creating temp git index: %w", err)
	}
	tmpIndex := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpIndex)
		return "", fmt.Errorf("closing temp git index: %w", err)
	}
	// Remove the empty placeholder file so git initializes a fresh valid index.
	_ = os.Remove(tmpIndex)
	defer func() { _ = os.Remove(tmpIndex) }()

	env := append(os.Environ(), "GIT_INDEX_FILE="+tmpIndex)

	if _, err := runGit(ctx, repoDir, env, "add", "-A"); err != nil {
		return "", fmt.Errorf("staging worktree into temp index: %w", err)
	}

	tree, err := runGit(ctx, repoDir, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("writing temp git tree: %w", err)
	}

	return strings.TrimSpace(tree), nil
}

// RecordTurnStart captures the baseline worktree snapshot at the start of an agent turn.
func RecordTurnStart(ctx context.Context, repoDir string) (TurnState, error) {
	tree, err := CaptureTree(ctx, repoDir)
	if err != nil {
		return TurnState{}, err
	}

	state := TurnState{
		StartTree: tree,
		UpdatedAt: time.Now().UTC(),
	}
	if err := saveTurnState(repoDir, state); err != nil {
		return TurnState{}, err
	}
	return state, nil
}

// RecordTurnEnd captures the end-of-turn worktree snapshot, self-healing if turn-start was missed.
func RecordTurnEnd(ctx context.Context, repoDir string) (TurnState, error) {
	prev, err := loadTurnState(repoDir)
	if err != nil {
		return TurnState{}, err
	}

	endTree, err := CaptureTree(ctx, repoDir)
	if err != nil {
		return TurnState{}, err
	}

	startTree := prev.StartTree
	if startTree == "" {
		// Self-heal: fall back to previous EndTree or HEAD.
		if prev.EndTree != "" {
			startTree = prev.EndTree
		} else {
			startTree = resolveHeadOrEmpty(ctx, repoDir)
		}
	}

	state := TurnState{
		StartTree: startTree,
		EndTree:   endTree,
		UpdatedAt: time.Now().UTC(),
	}
	if err := saveTurnState(repoDir, state); err != nil {
		return TurnState{}, err
	}
	return state, nil
}

// ComputeDiff calculates structured file changes and hunks for the requested scope.
func ComputeDiff(ctx context.Context, repoDir string, scope Scope) (DiffSummary, error) {
	switch scope {
	case ScopeLastTurn, ScopeUncommitted, ScopeBranch:
	default:
		return DiffSummary{}, fmt.Errorf("unsupported diff scope %q", scope)
	}

	workTree, err := CaptureTree(ctx, repoDir)
	if err != nil {
		return DiffSummary{}, fmt.Errorf("capturing worktree snapshot: %w", err)
	}

	baseRef, err := resolveBaseRef(ctx, repoDir, scope)
	if err != nil {
		return DiffSummary{}, err
	}

	rawDiff, err := runGit(
		ctx,
		repoDir,
		nil,
		"diff",
		"--unified=3",
		"--no-color",
		"--find-renames",
		baseRef,
		workTree,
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

	allFiles := listRepoFiles(ctx, repoDir)

	return DiffSummary{
		Scope:          scope,
		BaseRef:        baseRef,
		HeadRef:        workTree,
		TotalFiles:     len(files),
		TotalAdditions: totalAdd,
		TotalDeletions: totalDel,
		Files:          files,
		AllFiles:       allFiles,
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

// ReadFilePreview reads an unchanged file for syntax-highlighted preview in the TUI.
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

	// Quick binary check on the first 8KB.
	probe := data
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	if bytes.IndexByte(probe, 0) >= 0 {
		return nil, true, false, nil
	}

	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) > maxFileLines {
		return nil, false, true, nil
	}
	return lines, false, false, nil
}

func resolveBaseRef(ctx context.Context, repoDir string, scope Scope) (string, error) {
	switch scope {
	case ScopeLastTurn:
		state, err := loadTurnState(repoDir)
		if err != nil {
			return "", err
		}
		if state.StartTree != "" {
			return state.StartTree, nil
		}
		// Fallback to uncommitted when no turn snapshot has been recorded yet.
		return resolveHeadOrEmpty(ctx, repoDir), nil
	case ScopeUncommitted:
		return resolveHeadOrEmpty(ctx, repoDir), nil
	case ScopeBranch:
		return resolveBranchBase(ctx, repoDir), nil
	default:
		return "", fmt.Errorf("unsupported diff scope %q", scope)
	}
}

func resolveHeadOrEmpty(ctx context.Context, repoDir string) string {
	out, err := runGit(ctx, repoDir, nil, "rev-parse", "--verify", "HEAD^{tree}")
	if err != nil {
		return emptyTreeHash
	}
	return strings.TrimSpace(out)
}

func resolveBranchBase(ctx context.Context, repoDir string) string {
	for _, candidate := range []string{"main", "master", "origin/main", "origin/master"} {
		out, err := runGit(ctx, repoDir, nil, "merge-base", "HEAD", candidate)
		if err == nil {
			if base := strings.TrimSpace(out); base != "" {
				return base
			}
		}
	}
	return resolveHeadOrEmpty(ctx, repoDir)
}

func turnStatePath(repoDir string) string {
	return filepath.Join(repoDir, ".git", "rexeditor", "turn.json")
}

func loadTurnState(repoDir string) (TurnState, error) {
	path := turnStatePath(repoDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return TurnState{}, nil
		}
		return TurnState{}, fmt.Errorf("reading turn state %q: %w", path, err)
	}

	var state TurnState
	if err := json.Unmarshal(data, &state); err != nil {
		return TurnState{}, fmt.Errorf("parsing turn state %q: %w", path, err)
	}
	return state, nil
}

func saveTurnState(repoDir string, state TurnState) error {
	path := turnStatePath(repoDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating turn state dir: %w", err)
	}

	payload, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling turn state: %w", err)
	}
	payload = append(payload, '\n')

	_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:    path,
		Content: payload,
		Actor:   "snapshot",
	})
	if err != nil {
		return fmt.Errorf("saving turn state: %w", err)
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
