package snapshot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseUnifiedDiffEdgeCasesQuotedTruncationModeAndNoNewline(t *testing.T) {
	t.Parallel()

	diff := `diff --git "a/中文/hello b/world.go" "b/中文/hello b/world.go"
old mode 100644
new mode 100755
--- "a/中文/hello b/world.go"
+++ "b/中文/hello b/world.go"
@@ -1,1 +1,1 @@
-old
\ No newline at end of file
+new
\ No newline at end of file
diff --git a/link b/link
new file mode 120000
index 0000000..1111111
--- /dev/null
+++ b/link
@@ -0,0 +1 @@
+target.txt
\ No newline at end of file
`
	files := ParseUnifiedDiff(diff)
	if len(files) != 2 {
		t.Fatalf("expected 2 parsed files, got %d", len(files))
	}
	if files[0].Path != "中文/hello b/world.go" || files[0].OldPath != "" {
		t.Fatalf("unexpected quoted path parsing: %+v", files[0])
	}
	lines := files[0].Hunks[0].Lines
	if !lines[0].NoNewline || !lines[1].NoNewline {
		t.Fatalf("expected NoNewline flags preserved on both lines, got %+v", lines)
	}
	if files[1].Kind != KindSymlink || files[1].Status != "A" {
		t.Fatalf("expected symlink classification, got kind=%q status=%q", files[1].Kind, files[1].Status)
	}
}

func TestRevertFileRenameExecAndHunkNoNewline(t *testing.T) {
	t.Parallel()

	repo, git := initTestRepo(t, nil)

	if err := os.WriteFile(filepath.Join(repo, "script.sh"), []byte("#!/bin/sh\necho hi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "old.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-m", "init")

	// Modify no-newline file and revert hunk back.
	if err := os.WriteFile(filepath.Join(repo, "script.sh"), []byte("#!/bin/sh\necho bye"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum, err := ComputeDiff(context.Background(), repo, ScopeUncommitted)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Files) != 1 || len(sum.Files[0].Hunks) != 1 {
		t.Fatalf("expected 1 modified file hunk, got %+v", sum.Files)
	}
	if err := RevertHunk(context.Background(), repo, sum.Files[0], 0); err != nil {
		t.Fatalf("RevertHunk on no-newline file failed: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(repo, "script.sh"))
	if string(got) != "#!/bin/sh\necho hi" {
		t.Fatalf("unexpected content after no-newline hunk revert: %q", string(got))
	}

	// Delete executable and revert file -> preserves 0755 bit.
	_ = os.Remove(filepath.Join(repo, "script.sh"))
	sum, _ = ComputeDiff(context.Background(), repo, ScopeUncommitted)
	if err := RevertFile(context.Background(), repo, sum.BaseRef, sum.Files[0]); err != nil {
		t.Fatalf("RevertFile deleted executable failed: %v", err)
	}
	info, err := os.Stat(filepath.Join(repo, "script.sh"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable bit restored, perm=%v err=%v", info.Mode().Perm(), err)
	}

	// Rename file and revert -> restores old.txt and removes new.txt.
	if err := os.Rename(filepath.Join(repo, "old.txt"), filepath.Join(repo, "new.txt")); err != nil {
		t.Fatal(err)
	}
	git("add", "old.txt", "new.txt")
	if err := RevertFile(context.Background(), repo, "", FileChange{Path: "new.txt", OldPath: "old.txt", Status: "R", Kind: KindFile}); err != nil {
		t.Fatalf("RevertFile rename failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "old.txt")); err != nil {
		t.Fatalf("expected old.txt restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected new.txt removed after rename revert, err=%v", err)
	}
}

func TestComputeFingerprintDetectsNestedUntrackedFileEdit(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	mustGit(t, repo, "init")

	sub := filepath.Join(repo, "brandnew", "deep")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(sub, "file.txt")
	if err := os.WriteFile(f, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp1 := ComputeFingerprint(context.Background(), repo)

	if err := os.WriteFile(f, []byte("v2_longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp2 := ComputeFingerprint(context.Background(), repo)
	if fp1 == "" || fp2 == "" || fp1 == fp2 {
		t.Fatalf("expected nested untracked edit to change fingerprint: fp1=%q fp2=%q", fp1, fp2)
	}
}

func TestComputeWordDiffCJKGranularity(t *testing.T) {
	t.Parallel()

	oldSpans, newSpans := computeWordDiff("修复登录超时问题", "修复注册超时问题")
	if len(oldSpans) != 3 || oldSpans[0] != (WordSpan{Text: "修复", Changed: false}) ||
		oldSpans[1] != (WordSpan{Text: "登录", Changed: true}) ||
		oldSpans[2] != (WordSpan{Text: "超时问题", Changed: false}) {
		t.Fatalf("unexpected old CJK spans: %+v", oldSpans)
	}
	if len(newSpans) != 3 || newSpans[0] != (WordSpan{Text: "修复", Changed: false}) ||
		newSpans[1] != (WordSpan{Text: "注册", Changed: true}) ||
		newSpans[2] != (WordSpan{Text: "超时问题", Changed: false}) {
		t.Fatalf("unexpected new CJK spans: %+v", newSpans)
	}
}

func TestParseDiffGitHeaderSpacesAndRevertCRLFAndExecClear(t *testing.T) {
	t.Parallel()

	// 1. Deleted and modified unquoted paths with spaces do not truncate.
	raw := "diff --git a/my dir/old file.txt b/my dir/old file.txt\n" +
		"deleted file mode 100644\n" +
		"--- a/my dir/old file.txt\n" +
		"+++ /dev/null\n" +
		"@@ -1 +0,0 @@\n" +
		"-bye\n" +
		"diff --git a/sub dir/keep me.txt b/sub dir/keep me.txt\n" +
		"--- a/sub dir/keep me.txt\n" +
		"+++ b/sub dir/keep me.txt\n" +
		"@@ -1 +1 @@\n" +
		"-a\n+b\n"
	files := ParseUnifiedDiff(raw)
	if len(files) != 2 || files[0].Path != "my dir/old file.txt" || files[1].OldPath != "" || files[1].Path != "sub dir/keep me.txt" {
		t.Fatalf("unexpected spaced diff paths: %+v", files)
	}

	// 2. RevertHunk succeeds on CRLF files and preserves CRLF line endings.
	repo, git := initTestRepo(t, nil)

	ctx := t.Context()
	crlfPath := filepath.Join(repo, "win.txt")
	if err := os.WriteFile(crlfPath, []byte("line1\r\nline2\r\nline3\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "win.txt")
	git("commit", "-m", "add crlf file")

	if err := os.WriteFile(crlfPath, []byte("line1\r\nchanged\r\nline3\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	if err != nil || len(sum.Files) != 1 {
		t.Fatalf("ComputeDiff failed: %v %+v", err, sum)
	}
	if err := RevertHunk(ctx, repo, sum.Files[0], 0); err != nil {
		t.Fatalf("RevertHunk on CRLF failed: %v", err)
	}
	reverted, err := os.ReadFile(crlfPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(reverted) != "line1\r\nline2\r\nline3\r\n" {
		t.Fatalf("expected CRLF content restored cleanly, got %q", string(reverted))
	}

	// 2b. RevertHunk preserves LF on predominantly LF file containing an isolated CRLF line.
	mixedPath := filepath.Join(repo, "mixed.txt")
	if err := os.WriteFile(mixedPath, []byte("a\nb\nc\nd\r\ne\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "mixed.txt")
	git("commit", "-m", "add mixed lf file")
	if err := os.WriteFile(mixedPath, []byte("a\nb_mod\nc\nd\r\ne\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mixSum, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	if err != nil || len(mixSum.Files) != 1 {
		t.Fatalf("ComputeDiff mixed failed: %v %+v", err, mixSum)
	}
	if err := RevertHunk(ctx, repo, mixSum.Files[0], 0); err != nil {
		t.Fatalf("RevertHunk on mixed LF failed: %v", err)
	}
	mixReverted, err := os.ReadFile(mixedPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mixReverted), "a\r\n") {
		t.Fatalf("expected predominantly LF lines not converted to CRLF, got %q", string(mixReverted))
	}

	// 3. RevertFile clears executable bit back to 0644 when base is 100644.
	script := filepath.Join(repo, "plain.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "plain.sh")
	git("commit", "-m", "add 644 script")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RevertFile(ctx, repo, "HEAD", FileChange{Path: "plain.sh", Status: "M", Kind: KindFile}); err != nil {
		t.Fatalf("RevertFile chmod failed: %v", err)
	}
	info, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o111 != 0 {
		t.Fatalf("expected executable bits cleared back to 0644, got mode %v", info.Mode())
	}

	// 4. Pruned turn StartTree falls back cleanly in latest-turn ComputeTurnDiff.
	if _, err := RecordTurnStart(ctx, repo, "agy"); err != nil {
		t.Fatal(err)
	}
	hist, err := LoadTurnHistory(repo)
	if err != nil || len(hist.Turns) == 0 {
		t.Fatalf("expected turn history, got err=%v len=%d", err, len(hist.Turns))
	}
	hist.Turns[len(hist.Turns)-1].StartTree = strings.Repeat("f", 40)
	if err := saveTurnHistoryTo(StateDir(ctx, repo), hist); err != nil {
		t.Fatal(err)
	}
	turnDiff, err := ComputeTurnDiff(ctx, repo, len(hist.Turns)-1)
	if err != nil || !strings.Contains(turnDiff.Label, "pruned") {
		t.Fatalf("expected graceful fallback when turn tree pruned, got err=%v label=%q", err, turnDiff.Label)
	}
}

func TestParseUnifiedDiffRealGitSpacesQuotesAndTimestamps(t *testing.T) {
	t.Parallel()

	repo, git := initTestRepo(t, nil)
	ctx := t.Context()

	spacedRel := "my dir/my file.txt"
	quotedRel := `a "q" b.txt`
	if err := os.MkdirAll(filepath.Join(repo, "my dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(spacedRel)), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, quotedRel), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-m", "add spaced and quoted paths")

	if err := os.WriteFile(filepath.Join(repo, filepath.FromSlash(spacedRel)), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, quotedRel), []byte("beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sum, err := ComputeDiff(ctx, repo, ScopeUncommitted)
	if err != nil {
		t.Fatalf("ComputeDiff failed: %v", err)
	}
	if len(sum.Files) != 2 {
		t.Fatalf("expected 2 files, got %d (%+v)", len(sum.Files), sum.Files)
	}
	byPath := map[string]FileChange{}
	for _, f := range sum.Files {
		byPath[f.Path] = f
	}
	spacedFC, okSpace := byPath[spacedRel]
	quotedFC, okQuote := byPath[quotedRel]
	if !okSpace || !okQuote {
		t.Fatalf("expected exact paths %q and %q without trailing tab/quotes, got %+v", spacedRel, quotedRel, sum.Files)
	}

	// Verify ReadFilePreview and RevertHunk work with parsed paths.
	if lines, _, _, err := ReadFilePreview(repo, spacedFC.Path); err != nil || len(lines) != 1 || lines[0] != "two" {
		t.Fatalf("ReadFilePreview(%q) failed: lines=%v err=%v", spacedFC.Path, lines, err)
	}
	if lines, _, _, err := ReadFilePreview(repo, quotedFC.Path); err != nil || len(lines) != 1 || lines[0] != "beta" {
		t.Fatalf("ReadFilePreview(%q) failed: lines=%v err=%v", quotedFC.Path, lines, err)
	}
	if err := RevertHunk(ctx, repo, spacedFC, 0); err != nil {
		t.Fatalf("RevertHunk on spaced path failed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(spacedRel))); err != nil || string(got) != "one\n" {
		t.Fatalf("unexpected content after spaced RevertHunk: %q err=%v", string(got), err)
	}

	// Verify GNU diff timestamp after tab on ---/+++ is stripped cleanly.
	tsDiff := "diff --git a/demo.go b/demo.go\n--- a/demo.go\t2026-01-01 00:00:00 +0000\n+++ b/demo.go\t2026-01-02 00:00:00 +0000\n@@ -1 +1 @@\n-old\n+new\n"
	parsed := ParseUnifiedDiff(tsDiff)
	if len(parsed) != 1 || parsed[0].Path != "demo.go" {
		t.Fatalf("expected timestamp suffix stripped from +++ path, got %+v", parsed)
	}
}

func TestCaptureTreeHonorsUntrackedWhenShowUntrackedFilesNo(t *testing.T) {
	t.Parallel()

	repo, git := initTestRepo(t, nil)
	ctx := t.Context()

	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "base.txt")
	git("commit", "-m", "init")
	git("config", "status.showUntrackedFiles", "no")

	if err := os.WriteFile(filepath.Join(repo, "agent_new.txt"), []byte("created by agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	headTree := resolveHeadOrEmpty(ctx, repo)
	captured, err := CaptureTree(ctx, repo)
	if err != nil {
		t.Fatalf("CaptureTree failed: %v", err)
	}
	if captured == headTree {
		t.Fatalf("expected CaptureTree to include new untracked file even when status.showUntrackedFiles=no")
	}
	blob, err := runGit(ctx, repo, nil, "cat-file", "blob", "--end-of-options", captured+":agent_new.txt")
	if err != nil || blob != "created by agent\n" {
		t.Fatalf("expected agent_new.txt in captured tree, got %q err=%v", blob, err)
	}
}

func TestParseUnifiedDiffOversizedSingleLineAndEarlyStop(t *testing.T) {
	t.Parallel()

	// Single added line larger than maxFileBytes must mark file Truncated without failing.
	hugeLine := "+" + strings.Repeat("x", maxFileBytes+1024) + "\n"
	raw := "diff --git a/bundle.min.js b/bundle.min.js\n--- a/bundle.min.js\n+++ b/bundle.min.js\n@@ -1 +1 @@\n-small\n" + hugeLine +
		"diff --git a/ok.go b/ok.go\n--- a/ok.go\n+++ b/ok.go\n@@ -1 +1 @@\n-a\n+b\n"
	files, err := ParseUnifiedDiffReader(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseUnifiedDiffReader failed: %v", err)
	}
	if len(files) != 2 || !files[0].Truncated || len(files[0].Hunks) != 0 {
		t.Fatalf("expected oversized single-line file truncated cleanly, got %+v", files)
	}
	if files[1].Path != "ok.go" || files[1].Truncated || files[1].Additions != 1 {
		t.Fatalf("expected subsequent file parsed normally after oversized line, got %+v", files[1])
	}

	// Early-stop on fileLimitHit in real git diff.
	repo, git := initTestRepo(t, nil)
	ctx := t.Context()
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("v1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-A")
	git("commit", "-m", "init")
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("v2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sum, err := diffWorktreeAgainstBaseWithLimits(ctx, repo, ScopeUncommitted, "HEAD", "", diffLimits{
		maxFiles:      2,
		maxTotalBytes: 1024 * 1024,
		maxUntracked:  10,
	})
	if err != nil {
		t.Fatalf("diffWorktreeAgainstBaseWithLimits early-stop failed: %v", err)
	}
	if !sum.Truncated || len(sum.Files) != 2 {
		t.Fatalf("expected Truncated=true and 2 files on maxFiles=2, got truncated=%v len=%d", sum.Truncated, len(sum.Files))
	}
}

func TestReadCommitFilePreviewNormalizesRelPathAndBoundedUntracked(t *testing.T) {
	t.Parallel()

	repo, git := initTestRepo(t, nil)
	ctx := t.Context()

	if err := os.MkdirAll(filepath.Join(repo, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "dir", "a.go"), []byte("package dir\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "reconcile.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-m", "init")

	for _, rel := range []string{"./dir/a.go", "dir//a.go"} {
		lines, isBin, isTrunc, err := ReadCommitFilePreview(ctx, repo, "HEAD", rel)
		if err != nil || isBin || isTrunc || len(lines) != 1 || lines[0] != "package dir" {
			t.Fatalf("ReadCommitFilePreview(%q) failed: lines=%v bin=%v trunc=%v err=%v", rel, lines, isBin, isTrunc, err)
		}
	}

	// listRepoFilesAndUntracked caps ordinary untracked entries while always preserving deletedPaths.
	git("rm", "--cached", "reconcile.txt")
	for _, name := range []string{"u1.txt", "u2.txt", "u3.txt", "u4.txt"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, untracked := listRepoFilesAndUntracked(ctx, repo, map[string]bool{"reconcile.txt": true}, 2)
	foundReconcile := false
	for _, p := range untracked {
		if p == "reconcile.txt" {
			foundReconcile = true
		}
	}
	if !foundReconcile {
		t.Fatalf("expected deletedPath reconcile.txt preserved despite maxUntracked cap, got %v", untracked)
	}
	if len(untracked) != 3 { // 2 capped ordinary untracked + 1 deletedPath
		t.Fatalf("expected 3 untracked entries (2 capped + 1 deletedPath), got %d (%v)", len(untracked), untracked)
	}
}
