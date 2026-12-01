package snapshot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateRelPathAndRepoContainment(t *testing.T) {
	t.Parallel()

	bad := []string{
		"",
		".",
		"/etc/passwd",
		"../secret",
		"a/../../secret",
		"a\x00b",
		"a\nb",
	}
	for _, p := range bad {
		if _, err := ValidateRelPath(p); err == nil {
			t.Fatalf("expected ValidateRelPath(%q) to fail", p)
		}
	}

	if got, err := ValidateRelPath("dir/sub/file.go"); err != nil || got != filepath.Join("dir", "sub", "file.go") {
		t.Fatalf("unexpected ValidateRelPath valid result: got=%q err=%v", got, err)
	}
}

func TestReadRepoFileLimitedBlocksSymlinkEscapeAndSizeCap(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Direct symlink escaping repo root must be rejected by os.OpenRoot.
	if err := os.Symlink(outsideFile, filepath.Join(repo, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadRepoFileLimited(repo, "leak.txt", 1024); err == nil {
		t.Fatalf("expected ReadRepoFileLimited to reject symlink pointing outside repo")
	}

	// Directory symlink escaping repo root must also be rejected.
	if err := os.Symlink(outside, filepath.Join(repo, "extdir")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadRepoFileLimited(repo, "extdir/secret.txt", 1024); err == nil {
		t.Fatalf("expected ReadRepoFileLimited to reject intermediate symlink directory escape")
	}

	// Size limit truncation check.
	if err := os.WriteFile(filepath.Join(repo, "big.txt"), []byte(strings.Repeat("x", 64)), 0o644); err != nil {
		t.Fatal(err)
	}
	_, truncated, err := ReadRepoFileLimited(repo, "big.txt", 32)
	if err != nil || !truncated {
		t.Fatalf("expected truncated=true err=nil for over-limit file, got truncated=%v err=%v", truncated, err)
	}
}

func TestRevertAndPreviewRejectTraversalAndDashRefs(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	outside := t.TempDir()
	outsideTarget := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(outsideTarget, []byte("keep-me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "sub")); err != nil {
		t.Fatal(err)
	}

	// RevertFile must refuse traversal and symlink-dir escape for both A and M statuses.
	if err := RevertFile(context.Background(), repo, "HEAD", FileChange{Path: "../victim.txt", Status: "A"}); err == nil {
		t.Fatalf("expected RevertFile traversal to fail")
	}
	if err := RevertFile(context.Background(), repo, "HEAD", FileChange{Path: "sub/victim.txt", Status: "A"}); err == nil {
		t.Fatalf("expected RevertFile intermediate symlink escape to fail")
	}
	if _, err := os.Stat(outsideTarget); err != nil {
		t.Fatalf("outside target should remain intact: %v", err)
	}

	// RevertHunk must refuse traversal.
	fc := FileChange{
		Path:  "../victim.txt",
		Hunks: []Hunk{{Header: "@@ -1,1 +1,1 @@", Lines: []DiffLine{{Kind: LineAdd, NewLine: 1, Text: "x"}}}},
	}
	if err := RevertHunk(context.Background(), repo, fc, 0); err == nil {
		t.Fatalf("expected RevertHunk traversal to fail")
	}

	// ReadCommitFilePreview must reject '-' prefixed git refs.
	if _, _, _, err := ReadCommitFilePreview(context.Background(), repo, "--output=/tmp/pwn", "a.go"); err == nil {
		t.Fatalf("expected ReadCommitFilePreview to reject flag-like ref")
	}
}

func TestResolveSafeRepoPathRejectsDanglingSymlink(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	outside := t.TempDir()
	outsideNew := filepath.Join(outside, "nonexistent.txt")

	if err := os.Symlink(outsideNew, filepath.Join(repo, "dangling.txt")); err != nil {
		t.Fatal(err)
	}

	// followLeaf=true must reject a dangling symlink (e.g. $EDITOR handoff cannot create outside file).
	if _, err := ResolveSafeRepoPath(repo, "dangling.txt", true); err == nil {
		t.Fatalf("expected ResolveSafeRepoPath(..., followLeaf=true) to reject dangling symlink")
	}

	// followLeaf=false still allows resolving the symlink entry itself (e.g. RevertFile replacing it).
	if _, err := ResolveSafeRepoPath(repo, "dangling.txt", false); err != nil {
		t.Fatalf("expected ResolveSafeRepoPath(..., followLeaf=false) to succeed, got %v", err)
	}

	// Regular non-existent path inside repo remains allowed when followLeaf=true.
	if _, err := ResolveSafeRepoPath(repo, "brandnew.txt", true); err != nil {
		t.Fatalf("expected ResolveSafeRepoPath on regular nonexistent path to succeed, got %v", err)
	}
}
