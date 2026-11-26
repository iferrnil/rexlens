package snapshot

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestComputeTurnDiffLatestTurnWritesZeroLooseObjects(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	git("init")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package main\nfunc a() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-m", "init")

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

	countObjects := func() int {
		n := 0
		_ = filepath.WalkDir(filepath.Join(repo, ".git", "objects"), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				n++
			}
			return nil
		})
		return n
	}

	before := countObjects()
	sum, err := ComputeTurnDiff(context.Background(), repo, 0)
	if err != nil {
		t.Fatalf("ComputeTurnDiff failed: %v", err)
	}
	after := countObjects()

	if after != before {
		t.Fatalf("expected ComputeTurnDiff on latest turn to create zero loose git objects, before=%d after=%d", before, after)
	}
	if sum.TotalFiles != 2 || sum.HeadRef != "WORKTREE" {
		t.Fatalf("expected 2 changed files against WORKTREE, got files=%d headRef=%q", sum.TotalFiles, sum.HeadRef)
	}
}
