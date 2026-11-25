package snapshot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRevertHunkAndFile(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	ctx := context.Background()

	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")

	initial := strings.Join([]string{
		"line 1",
		"line 2",
		"line 3",
		"line 4",
		"line 5",
		"line 6",
		"line 7",
		"line 8",
		"line 9",
		"line 10",
		"line 11",
		"line 12",
		"",
	}, "\n")

	target := filepath.Join(repo, "demo.txt")
	if err := os.WriteFile(target, []byte(initial), 0o644); err != nil {
		t.Fatalf("writing demo.txt: %v", err)
	}
	mustGit(t, repo, "add", "demo.txt")
	mustGit(t, repo, "commit", "-m", "init")

	// Modify two separate hunks: line 1 and line 12.
	modified := strings.Replace(initial, "line 1\n", "line 1 CHANGED\n", 1)
	modified = strings.Replace(modified, "line 12\n", "line 12 CHANGED\n", 1)
	if err := os.WriteFile(target, []byte(modified), 0o644); err != nil {
		t.Fatalf("modifying demo.txt: %v", err)
	}

	summary, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	if err != nil {
		t.Fatalf("ComputeDiff failed: %v", err)
	}
	if len(summary.Files) != 1 || len(summary.Files[0].Hunks) != 2 {
		t.Fatalf("expected 1 file with 2 hunks, got %+v", summary.Files)
	}

	// Revert only hunk 0 (line 1), leaving hunk 1 (line 12) intact.
	if err := RevertHunk(ctx, repo, summary.Files[0], 0); err != nil {
		t.Fatalf("RevertHunk failed: %v", err)
	}

	afterHunk, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("reading demo.txt: %v", err)
	}
	text := string(afterHunk)
	if strings.Contains(text, "line 1 CHANGED") {
		t.Fatalf("expected hunk 0 to be reverted, got:\n%s", text)
	}
	if !strings.Contains(text, "line 12 CHANGED") {
		t.Fatalf("expected hunk 1 to remain intact, got:\n%s", text)
	}

	// Revert entire file back to BaseRef.
	if err := RevertFile(ctx, repo, summary.BaseRef, summary.Files[0]); err != nil {
		t.Fatalf("RevertFile failed: %v", err)
	}

	afterFile, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("reading demo.txt after RevertFile: %v", err)
	}
	if string(afterFile) != initial {
		t.Fatalf("expected full revert to initial content, got:\n%s", string(afterFile))
	}
}
