package watch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestIsFDExhaustedIncludesENOSPC(t *testing.T) {
	t.Parallel()
	if !isFDExhausted(syscall.ENOSPC) {
		t.Fatalf("expected ENOSPC to be treated as FD/watch exhaustion")
	}
}

func TestWatcherDeleteRecreateDirAndPackedRefs(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "refs", "heads", "feat"), 0o755); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(repo, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w, err := New(ctx, Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		Debounce: 30 * time.Millisecond,
		MaxWait:  90 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	// Remove sub dir -> watchedDirs must remove it so recreation re-watches it cleanly.
	if err := os.RemoveAll(subDir); err != nil {
		t.Fatal(err)
	}
	select {
	case <-w.Events():
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for remove event")
	}

	if err := os.MkdirAll(filepath.Join(subDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Let the watcher loop process dir creation and register watches on the recreated subtree.
	time.Sleep(150 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(subDir, "nested", "x.go"), []byte("package nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	sawNested := false
	for !sawNested {
		select {
		case ev := <-w.Events():
			for _, p := range ev.Paths {
				if p == "sub/nested/x.go" || p == "sub/nested" {
					sawNested = true
				}
			}
		case <-deadline:
			t.Fatalf("expected recreated nested dir to emit worktree event")
		}
	}

	// packed-refs update emits EventGitMeta.
	if err := os.WriteFile(filepath.Join(gitDir, "packed-refs"), []byte(fmt.Sprintf("# pack\n%040d refs/heads/main\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline = time.After(2 * time.Second)
	sawPacked := false
	for !sawPacked {
		select {
		case ev := <-w.Events():
			if ev.Kind == EventGitMeta {
				sawPacked = true
			}
		case <-deadline:
			t.Fatalf("expected packed-refs write to emit EventGitMeta")
		}
	}
}

func TestIsIgnoredDirNameMultiLanguage(t *testing.T) {
	t.Parallel()

	for _, dir := range []string{".gradle", "Pods", ".dart_tool", ".mypy_cache", ".zig-cache", "pkg.egg-info"} {
		if !isIgnoredDirName(dir) {
			t.Fatalf("expected %q to be ignored", dir)
		}
	}
	for _, dir := range []string{"src", "bin", "cmd"} {
		if isIgnoredDirName(dir) {
			t.Fatalf("expected %q NOT to be ignored", dir)
		}
	}
}

func TestWorktreeCommonDirAndSymlinkAndRenamePrune(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	commonGit := filepath.Join(tmp, "repo.git")
	if err := os.MkdirAll(filepath.Join(commonGit, "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	wtRoot := filepath.Join(tmp, "wt")
	wtGit := filepath.Join(commonGit, "worktrees", "wt")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGit, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outside := t.TempDir()
	_ = os.Symlink(outside, filepath.Join(wtRoot, "extlink"))
	nested := filepath.Join(wtRoot, "pkg", "sub")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	w, err := New(t.Context(), Config{RepoDir: wtRoot, GitDir: wtGit, Debounce: 30 * time.Millisecond, MaxWait: 90 * time.Millisecond})
	if err != nil {
		t.Fatalf("New watcher failed: %v", err)
	}
	defer func() { _ = w.Close() }()

	if w.commonGitDir != filepath.Clean(commonGit) {
		t.Fatalf("expected resolved commonGitDir=%q, got %q", filepath.Clean(commonGit), w.commonGitDir)
	}

	// Updating ref inside commondir/refs/heads must emit EventGitMeta.
	if err := os.WriteFile(filepath.Join(commonGit, "refs", "heads", "main"), []byte("0123456\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-w.Events():
			if ev.Kind == EventGitMeta {
				goto refsOK
			}
		case <-deadline:
			t.Fatalf("expected commondir ref update to emit EventGitMeta")
		}
	}
refsOK:
	// Deleting watched parent prunes nested subtree entries cleanly.
	w.pruneWatchedSubtree(filepath.Join(wtRoot, "pkg"))
	for dir := range w.watchedDirs {
		if strings.Contains(dir, string(filepath.Separator)+"pkg") {
			t.Fatalf("expected pkg subtree pruned from watchedDirs, still had %q", dir)
		}
	}

	// Safe symlink guard rejects symlinked focus directories outside repo.
	if isSafeNonSymlinkDirWithin(filepath.Join(wtRoot, "extlink"), wtRoot) {
		t.Fatalf("expected symlinked focus dir extlink to be rejected")
	}
	if !isSafeNonSymlinkDirWithin(wtRoot, wtRoot) {
		t.Fatalf("expected repo root itself to pass safe dir check")
	}
}

func TestMaybeWatchNewDirDegradesOnMaxDirsExhaustion(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}

	w, err := New(t.Context(), Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		MaxDirs:  2,
		Debounce: 30 * time.Millisecond,
		MaxWait:  90 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New watcher failed: %v", err)
	}
	defer func() { _ = w.Close() }()

	if w.Degraded() {
		t.Fatalf("expected initial small repo not to be degraded")
	}
	// Exceed MaxDirs=2 at runtime by watching newly created nested directories.
	deep := filepath.Join(repo, "d1", "d2", "d3")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	w.maybeWatchNewDir(filepath.Join(repo, "d1"))
	if !w.Degraded() {
		t.Fatalf("expected runtime MaxDirs exhaustion to transition watcher into degraded mode")
	}
}
