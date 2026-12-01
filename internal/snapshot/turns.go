package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lang/rexlens/internal/fsatomic"
)

const maxTurnHistory = 50

// CaptureTree snapshots the entire working tree (tracked + untracked, honoring .gitignore)
// into a Git tree object using a temporary GIT_INDEX_FILE, never modifying the real index.
func CaptureTree(ctx context.Context, repoDir string) (string, error) {
	return captureTree(ctx, resolveRepoContext(ctx, repoDir))
}

func captureTree(ctx context.Context, rc repoContext) (string, error) {
	if statusBytes, err := runGitBytes(ctx, rc.root, nil, "status", "--porcelain=v1", "-z", "-unormal"); err == nil && len(statusBytes) == 0 {
		return resolveHeadOrEmpty(ctx, rc.root), nil
	}
	tmpDir, err := os.MkdirTemp("", "rexlens-index-*")
	if err != nil {
		return "", fmt.Errorf("creating temp git index dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	tmpIndex := filepath.Join(tmpDir, "index")

	// Seed the temp index from the real .git/index stat cache (read-only) so git add -A
	// skips re-hashing unchanged files; preserve its mtime so Git's racy-git check still
	// re-hashes files modified within the same second as the real index.
	realIndex := filepath.Join(rc.gitDir, "index")
	if src, openErr := os.Open(realIndex); openErr == nil {
		srcInfo, statErr := src.Stat()
		dst, dstErr := os.OpenFile(tmpIndex, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if dstErr == nil {
			_, cpErr := io.Copy(dst, src)
			closeErr := dst.Close()
			if cpErr != nil || closeErr != nil || statErr != nil || os.Chtimes(tmpIndex, srcInfo.ModTime(), srcInfo.ModTime()) != nil {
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

func mutateTurnHistory(ctx context.Context, stateDir string, mutate func(hist *TurnHistory) (TurnRecord, error)) (TurnRecord, error) {
	var rec TurnRecord
	lockPath := filepath.Join(stateDir, "turns.json.lock")
	err := fsatomic.WithLockContext(ctx, lockPath, func() error {
		hist, loadErr := loadTurnHistoryFrom(stateDir)
		if loadErr != nil {
			return loadErr
		}
		nextRec, fnErr := mutate(&hist)
		if fnErr != nil {
			return fnErr
		}
		if len(hist.Turns) > maxTurnHistory {
			hist.Turns = hist.Turns[len(hist.Turns)-maxTurnHistory:]
		}
		rec = nextRec
		return saveTurnHistoryTo(stateDir, hist)
	})
	if err != nil {
		return TurnRecord{}, err
	}
	return rec, nil
}

// RecordTurnStart appends a new turn baseline snapshot to <git-dir>/rexlens/turns.json under a file lock.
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

	return mutateTurnHistory(ctx, rc.stateDir, func(hist *TurnHistory) (TurnRecord, error) {
		now := time.Now().UTC()
		if n := len(hist.Turns); n > 0 && hist.Turns[n-1].EndTree == "" {
			hist.Turns[n-1].EndTree = tree
			hist.Turns[n-1].EndedAt = now
		}

		nextIdx := 1
		if n := len(hist.Turns); n > 0 {
			nextIdx = hist.Turns[n-1].Index + 1
		}

		rec := TurnRecord{
			Index:     nextIdx,
			Agent:     agentName,
			StartTree: tree,
			StartedAt: now,
		}
		hist.Turns = append(hist.Turns, rec)
		return rec, nil
	})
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

	return mutateTurnHistory(ctx, rc.stateDir, func(hist *TurnHistory) (TurnRecord, error) {
		now := time.Now().UTC()
		if n := len(hist.Turns); n > 0 && hist.Turns[n-1].EndTree == "" {
			hist.Turns[n-1].EndTree = endTree
			hist.Turns[n-1].EndedAt = now
			if hist.Turns[n-1].Agent == "" && agentName != "" {
				hist.Turns[n-1].Agent = agentName
			}
			return hist.Turns[n-1], nil
		}

		startTree := resolveHeadOrEmpty(ctx, rc.root)
		nextIdx := 1
		if n := len(hist.Turns); n > 0 {
			if hist.Turns[n-1].EndTree != "" && gitTreeExists(ctx, rc.root, hist.Turns[n-1].EndTree) {
				startTree = hist.Turns[n-1].EndTree
			}
			nextIdx = hist.Turns[n-1].Index + 1
		}

		rec := TurnRecord{
			Index:     nextIdx,
			Agent:     agentName,
			StartTree: startTree,
			EndTree:   endTree,
			StartedAt: now,
			EndedAt:   now,
		}
		hist.Turns = append(hist.Turns, rec)
		return rec, nil
	})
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

func saveTurnHistoryTo(stateDir string, hist TurnHistory) error {
	path := filepath.Join(stateDir, "turns.json")
	if err := fsatomic.WriteJSON(path, hist); err != nil {
		return fmt.Errorf("saving turn history: %w", err)
	}
	return nil
}

// ComputeTurnDiff computes the diff for a specific 0-based turn index in TurnHistory.
func ComputeTurnDiff(ctx context.Context, repoDir string, turnPos int) (DiffSummary, error) {
	rc := resolveRepoContext(ctx, repoDir)
	hist, err := loadTurnHistoryFrom(rc.stateDir)
	if err != nil {
		return DiffSummary{}, err
	}
	return computeTurnDiff(ctx, rc.root, hist, turnPos)
}

func computeTurnDiff(ctx context.Context, root string, hist TurnHistory, turnPos int) (DiffSummary, error) {
	if len(hist.Turns) == 0 {
		return diffWorktreeAgainstBase(ctx, root, ScopeUncommitted, resolveHeadOrEmpty(ctx, root), "")
	}
	turnPos = max(0, min(turnPos, len(hist.Turns)-1))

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
