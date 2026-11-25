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
