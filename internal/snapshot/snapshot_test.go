package snapshot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseUnifiedDiffAndWordSpans(t *testing.T) {
	t.Parallel()

	raw := strings.Join([]string{
		"diff --git a/main.go b/main.go",
		"index 1111111..2222222 100644",
		"--- a/main.go",
		"+++ b/main.go",
		"@@ -1,3 +1,3 @@ package main",
		" package main",
		"-const greeting = \"hello\"",
		"+const greeting = \"hello rex\"",
		" func main() {}",
		"diff --git a/img.png b/img.png",
		"new file mode 100644",
		"Binary files /dev/null and b/img.png differ",
	}, "\n")

	files := ParseUnifiedDiff(raw)
	if len(files) != 2 {
		t.Fatalf("expected 2 files, got %d", len(files))
	}

	f0 := files[0]
	if f0.Path != "main.go" || f0.Additions != 1 || f0.Deletions != 1 {
		t.Fatalf("unexpected file[0]: %+v", f0)
	}
	if len(f0.Hunks) != 1 || len(f0.Hunks[0].Lines) != 4 {
		t.Fatalf("unexpected hunks: %+v", f0.Hunks)
	}

	addLine := f0.Hunks[0].Lines[2]
	if addLine.Kind != LineAdd || len(addLine.Spans) == 0 {
		t.Fatalf("expected word spans on added line, got %+v", addLine)
	}

	foundChanged := false
	for _, sp := range addLine.Spans {
		if sp.Changed && strings.Contains(sp.Text, "rex") {
			foundChanged = true
		}
	}
	if !foundChanged {
		t.Fatalf("expected word span highlighting 'rex', got %+v", addLine.Spans)
	}

	f1 := files[1]
	if !f1.Binary || f1.Status != "A" {
		t.Fatalf("expected binary added file, got %+v", f1)
	}
}

func TestCaptureTreeAndLastTurnDoesNotTouchRealIndex(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	ctx := context.Background()

	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")

	fileA := filepath.Join(repo, "a.go")
	if err := os.WriteFile(fileA, []byte("package a\n\nconst v = 1\n"), 0o644); err != nil {
		t.Fatalf("writing a.go: %v", err)
	}
	mustGit(t, repo, "add", "a.go")
	mustGit(t, repo, "commit", "-m", "init")

	// Start turn snapshot.
	if _, err := RecordTurnStart(ctx, repo); err != nil {
		t.Fatalf("RecordTurnStart failed: %v", err)
	}

	// Modify tracked file and add an untracked file.
	if err := os.WriteFile(fileA, []byte("package a\n\nconst v = 2\n"), 0o644); err != nil {
		t.Fatalf("updating a.go: %v", err)
	}
	fileB := filepath.Join(repo, "b.go")
	if err := os.WriteFile(fileB, []byte("package b\n"), 0o644); err != nil {
		t.Fatalf("writing b.go: %v", err)
	}

	summary, err := ComputeDiff(ctx, repo, ScopeLastTurn)
	if err != nil {
		t.Fatalf("ComputeDiff failed: %v", err)
	}
	if summary.TotalFiles != 2 {
		t.Fatalf("expected 2 changed files (a.go + untracked b.go), got %d: %+v", summary.TotalFiles, summary.Files)
	}

	// Verify user's real staging area is completely untouched.
	staged := mustGit(t, repo, "diff", "--cached", "--name-only")
	if strings.TrimSpace(staged) != "" {
		t.Fatalf("expected real git index to remain untouched, got staged files: %q", staged)
	}

	// Verify multi-turn history & Commit Tree diff.
	if _, err := RecordTurnEnd(ctx, repo); err != nil {
		t.Fatalf("RecordTurnEnd failed: %v", err)
	}
	if _, err := RecordTurnStart(ctx, repo); err != nil {
		t.Fatalf("second RecordTurnStart failed: %v", err)
	}
	if err := os.WriteFile(fileB, []byte("package b\n\nconst x = 1\n"), 0o644); err != nil {
		t.Fatalf("updating b.go: %v", err)
	}
	if _, err := RecordTurnEnd(ctx, repo); err != nil {
		t.Fatalf("second RecordTurnEnd failed: %v", err)
	}

	hist, err := LoadTurnHistory(repo)
	if err != nil || len(hist.Turns) != 2 {
		t.Fatalf("expected 2 turns in history, got %+v (err=%v)", hist, err)
	}

	turn2Diff, err := ComputeTurnDiff(ctx, repo, 1)
	if err != nil || turn2Diff.TotalFiles != 1 || turn2Diff.Files[0].Path != "b.go" {
		t.Fatalf("expected turn 2 diff to contain only b.go, got %+v (err=%v)", turn2Diff, err)
	}

	commits, err := ListCommits(ctx, repo, 10)
	if err != nil || len(commits) != 1 {
		t.Fatalf("expected 1 commit, got %+v (err=%v)", commits, err)
	}
	commitDiff, err := ComputeCommitDiff(ctx, repo, commits[0].Hash)
	if err != nil || commitDiff.TotalFiles != 1 || commitDiff.Files[0].Path != "a.go" {
		t.Fatalf("expected commit diff to contain a.go, got %+v (err=%v)", commitDiff, err)
	}
}

func TestWorktreeStateIsolation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	base := t.TempDir()
	mainRepo := filepath.Join(base, "main-repo")
	wtRepo := filepath.Join(base, "wt-repo")

	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatalf("mkdir mainRepo: %v", err)
	}
	mustGit(t, mainRepo, "init", "-b", "main")
	mustGit(t, mainRepo, "config", "user.email", "test@example.com")
	mustGit(t, mainRepo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(mainRepo, "f.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write f.txt: %v", err)
	}
	mustGit(t, mainRepo, "add", "f.txt")
	mustGit(t, mainRepo, "commit", "-m", "init")
	mustGit(t, mainRepo, "worktree", "add", "-b", "feat-wt", wtRepo)

	// Main repo and worktree must resolve to completely separate state directories.
	mainState := StateDir(ctx, mainRepo)
	wtState := StateDir(ctx, wtRepo)
	if mainState == wtState {
		t.Fatalf("expected isolated state dirs for main vs worktree, both got %q", mainState)
	}

	// Recording turns inside the worktree must succeed (where .git is a file, not a dir).
	if _, err := RecordTurnStart(ctx, wtRepo, "agy"); err != nil {
		t.Fatalf("RecordTurnStart in worktree failed: %v", err)
	}
	hist, err := LoadTurnHistory(wtRepo)
	if err != nil || len(hist.Turns) != 1 || hist.Turns[0].Agent != "agy" {
		t.Fatalf("unexpected worktree turn history: %+v (err=%v)", hist, err)
	}
	mainHist, err := LoadTurnHistory(mainRepo)
	if err != nil || len(mainHist.Turns) != 0 {
		t.Fatalf("expected main repo turn history untouched, got %+v", mainHist)
	}

	// Verify ComputeFingerprint detects subsequent edits to an already-modified file.
	wtFile := filepath.Join(wtRepo, "f.txt")
	if err := os.WriteFile(wtFile, []byte("edit 1\n"), 0o644); err != nil {
		t.Fatalf("write edit 1: %v", err)
	}
	fp1 := ComputeFingerprint(ctx, wtRepo)
	if err := os.WriteFile(wtFile, []byte("edit 2 with more bytes\n"), 0o644); err != nil {
		t.Fatalf("write edit 2: %v", err)
	}
	fp2 := ComputeFingerprint(ctx, wtRepo)
	if fp1 == fp2 {
		t.Fatalf("expected ComputeFingerprint to change after second edit to already-modified file")
	}
}

func TestComputeBranchDiffSetsBaseLabel(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	ctx := context.Background()

	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")

	baseFile := filepath.Join(repo, "base.go")
	if err := os.WriteFile(baseFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write base.go: %v", err)
	}
	mustGit(t, repo, "add", "base.go")
	mustGit(t, repo, "commit", "-m", "base on main")

	// While directly on main, ScopeBranch clearly communicates 0 branch commits.
	onMainSummary, err := ComputeDiff(ctx, repo, ScopeBranch)
	if err != nil {
		t.Fatalf("ComputeDiff(ScopeBranch) on main failed: %v", err)
	}
	if !strings.Contains(onMainSummary.Label, "On main (0 branch commits") {
		t.Fatalf("expected clear on-main notice, got %q", onMainSummary.Label)
	}

	mustGit(t, repo, "checkout", "-b", "feat/demo")
	featFile := filepath.Join(repo, "feat.go")
	if err := os.WriteFile(featFile, []byte("package feat\n\nfunc Hello() {}\n"), 0o644); err != nil {
		t.Fatalf("write feat.go: %v", err)
	}
	mustGit(t, repo, "add", "feat.go")
	mustGit(t, repo, "commit", "-m", "add feat")

	summary, err := ComputeDiff(ctx, repo, ScopeBranch)
	if err != nil {
		t.Fatalf("ComputeDiff(ScopeBranch) failed: %v", err)
	}
	if summary.Scope != ScopeBranch {
		t.Fatalf("expected ScopeBranch, got %s", summary.Scope)
	}
	if summary.Label != "feat/demo → main (1 commit)" {
		t.Fatalf("expected Label 'feat/demo → main (1 commit)', got %q", summary.Label)
	}
	if summary.TotalFiles != 1 || summary.Files[0].Path != "feat.go" {
		t.Fatalf("expected feat.go in branch diff, got %+v", summary.Files)
	}
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func TestWorktreeDiffZeroLooseObjectsAndUntrackedFiles(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	ctx := context.Background()

	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")

	if err := os.WriteFile(filepath.Join(repo, "keep.go"), []byte("package main\n\nconst a = 1\n"), 0o644); err != nil {
		t.Fatalf("write keep.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "gone.txt"), []byte("bye\n"), 0o644); err != nil {
		t.Fatalf("write gone.txt: %v", err)
	}
	mustGit(t, repo, "add", "keep.go", "gone.txt")
	mustGit(t, repo, "commit", "-m", "init")

	countLooseObjects := func() int {
		n := 0
		_ = filepath.WalkDir(filepath.Join(repo, ".git", "objects"), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(filepath.Join(repo, ".git", "objects"), p)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "pack/") || strings.HasPrefix(rel, "info/") {
				return nil
			}
			n++
			return nil
		})
		return n
	}

	// Modify tracked file, delete tracked file, stage a new file, and add untracked text/binary/empty files.
	if err := os.WriteFile(filepath.Join(repo, "keep.go"), []byte("package main\n\nconst a = 2\n"), 0o644); err != nil {
		t.Fatalf("modify keep.go: %v", err)
	}
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatalf("remove gone.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "staged.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write staged.go: %v", err)
	}
	mustGit(t, repo, "add", "staged.go")

	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatalf("write new.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "empty.txt"), []byte{}, 0o644); err != nil {
		t.Fatalf("write empty.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "bin.dat"), []byte{0x00, 0x01, 0x02}, 0o644); err != nil {
		t.Fatalf("write bin.dat: %v", err)
	}

	objectsBefore := countLooseObjects()

	summary, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	if err != nil {
		t.Fatalf("ComputeDiff(ScopeUncommitted) failed: %v", err)
	}

	objectsAfter := countLooseObjects()
	if objectsAfter != objectsBefore {
		t.Fatalf("expected ScopeUncommitted to create 0 loose git objects, before=%d after=%d", objectsBefore, objectsAfter)
	}

	// Staging area should still only contain staged.go (not keep.go, gone.txt, or untracked files).
	staged := strings.TrimSpace(mustGit(t, repo, "diff", "--cached", "--name-only"))
	if staged != "staged.go" {
		t.Fatalf("expected staging area untouched (only staged.go), got %q", staged)
	}

	byPath := make(map[string]FileChange, len(summary.Files))
	for _, f := range summary.Files {
		byPath[f.Path] = f
	}
	if len(byPath) != 6 {
		t.Fatalf("expected 6 changed files, got %d: %+v", len(byPath), summary.Files)
	}
	if byPath["keep.go"].Status != "M" || byPath["gone.txt"].Status != "D" || byPath["staged.go"].Status != "A" {
		t.Fatalf("unexpected tracked file statuses: keep=%+v gone=%+v staged=%+v", byPath["keep.go"], byPath["gone.txt"], byPath["staged.go"])
	}
	if nf := byPath["new.txt"]; nf.Status != "A" || nf.Additions != 2 || len(nf.Hunks) != 1 || len(nf.Hunks[0].Lines) != 2 {
		t.Fatalf("unexpected untracked text file: %+v", nf)
	}
	if ef := byPath["empty.txt"]; ef.Status != "A" || ef.Additions != 0 || len(ef.Hunks) != 0 {
		t.Fatalf("unexpected empty untracked file: %+v", ef)
	}
	if bf := byPath["bin.dat"]; bf.Status != "A" || !bf.Binary {
		t.Fatalf("unexpected binary untracked file: %+v", bf)
	}
}
