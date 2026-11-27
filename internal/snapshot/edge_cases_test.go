package snapshot

import (
	"context"
	"os"
	"os/exec"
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
	cmd := exec.Command("git", "-C", repo, "init")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, string(out))
	}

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
