package watch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lang/rexlens/internal/fsatomic"
)

func waitForEvent(t *testing.T, ch <-chan Event, timeout time.Duration) Event {
	t.Helper()
	return waitForEventMatching(t, ch, timeout, "any watch event", func(Event) bool { return true })
}

func waitForEventMatching(t *testing.T, ch <-chan Event, timeout time.Duration, desc string, pred func(Event) bool) Event {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("watcher events channel closed unexpectedly while waiting for %s", desc)
			}
			if pred(ev) {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out after %s waiting for %s", timeout, desc)
			return Event{}
		}
	}
}

func assertNoEvent(t *testing.T, ch <-chan Event, wait time.Duration) {
	t.Helper()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case ev, ok := <-ch:
		if ok {
			t.Fatalf("unexpected watch event: %+v", ev)
		}
	case <-timer.C:
	}
}

func TestWatcherCoalescesEditsAndDetectsAtomicAndGitMeta(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	rexDir := filepath.Join(gitDir, "rexlens")
	if err := os.MkdirAll(rexDir, 0o755); err != nil {
		t.Fatalf("mkdir rexlens dir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatalf("mkdir node_modules: %v", err)
	}

	ctx := context.Background()
	w, err := New(ctx, Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		Debounce: 40 * time.Millisecond,
		MaxWait:  150 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("watch.New failed: %v", err)
	}
	defer func() { _ = w.Close() }()

	if w.Degraded() {
		t.Fatalf("expected non-degraded watcher on small repo")
	}

	// Noisy files must be ignored completely.
	_ = os.WriteFile(filepath.Join(gitDir, "index.lock"), []byte("lock"), 0o644)
	_ = os.WriteFile(filepath.Join(rexDir, "source-pane.json"), []byte("{}"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "node_modules", "pkg", "index.js"), []byte("x"), 0o644)
	assertNoEvent(t, w.Events(), 150*time.Millisecond)

	// Multiple rapid edits coalesce into one debounced event.
	for i := range 4 {
		p := filepath.Join(repo, fmt.Sprintf("f%d.go", i))
		if err := os.WriteFile(p, []byte("package main\n"), 0o644); err != nil {
			t.Fatalf("write f%d.go: %v", i, err)
		}
		time.Sleep(8 * time.Millisecond)
	}
	ev := waitForEvent(t, w.Events(), 500*time.Millisecond)
	if ev.Kind != EventWorktree {
		t.Fatalf("expected EventWorktree, got %+v", ev)
	}
	assertNoEvent(t, w.Events(), 120*time.Millisecond)

	// Atomic write (temp file + rename) must trigger an event.
	if _, err := fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:    filepath.Join(repo, "atomic.go"),
		Content: []byte("package main\n"),
		Actor:   "test",
	}); err != nil {
		t.Fatalf("fsatomic.WriteFile failed: %v", err)
	}
	ev = waitForEvent(t, w.Events(), 500*time.Millisecond)
	if ev.Kind != EventWorktree {
		t.Fatalf("expected EventWorktree for atomic write, got %+v", ev)
	}

	// Git metadata updates emit EventGitMeta.
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/feat\n"), 0o644); err != nil {
		t.Fatalf("write HEAD: %v", err)
	}
	ev = waitForEvent(t, w.Events(), 500*time.Millisecond)
	if ev.Kind != EventGitMeta {
		t.Fatalf("expected EventGitMeta for HEAD update, got %+v", ev)
	}
}

func TestWatcherDegradedBudgetAndFocusFileAndSingleFile(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	subDir := filepath.Join(repo, "sub")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatalf("mkdir gitDir: %v", err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subDir: %v", err)
	}
	for i := range 5 {
		p := filepath.Join(subDir, fmt.Sprintf("a%d.txt", i))
		if err := os.WriteFile(p, []byte("hi"), 0o644); err != nil {
			t.Fatalf("write a%d.txt: %v", i, err)
		}
	}

	ctx := context.Background()
	w, err := New(ctx, Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		Debounce: 30 * time.Millisecond,
		MaxWait:  100 * time.Millisecond,
		MaxFiles: 2,
		MaxDirs:  10,
	})
	if err != nil {
		t.Fatalf("watch.New failed: %v", err)
	}
	defer func() { _ = w.Close() }()

	if !w.Degraded() {
		t.Fatalf("expected watcher to enter degraded mode when MaxFiles exceeded")
	}

	w.FocusFile("sub/a0.txt")
	time.Sleep(40 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(subDir, "a0.txt"), []byte("updated"), 0o644); err != nil {
		t.Fatalf("update focused file: %v", err)
	}
	ev := waitForEvent(t, w.Events(), 500*time.Millisecond)
	if ev.Kind != EventWorktree {
		t.Fatalf("expected focused file event in degraded mode, got %+v", ev)
	}

	// Single-file mode watches only the target file's directory & filters by basename.
	sfPath := filepath.Join(repo, "PLAN.md")
	_ = os.WriteFile(sfPath, []byte("# Plan\n"), 0o644)
	sw, err := New(ctx, Config{
		SingleFile: sfPath,
		Debounce:   30 * time.Millisecond,
		MaxWait:    100 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("single-file watch.New failed: %v", err)
	}
	defer func() { _ = sw.Close() }()

	_ = os.WriteFile(filepath.Join(repo, "other.md"), []byte("ignore"), 0o644)
	assertNoEvent(t, sw.Events(), 120*time.Millisecond)

	if _, err := fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:    sfPath,
		Content: []byte("# Updated Plan\n"),
		Actor:   "test",
	}); err != nil {
		t.Fatalf("atomic update PLAN.md: %v", err)
	}
	ev = waitForEvent(t, sw.Events(), 500*time.Millisecond)
	if ev.Kind != EventWorktree {
		t.Fatalf("expected EventWorktree for single-file update, got %+v", ev)
	}
}
