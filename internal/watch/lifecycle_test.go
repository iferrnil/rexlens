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
	waitForEvent(t, w.Events(), 2*time.Second)

	if err := os.MkdirAll(filepath.Join(subDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Let the watcher loop process dir creation and register watches on the recreated subtree.
	time.Sleep(150 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(subDir, "nested", "x.go"), []byte("package nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	waitForEventMatching(t, w.Events(), 3*time.Second, "recreated nested dir worktree event", func(ev Event) bool {
		for _, p := range ev.Paths {
			if p == "sub/nested/x.go" || p == "sub/nested" {
				return true
			}
		}
		return false
	})

	// packed-refs update emits EventGitMeta.
	if err := os.WriteFile(filepath.Join(gitDir, "packed-refs"), []byte(fmt.Sprintf("# pack\n%040d refs/heads/main\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	waitForEventMatching(t, w.Events(), 2*time.Second, "packed-refs EventGitMeta", func(ev Event) bool {
		return ev.Kind == EventGitMeta
	})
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
	waitForEventMatching(t, w.Events(), 2*time.Second, "commondir ref EventGitMeta", func(ev Event) bool {
		return ev.Kind == EventGitMeta
	})
	// Safe symlink guard rejects symlinked focus directories outside repo.
	if isSafeNonSymlinkDirWithin(filepath.Join(wtRoot, "extlink"), wtRoot) {
		t.Fatalf("expected symlinked focus dir extlink to be rejected")
	}
	if !isSafeNonSymlinkDirWithin(wtRoot, wtRoot) {
		t.Fatalf("expected repo root itself to pass safe dir check")
	}

	// Stop the watcher loop before inspecting or pruning internal watchedDirs state.
	if err := w.Close(); err != nil {
		t.Fatalf("Close watcher failed: %v", err)
	}
	w.pruneSubtree(w.watchedDirs, filepath.Join(wtRoot, "pkg"))
	for dir := range w.watchedDirs {
		if strings.Contains(dir, string(filepath.Separator)+"pkg") {
			t.Fatalf("expected pkg subtree pruned from watchedDirs, still had %q", dir)
		}
	}
}

func TestMaybeWatchNewDirDegradesOnMaxDirsExhaustion(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	focusSub := filepath.Join(repo, "active")
	if err := os.MkdirAll(focusSub, 0o755); err != nil {
		t.Fatal(err)
	}

	w, err := New(t.Context(), Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		MaxDirs:  3,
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

	// Record focus before degradation so runtime degradation retains watch on active/.
	w.FocusFile("active/main.go")
	time.Sleep(50 * time.Millisecond)

	// Exceed MaxDirs=3 at runtime via real fsnotify directory-creation events.
	for _, dir := range []string{
		filepath.Join(repo, "d1"),
		filepath.Join(repo, "d1", "d2"),
		filepath.Join(repo, "d1", "d2", "d3"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		time.Sleep(40 * time.Millisecond)
	}

	deadline := time.Now().Add(2 * time.Second)
	for !w.Degraded() && time.Now().Before(deadline) {
		select {
		case <-w.Events():
		case <-time.After(15 * time.Millisecond):
		}
	}
	if !w.Degraded() {
		t.Fatalf("expected runtime MaxDirs exhaustion to transition watcher into degraded mode")
	}

	// Drain any pending coalesced directory creation events before testing focus retention.
	drainUntil := time.Now().Add(150 * time.Millisecond)
	for time.Now().Before(drainUntil) {
		select {
		case <-w.Events():
		case <-time.After(20 * time.Millisecond):
		}
	}

	if err := os.WriteFile(filepath.Join(focusSub, "main.go"), []byte("package active\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitForEventMatching(t, w.Events(), 2*time.Second, "focused directory active/main.go after degradation", func(ev Event) bool {
		for _, p := range ev.Paths {
			if p == "active/main.go" {
				return true
			}
		}
		return false
	})
}

func TestTopLevelVsNestedIgnoredDirsAndLiveEdit(t *testing.T) {
	t.Parallel()

	if isIgnoredRelPath("internal/build/builder.go") {
		t.Fatalf("expected nested internal/build/builder.go NOT to be ignored")
	}
	if isIgnoredRelPath("pkg/coverage/report.go") {
		t.Fatalf("expected nested pkg/coverage/report.go NOT to be ignored")
	}
	if !isIgnoredRelPath("build/output.js") || !isIgnoredRelPath("dist/bundle.js") {
		t.Fatalf("expected top-level build/ and dist/ to remain ignored")
	}

	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nestedBuild := filepath.Join(repo, "internal", "build")
	if err := os.MkdirAll(nestedBuild, 0o755); err != nil {
		t.Fatal(err)
	}
	topBuild := filepath.Join(repo, "build")
	if err := os.MkdirAll(topBuild, 0o755); err != nil {
		t.Fatal(err)
	}

	w, err := New(t.Context(), Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		Debounce: 30 * time.Millisecond,
		MaxWait:  90 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	if err := os.WriteFile(filepath.Join(topBuild, "artifact.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	assertNoEvent(t, w.Events(), 150*time.Millisecond)

	if err := os.WriteFile(filepath.Join(nestedBuild, "builder.go"), []byte("package build\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ev := waitForEvent(t, w.Events(), 1500*time.Millisecond)
	if ev.Kind != EventWorktree {
		t.Fatalf("expected EventWorktree for nested internal/build/builder.go, got %+v", ev)
	}
}

func TestDegradedWatcherRewatchesRecreatedFocusDir(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(repo, "sub")
	otherDir := filepath.Join(repo, "other")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}

	w, err := New(t.Context(), Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		MaxDirs:  1, // forces immediate degraded mode
		Debounce: 30 * time.Millisecond,
		MaxWait:  90 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New watcher failed: %v", err)
	}
	defer func() { _ = w.Close() }()

	if !w.Degraded() {
		t.Fatalf("expected watcher to start in degraded mode")
	}

	w.FocusFile("sub/a.go")
	time.Sleep(60 * time.Millisecond)

	// Delete focused dir -> focusDir must be cleared so recreation + re-focus re-adds the watch.
	if err := os.RemoveAll(subDir); err != nil {
		t.Fatal(err)
	}
	waitForEvent(t, w.Events(), 2*time.Second)

	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	w.FocusFile("sub/a.go")
	time.Sleep(80 * time.Millisecond)

	if err := os.WriteFile(filepath.Join(subDir, "a.go"), []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitForEventMatching(t, w.Events(), 2*time.Second, "recreated focus dir sub/a.go", func(ev Event) bool {
		for _, p := range ev.Paths {
			if p == "sub/a.go" {
				return true
			}
		}
		return false
	})
}
