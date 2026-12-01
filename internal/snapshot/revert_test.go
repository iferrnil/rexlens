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

func TestRevertFileTypechangeSymlinkAndSubmoduleAndHunkGuards(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	ctx := context.Background()

	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")

	regPath := filepath.Join(repo, "reg.txt")
	if err := os.WriteFile(regPath, []byte("original regular file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symPath := filepath.Join(repo, "link.txt")
	if err := os.Symlink("reg.txt", symPath); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "reg.txt", "link.txt")
	mustGit(t, repo, "commit", "-m", "init")

	// 1. Replace regular file with a symlink on disk; RevertFile must restore regular file, not a symlink.
	if err := os.Remove(regPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("link.txt", regPath); err != nil {
		t.Fatal(err)
	}
	// 2. Replace symlink with a regular file on disk; RevertFile must restore symlink atomically.
	if err := os.Remove(symPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(symPath, []byte("now regular\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	summary, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	if err != nil {
		t.Fatalf("ComputeDiff failed: %v", err)
	}
	if len(summary.Files) != 2 {
		t.Fatalf("expected 2 coalesced typechange files, got %d (%+v)", len(summary.Files), summary.Files)
	}
	var regChange, symChange FileChange
	for _, f := range summary.Files {
		switch f.Path {
		case "reg.txt":
			regChange = f
		case "link.txt":
			symChange = f
		}
	}
	if regChange.Status != "T" || regChange.OldKind != KindFile || regChange.Kind != KindSymlink {
		t.Fatalf("expected reg.txt typechange file->symlink, got %+v", regChange)
	}
	if symChange.Status != "T" || symChange.OldKind != KindSymlink || symChange.Kind != KindFile {
		t.Fatalf("expected link.txt typechange symlink->file, got %+v", symChange)
	}
	if err := RevertFile(ctx, repo, summary.BaseRef, regChange); err != nil {
		t.Fatalf("RevertFile reg.txt typechange failed: %v", err)
	}
	regInfo, err := os.Lstat(regPath)
	if err != nil {
		t.Fatalf("Lstat reg.txt after revert failed: %v", err)
	}
	if regInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected reg.txt restored as regular file, got mode=%v", regInfo.Mode())
	}
	if data, err := os.ReadFile(regPath); err != nil || string(data) != "original regular file\n" {
		t.Fatalf("unexpected reg.txt content after revert: %q err=%v", string(data), err)
	}

	if err := RevertFile(ctx, repo, summary.BaseRef, symChange); err != nil {
		t.Fatalf("RevertFile link.txt typechange failed: %v", err)
	}
	symInfo, err := os.Lstat(symPath)
	if err != nil {
		t.Fatalf("Lstat link.txt after revert failed: %v", err)
	}
	if symInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected link.txt restored as symlink, got mode=%v", symInfo.Mode())
	}
	if target, err := os.Readlink(symPath); err != nil || target != "reg.txt" {
		t.Fatalf("unexpected symlink target after revert: %q err=%v", target, err)
	}

	// 3. RevertHunk guards for A/D/T/symlink/submodule and RevertFile guard for submodule.
	dummyHunk := []Hunk{{Header: "@@ -1 +1 @@", Lines: []DiffLine{{Kind: LineAdd, NewLine: 1, Text: "x"}}}}
	for _, tc := range []FileChange{
		{Path: "add.go", Status: "A", Kind: KindFile, Hunks: dummyHunk},
		{Path: "del.go", Status: "D", Kind: KindFile, Hunks: dummyHunk},
		{Path: "type.txt", Status: "T", Kind: KindFile, OldKind: KindSymlink, Hunks: dummyHunk},
		{Path: "link.txt", Status: "M", Kind: KindSymlink, Hunks: dummyHunk},
		{Path: "submod", Status: "M", Kind: KindSubmodule, Hunks: dummyHunk},
	} {
		if err := RevertHunk(ctx, repo, tc, 0); err == nil {
			t.Fatalf("expected RevertHunk to reject %+v", tc)
		}
	}
	if err := RevertFile(ctx, repo, "HEAD", FileChange{Path: "submod", Status: "M", Kind: KindSubmodule}); err == nil {
		t.Fatalf("expected RevertFile to reject submodule")
	}
}

func TestDiffSummaryTruncatedOnHugeChangeset(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	ctx := context.Background()
	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "test@example.com")
	mustGit(t, repo, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "init.txt"), []byte("init\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "init.txt")
	mustGit(t, repo, "commit", "-m", "init")

	for i := range 5 {
		p := filepath.Join(repo, string(rune('a'+i))+".txt")
		if err := os.WriteFile(p, []byte("hello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	summary, err := diffWorktreeAgainstBaseWithLimits(ctx, repo, ScopeUncommitted, "HEAD", "", diffLimits{
		maxFiles:      10,
		maxTotalBytes: 1024 * 1024,
		maxUntracked:  2,
	})
	if err != nil {
		t.Fatalf("diffWorktreeAgainstBaseWithLimits failed: %v", err)
	}
	if !summary.Truncated || summary.TotalFiles != 5 {
		t.Fatalf("expected Truncated=true and TotalFiles=5, got truncated=%v total=%d", summary.Truncated, summary.TotalFiles)
	}
	truncatedCount := 0
	for _, f := range summary.Files {
		if f.Truncated {
			truncatedCount++
		}
	}
	if truncatedCount != 3 {
		t.Fatalf("expected 3 untracked files marked truncated after cap=2, got %d", truncatedCount)
	}
}

func TestRevertFileCaseOnlyRenamePreservesContent(t *testing.T) {
	t.Parallel()

	repo, git := initTestRepo(t, nil)
	ctx := t.Context()

	origPath := filepath.Join(repo, "foo.go")
	if err := os.WriteFile(origPath, []byte("package foo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "foo.go")
	git("commit", "-m", "add foo.go")

	// Two-step rename works on both case-insensitive (macOS APFS) and case-sensitive (Linux) filesystems.
	tmpPath := filepath.Join(repo, "foo.go.tmp_rename")
	renamedPath := filepath.Join(repo, "Foo.go")
	if err := os.Rename(origPath, tmpPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpPath, renamedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(renamedPath, []byte("package Foo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fc := FileChange{Path: "Foo.go", OldPath: "foo.go", Status: "R", Kind: KindFile}
	if err := RevertFile(ctx, repo, "HEAD", fc); err != nil {
		t.Fatalf("RevertFile on case-only rename failed: %v", err)
	}

	data, err := os.ReadFile(origPath)
	if err != nil {
		t.Fatalf("expected foo.go to exist after case-only rename revert: %v", err)
	}
	if string(data) != "package foo\n" {
		t.Fatalf("expected original content restored, got %q", string(data))
	}

	entries, err := os.ReadDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	foundLower, foundUpper := false, false
	for _, e := range entries {
		switch e.Name() {
		case "foo.go":
			foundLower = true
		case "Foo.go":
			foundUpper = true
		}
	}
	if !foundLower || foundUpper {
		t.Fatalf("expected only foo.go after revert, got foundLower=%v foundUpper=%v", foundLower, foundUpper)
	}
}
