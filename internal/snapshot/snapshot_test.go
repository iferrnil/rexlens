package snapshot

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

	commits := ListCommits(ctx, repo, 10)
	if len(commits) != 1 {
		t.Fatalf("expected 1 commit, got %+v", commits)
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
	if summary.Branch != "feat/demo" || summary.BaseName != "main" {
		t.Fatalf("expected Branch=feat/demo BaseName=main, got Branch=%q BaseName=%q", summary.Branch, summary.BaseName)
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

func initTestRepo(t *testing.T, files map[string]string) (string, func(args ...string) string) {
	t.Helper()
	repo := t.TempDir()
	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if len(files) > 0 {
		mustGit(t, repo, "add", "-A")
		mustGit(t, repo, "commit", "-m", "init")
	}
	return repo, func(args ...string) string {
		t.Helper()
		return mustGit(t, repo, args...)
	}
}

func countLooseObjects(repo string) int {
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

func TestWorktreeDiffZeroLooseObjectsAndUntrackedFiles(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo, git := initTestRepo(t, map[string]string{
		"keep.go":  "package main\n\nconst a = 1\n",
		"gone.txt": "bye\n",
	})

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

	objectsBefore := countLooseObjects(repo)

	summary, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	if err != nil {
		t.Fatalf("ComputeDiff(ScopeUncommitted) failed: %v", err)
	}

	objectsAfter := countLooseObjects(repo)
	if objectsAfter != objectsBefore {
		t.Fatalf("expected ScopeUncommitted to create 0 loose git objects, before=%d after=%d", objectsBefore, objectsAfter)
	}

	// Staging area should still only contain staged.go (not keep.go, gone.txt, or untracked files).
	staged := strings.TrimSpace(git("diff", "--cached", "--name-only"))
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

func TestComputeBranchDiffOverrideListRefsRangeAndStdin(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	ctx := context.Background()

	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")

	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "app.go")
	mustGit(t, repo, "commit", "-m", "main init")

	mustGit(t, repo, "checkout", "-b", "develop")
	if err := os.WriteFile(filepath.Join(repo, "dev.go"), []byte("package main\n\nfunc Dev() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "dev.go")
	mustGit(t, repo, "commit", "-m", "dev base")

	mustGit(t, repo, "checkout", "-b", "feat/work")
	if err := os.WriteFile(filepath.Join(repo, "feat.go"), []byte("package main\n\nfunc Feat() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "feat.go")
	mustGit(t, repo, "commit", "-m", "feat work")

	// Explicit branch base override (`develop`) excludes dev.go and shows only feat.go.
	devDiff, err := ComputeBranchDiff(ctx, repo, "develop")
	if err != nil {
		t.Fatalf("ComputeBranchDiff(develop) failed: %v", err)
	}
	if devDiff.Label != "feat/work → develop (1 commit)" {
		t.Fatalf("unexpected label %q", devDiff.Label)
	}
	if devDiff.Branch != "feat/work" || devDiff.BaseName != "develop" {
		t.Fatalf("expected Branch=feat/work BaseName=develop, got Branch=%q BaseName=%q", devDiff.Branch, devDiff.BaseName)
	}
	if len(devDiff.Files) != 1 || devDiff.Files[0].Path != "feat.go" {
		t.Fatalf("expected only feat.go vs develop, got %+v", devDiff.Files)
	}

	// ListBranchRefs excludes current branch (feat/work) and promotes main/develop.
	refs, err := ListBranchRefs(ctx, repo)
	if err != nil {
		t.Fatalf("ListBranchRefs failed: %v", err)
	}
	if len(refs) < 2 || refs[0] != "main" || refs[1] != "develop" {
		t.Fatalf("expected main and develop promoted first, got %v", refs)
	}
	for _, r := range refs {
		if r == "feat/work" {
			t.Fatalf("expected current branch excluded from ListBranchRefs, got %v", refs)
		}
	}

	// Range diff: double-dot, triple-dot, single-ref.
	rangeSummary, err := ComputeRangeDiff(ctx, repo, "main..feat/work")
	if err != nil {
		t.Fatalf("ComputeRangeDiff(main..feat/work) failed: %v", err)
	}
	if rangeSummary.Scope != ScopeRange || rangeSummary.Label != "main..feat/work" {
		t.Fatalf("unexpected range summary metadata: %+v", rangeSummary)
	}
	if len(rangeSummary.Files) != 2 {
		t.Fatalf("expected 2 files in main..feat/work, got %d", len(rangeSummary.Files))
	}

	tripleSummary, err := ComputeRangeDiff(ctx, repo, "develop...HEAD")
	if err != nil {
		t.Fatalf("ComputeRangeDiff(develop...HEAD) failed: %v", err)
	}
	if len(tripleSummary.Files) != 1 || tripleSummary.Files[0].Path != "feat.go" {
		t.Fatalf("expected feat.go in develop...HEAD, got %+v", tripleSummary.Files)
	}

	singleSummary, err := ComputeRangeDiff(ctx, repo, "develop")
	if err != nil {
		t.Fatalf("ComputeRangeDiff(develop) failed: %v", err)
	}
	if singleSummary.Label != "develop..HEAD" || len(singleSummary.Files) != 1 {
		t.Fatalf("unexpected single-ref range summary: %+v", singleSummary)
	}

	if _, err := ComputeRangeDiff(ctx, repo, "-badref"); err == nil {
		t.Fatal("expected error for invalid leading-dash ref")
	}

	// Stdin unified diff stream parsing.
	rawDiff := `diff --git a/b.go b/b.go
index 1111111..2222222 100644
--- a/b.go
+++ b/b.go
@@ -1 +1 @@
-old
+new
diff --git a/a.go b/a.go
new file mode 100644
--- /dev/null
+++ b/a.go
@@ -0,0 +1 @@
+hello
`
	stdinSum, err := ParseDiffStream(strings.NewReader(rawDiff), "gh pr diff #42")
	if err != nil {
		t.Fatalf("ParseDiffStream failed: %v", err)
	}
	if stdinSum.Scope != ScopeStdin || stdinSum.Label != "gh pr diff #42" {
		t.Fatalf("unexpected stdin summary metadata: %+v", stdinSum)
	}
	if stdinSum.TotalFiles != 2 || stdinSum.Files[0].Path != "a.go" || stdinSum.Files[1].Path != "b.go" {
		t.Fatalf("expected sorted files [a.go b.go], got %+v", stdinSum.Files)
	}
	if stdinSum.TotalAdditions != 2 || stdinSum.TotalDeletions != 1 {
		t.Fatalf("unexpected totals +%d -%d", stdinSum.TotalAdditions, stdinSum.TotalDeletions)
	}
}

func TestResolveBranchBasePrefersUpstreamWhenOnMain(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	base := t.TempDir()
	remote := filepath.Join(base, "origin.git")
	repo := filepath.Join(base, "local")

	mustGit(t, base, "init", "--bare", remote)
	mustGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
	mustGit(t, base, "clone", remote, repo)
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")
	mustGit(t, repo, "checkout", "-b", "main")

	appPath := filepath.Join(repo, "app.go")
	if err := os.WriteFile(appPath, []byte("package main\n\nconst v = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "app.go")
	mustGit(t, repo, "commit", "-m", "initial")
	mustGit(t, repo, "push", "-u", "origin", "main")
	mustGit(t, repo, "remote", "set-head", "origin", "main")

	// Local commit on main ahead of origin/main should show 1 commit ahead on 3:Branch.
	if err := os.WriteFile(appPath, []byte("package main\n\nconst v = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "app.go")
	mustGit(t, repo, "commit", "-m", "local ahead on main")

	mainSummary, err := ComputeDiff(ctx, repo, ScopeBranch)
	if err != nil {
		t.Fatalf("ComputeDiff(ScopeBranch) on main failed: %v", err)
	}
	if mainSummary.Label != "main → origin/main (1 commit)" {
		t.Fatalf("expected 'main → origin/main (1 commit)', got %q", mainSummary.Label)
	}
	if mainSummary.TotalFiles != 1 || mainSummary.Files[0].Path != "app.go" {
		t.Fatalf("expected app.go in main→origin/main diff, got %+v", mainSummary.Files)
	}

	// Feature branch pushed to its own upstream should still compare against main, not origin/feat/work.
	mustGit(t, repo, "checkout", "-b", "feat/work")
	featPath := filepath.Join(repo, "feat.go")
	if err := os.WriteFile(featPath, []byte("package main\n\nconst f = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "feat.go")
	mustGit(t, repo, "commit", "-m", "feat commit")
	mustGit(t, repo, "push", "-u", "origin", "feat/work")

	featSummary, err := ComputeDiff(ctx, repo, ScopeBranch)
	if err != nil {
		t.Fatalf("ComputeDiff(ScopeBranch) on feat/work failed: %v", err)
	}
	if featSummary.Label != "feat/work → main (1 commit)" {
		t.Fatalf("expected 'feat/work → main (1 commit)', got %q", featSummary.Label)
	}
	if featSummary.TotalFiles != 1 || featSummary.Files[0].Path != "feat.go" {
		t.Fatalf("expected feat.go in feat/work→main diff, got %+v", featSummary.Files)
	}
}

func TestCaptureTreeCleanWorktreeFastPath(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo, git := initTestRepo(t, nil)

	// Unborn repo fast path returns empty tree.
	unbornTree, err := CaptureTree(ctx, repo)
	if err != nil {
		t.Fatalf("CaptureTree on unborn repo failed: %v", err)
	}
	if unbornTree != emptyTreeHash {
		t.Fatalf("expected emptyTreeHash %s, got %s", emptyTreeHash, unbornTree)
	}

	// Clean committed repo fast path matches HEAD^{tree}.
	filePath := filepath.Join(repo, "main.go")
	if err := os.WriteFile(filePath, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "main.go")
	git("commit", "-m", "init")

	headTree := strings.TrimSpace(git("rev-parse", "HEAD^{tree}"))
	cleanTree, err := CaptureTree(ctx, repo)
	if err != nil {
		t.Fatalf("CaptureTree on clean repo failed: %v", err)
	}
	if cleanTree != headTree {
		t.Fatalf("expected clean tree %s, got %s", headTree, cleanTree)
	}

	// Dirty worktree falls back to full capture without touching the real index.
	if err := os.WriteFile(filepath.Join(repo, "extra.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirtyTree, err := CaptureTree(ctx, repo)
	if err != nil {
		t.Fatalf("CaptureTree on dirty repo failed: %v", err)
	}
	if dirtyTree == headTree || dirtyTree == "" {
		t.Fatalf("expected distinct non-empty tree for dirty repo, got %q", dirtyTree)
	}
	if staged := strings.TrimSpace(git("diff", "--cached", "--name-only")); staged != "" {
		t.Fatalf("expected real index untouched, got staged %q", staged)
	}
}

func TestComputeTurnDiffLatestTurnWritesZeroLooseObjects(t *testing.T) {
	t.Parallel()

	repo, _ := initTestRepo(t, map[string]string{
		"a.go": "package main\nfunc a() {}\n",
	})
	if _, err := RecordTurnStart(context.Background(), repo, "agy"); err != nil {
		t.Fatal(err)
	}

	// Modify tracked file and add an untracked file after turn start.
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package main\nfunc a() { _ = 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := countLooseObjects(repo)
	sum, err := ComputeTurnDiff(context.Background(), repo, 0)
	if err != nil {
		t.Fatalf("ComputeTurnDiff failed: %v", err)
	}
	after := countLooseObjects(repo)
	if after != before {
		t.Fatalf("expected ComputeTurnDiff on latest turn to create zero loose git objects, before=%d after=%d", before, after)
	}
	if sum.TotalFiles != 2 || sum.HeadRef != "WORKTREE" {
		t.Fatalf("expected 2 changed files against WORKTREE, got files=%d headRef=%q", sum.TotalFiles, sum.HeadRef)
	}
}

func TestComputeUncommittedDiffStagedAndUnstagedIsolation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	if NormalizeChangesFilter("") != ChangesAll || NormalizeChangesFilter("bogus") != ChangesAll {
		t.Fatalf("expected empty/unknown ChangesFilter to normalize to ChangesAll")
	}
	if NextChangesFilter(ChangesAll) != ChangesStaged || NextChangesFilter(ChangesStaged) != ChangesUnstaged || NextChangesFilter(ChangesUnstaged) != ChangesAll {
		t.Fatalf("unexpected NextChangesFilter cycle")
	}
	if f, ok := ParseChangesFilter(" STAGED "); !ok || f != ChangesStaged {
		t.Fatalf("expected ParseChangesFilter(STAGED), got %q ok=%v", f, ok)
	}
	if _, ok := ParseChangesFilter("unknown"); ok {
		t.Fatalf("expected ParseChangesFilter(unknown) false")
	}

	// Unborn repo with a staged file works cleanly in ChangesStaged.
	unbornRepo, unbornGit := initTestRepo(t, nil)
	if err := os.WriteFile(filepath.Join(unbornRepo, "init.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unbornGit("add", "init.go")
	unbornStaged, err := ComputeUncommittedDiff(ctx, unbornRepo, ChangesStaged)
	if err != nil {
		t.Fatalf("ComputeUncommittedDiff(ChangesStaged) on unborn repo failed: %v", err)
	}
	if unbornStaged.TotalFiles != 1 || unbornStaged.Files[0].Path != "init.go" || unbornStaged.HeadRef != "INDEX" {
		t.Fatalf("unexpected unborn staged diff: %+v", unbornStaged)
	}

	// Repo with mixed staged + unstaged edits in the same file, staged-only file, and untracked file.
	repo, git := initTestRepo(t, map[string]string{
		"mix.go": "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\n",
	})

	// Stage change to line 2 + new file staged_only.go.
	if err := os.WriteFile(filepath.Join(repo, "mix.go"), []byte("line1\nstaged2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "staged_only.go"), []byte("package main\n// staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "mix.go", "staged_only.go")

	// Add unstaged change to line 9 and an untracked file.
	if err := os.WriteFile(filepath.Join(repo, "mix.go"), []byte("line1\nstaged2\nline3\nline4\nline5\nline6\nline7\nline8\nunstaged9\nline10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	allSum, err := ComputeUncommittedDiff(ctx, repo, ChangesAll)
	if err != nil || allSum.TotalFiles != 3 {
		t.Fatalf("expected ChangesAll with 3 files, got %d (err=%v)", allSum.TotalFiles, err)
	}

	stagedSum, err := ComputeUncommittedDiff(ctx, repo, ChangesStaged)
	if err != nil {
		t.Fatalf("ComputeUncommittedDiff(ChangesStaged) failed: %v", err)
	}
	if stagedSum.Label != "staged" || stagedSum.HeadRef != "INDEX" || stagedSum.TotalFiles != 2 {
		t.Fatalf("unexpected ChangesStaged summary: label=%q head=%q files=%d", stagedSum.Label, stagedSum.HeadRef, stagedSum.TotalFiles)
	}
	if slices.Contains(stagedSum.AllFiles, "untracked.go") {
		t.Fatalf("expected ChangesStaged AllFiles to exclude untracked worktree files, got %v", stagedSum.AllFiles)
	}
	var stagedMix string
	for _, h := range stagedSum.Files[0].Hunks {
		for _, dl := range h.Lines {
			stagedMix += dl.Text + "\n"
		}
	}
	if !strings.Contains(stagedMix, "staged2") || strings.Contains(stagedMix, "unstaged9") {
		t.Fatalf("expected staged diff of mix.go to contain only staged2, got:\n%s", stagedMix)
	}

	// ReadIndexFilePreview reads the staged index version (line9, not unstaged9).
	idxLines, isBin, isTrunc, err := ReadIndexFilePreview(ctx, repo, "mix.go")
	if err != nil || isBin || isTrunc || !slices.Contains(idxLines, "staged2") || slices.Contains(idxLines, "unstaged9") {
		t.Fatalf("expected ReadIndexFilePreview to read index version only, lines=%v err=%v", idxLines, err)
	}

	unstagedSum, err := ComputeUncommittedDiff(ctx, repo, ChangesUnstaged)
	if err != nil {
		t.Fatalf("ComputeUncommittedDiff(ChangesUnstaged) failed: %v", err)
	}
	if unstagedSum.Label != "unstaged" || unstagedSum.BaseRef != "INDEX" || unstagedSum.HeadRef != "WORKTREE" || unstagedSum.TotalFiles != 2 {
		t.Fatalf("unexpected ChangesUnstaged summary: label=%q base=%q head=%q files=%d", unstagedSum.Label, unstagedSum.BaseRef, unstagedSum.HeadRef, unstagedSum.TotalFiles)
	}
	var unstagedMix string
	for _, h := range unstagedSum.Files[0].Hunks {
		for _, dl := range h.Lines {
			unstagedMix += dl.Text + "\n"
		}
	}
	if !strings.Contains(unstagedMix, "unstaged9") || strings.Contains(unstagedMix, "+staged2") {
		t.Fatalf("expected unstaged diff of mix.go to contain only unstaged9, got:\n%s", unstagedMix)
	}

	// ComputeFingerprint detects index-only updates (e.g. partial staging / re-staging).
	fpBefore := ComputeFingerprint(ctx, repo)
	git("add", "mix.go")
	fpAfter := ComputeFingerprint(ctx, repo)
	if fpBefore == fpAfter {
		t.Fatalf("expected ComputeFingerprint to change after updating .git/index")
	}

	// Modified symlink (120000) and submodule (160000) without mode change are classified from `index` mode.
	modeDiff := strings.Join([]string{
		"diff --git a/link b/link",
		"index 1111111..2222222 120000",
		"--- a/link",
		"+++ b/link",
		"@@ -1 +1 @@",
		"-old-target",
		"+new-target",
		"diff --git a/sub b/sub",
		"index 3333333..4444444 160000",
		"--- a/sub",
		"+++ b/sub",
		"@@ -1 +1 @@",
		"-Subproject commit 3333333",
		"+Subproject commit 4444444",
	}, "\n")
	parsedModes := ParseUnifiedDiff(modeDiff)
	if len(parsedModes) != 2 || parsedModes[0].Kind != KindSymlink || parsedModes[1].Kind != KindSubmodule {
		t.Fatalf("expected symlink and submodule kinds parsed from index mode, got %+v", parsedModes)
	}
}

func TestRevertHunkPreservesMixedCRLFLFEndings(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// 1. Predominantly CRLF file with an untouched LF line at the bottom: reverting top hunk preserves the LF line.
	origMixed := "a1\r\na2\r\na3\r\na4\r\na5\r\nkeep-lf\n"
	repo, _ := initTestRepo(t, map[string]string{"mixed.txt": origMixed})
	edited := "a1-changed\r\na2\r\na3\r\na4\r\na5\r\nkeep-lf\n"
	if err := os.WriteFile(filepath.Join(repo, "mixed.txt"), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	if err != nil || len(sum.Files) != 1 || len(sum.Files[0].Hunks) != 1 {
		t.Fatalf("unexpected diff for mixed.txt: err=%v files=%+v", err, sum.Files)
	}
	if err := RevertHunk(ctx, repo, sum.Files[0], 0); err != nil {
		t.Fatalf("RevertHunk on mixed CRLF/LF file failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(repo, "mixed.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != origMixed {
		t.Fatalf("expected untouched LF line preserved after RevertHunk:\ngot:  %q\nwant: %q", string(got), origMixed)
	}

	// 2. Predominantly LF file where an edit introduced a CRLF line: RevertHunk still applies cleanly.
	origLF := "l1\nl2\nl3\nl4\nl5\n"
	repo2, _ := initTestRepo(t, map[string]string{"lf.txt": origLF})
	if err := os.WriteFile(filepath.Join(repo2, "lf.txt"), []byte("l1-crlf\r\nl2\nl3\nl4\nl5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum2, err := ComputeDiff(ctx, repo2, ScopeUncommitted)
	if err != nil || len(sum2.Files) != 1 || len(sum2.Files[0].Hunks) != 1 {
		t.Fatalf("unexpected diff for lf.txt: err=%v files=%+v", err, sum2.Files)
	}
	if err := RevertHunk(ctx, repo2, sum2.Files[0], 0); err != nil {
		t.Fatalf("RevertHunk on LF file with CRLF edit failed: %v", err)
	}
	got2, err := os.ReadFile(filepath.Join(repo2, "lf.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got2) != origLF {
		t.Fatalf("expected reverted LF file %q, got %q", origLF, string(got2))
	}
}
