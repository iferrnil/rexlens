// Package snapshot captures worktree git trees via a temporary GIT_INDEX_FILE
// (without touching the user's real staging area) and computes scoped diffs.
package snapshot

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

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
	Additions int      `json:"additions"`
	Deletions int      `json:"deletions"`
}

// DiffSummary is the top-level JSON payload emitted by `rexeditor diff`.
type DiffSummary struct {
	Scope      Scope        `json:"scope"`
	TotalFiles int          `json:"totalFiles"`
	Truncated  bool         `json:"truncated,omitempty"`
	Files      []FileChange `json:"files"`
}

// ComputeDiff calculates changed files for the requested scope.
// Phase 1 scaffold: currently parses `git status --porcelain -z` as a baseline;
// Last Turn tree-to-tree diff and patch/hunk parsing will build on top of this.
func ComputeDiff(ctx context.Context, repoDir string, scope Scope) (DiffSummary, error) {
	switch scope {
	case ScopeLastTurn, ScopeUncommitted, ScopeBranch:
	default:
		return DiffSummary{}, fmt.Errorf("unsupported diff scope %q", scope)
	}

	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "status", "--porcelain", "-z")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return DiffSummary{}, fmt.Errorf("running git status (%s): %w", strings.TrimSpace(stderr.String()), err)
	}

	files := parsePorcelainZ(stdout.Bytes())

	return DiffSummary{
		Scope:      scope,
		TotalFiles: len(files),
		Files:      files,
	}, nil
}

func parsePorcelainZ(raw []byte) []FileChange {
	files := []FileChange{}
	if len(raw) == 0 {
		return files
	}

	records := bytes.Split(raw, []byte{0})
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 4 {
			continue
		}

		status := strings.TrimSpace(string(rec[:2]))
		path := string(rec[3:])
		var oldPath string

		if strings.ContainsAny(status, "RC") && i+1 < len(records) {
			i++
			oldPath = string(records[i])
		}

		files = append(files, FileChange{
			Path:    path,
			OldPath: oldPath,
			Status:  status,
			Kind:    KindFile,
		})
	}

	return files
}
