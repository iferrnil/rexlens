//go:build stress

package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/watch"
)

func percentileDuration(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	idx = max(0, min(len(sorted)-1, idx))
	return sorted[idx]
}

func summarizeDurations(name string, samples []time.Duration) string {
	cloned := slices.Clone(samples)
	slices.Sort(cloned)
	return fmt.Sprintf("%s(n=%d min=%s p50=%s p95=%s p99=%s max=%s)",
		name,
		len(cloned),
		cloned[0],
		percentileDuration(cloned, 0.50),
		percentileDuration(cloned, 0.95),
		percentileDuration(cloned, 0.99),
		cloned[len(cloned)-1],
	)
}

func TestStressTUIFrameLatenciesAndMemory(t *testing.T) {
	m := buildBenchModel(10000, 40, 500, 100)
	// Populate 10,000 repository paths to stress Quick Open / Filter rebuilds as well.
	allFiles := make([]string, 10000)
	copy(allFiles, m.summary.AllFiles)
	for i := len(m.summary.AllFiles); i < 10000; i++ {
		allFiles[i] = fmt.Sprintf("services/svc%02d/handler_%04d.go", i%30, i)
	}
	m.summary.AllFiles = allFiles
	m.showAllFiles = true
	m.rebuildTree()

	runtime.GC()
	var msStart, msEnd runtime.MemStats
	runtime.ReadMemStats(&msStart)

	measureScroll := func(label string, split, wrap bool, frames int) {
		lm := m
		lm.splitMode = split
		lm.wrapLines = wrap
		lm.diffScroll = 0
		lm.cursorRow = 0
		lm.rebuildDiffRows()
		_ = lm.View()

		latencies := make([]time.Duration, 0, frames)
		for range frames {
			t0 := time.Now()
			lm.scrollDiffViewport(1)
			_ = lm.View().Content
			latencies = append(latencies, time.Since(t0))
		}
		p95 := percentileDuration(func() []time.Duration {
			c := slices.Clone(latencies)
			slices.Sort(c)
			return c
		}(), 0.95)
		t.Log(summarizeDurations(label, latencies))
		if p95 > 16600*time.Microsecond {
			t.Logf("NOTICE: %s p95=%s exceeds 16.6ms 60fps target", label, p95)
		}
	}

	measureScroll("scroll_unified_nowrap", false, false, 300)
	measureScroll("scroll_unified_wrap", false, true, 300)
	measureScroll("scroll_split", true, false, 300)

	// Measure 50 rapid filter keystrokes over 10,000 AllFiles + frame render.
	fm := m
	fm.activePane = focusFiles
	next, _ := fm.Update(tea.KeyPressMsg{Text: "/"})
	fm = next.(Model)
	filterLatencies := make([]time.Duration, 0, 50)
	pattern := "handler_0"
	for i := range 50 {
		t0 := time.Now()
		if i%10 == 9 {
			for range 9 {
				n, _ := fm.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
				fm = n.(Model)
			}
		} else {
			ch := string(pattern[i%len(pattern)])
			n, _ := fm.Update(tea.KeyPressMsg{Text: ch})
			fm = n.(Model)
		}
		_ = fm.View().Content
		filterLatencies = append(filterLatencies, time.Since(t0))
	}
	t.Log(summarizeDurations("filter_10k_allfiles", filterLatencies))

	// Measure floating modal compositing frames (comments 100 items + palette).
	cm := m
	cm.commentsListMode = true
	cmtLatencies := make([]time.Duration, 0, 50)
	for range 50 {
		t0 := time.Now()
		n, _ := cm.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		cm = n.(Model)
		_ = cm.View().Content
		cmtLatencies = append(cmtLatencies, time.Since(t0))
	}
	t.Log(summarizeDurations("modal_comments_100", cmtLatencies))

	pm := m
	pm.paletteMode = true
	palLatencies := make([]time.Duration, 0, 50)
	for range 50 {
		t0 := time.Now()
		n, _ := pm.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		pm = n.(Model)
		_ = pm.View().Content
		palLatencies = append(palLatencies, time.Since(t0))
	}
	t.Log(summarizeDurations("modal_palette", palLatencies))

	runtime.ReadMemStats(&msEnd)
	t.Logf("STRESS_TUI memory: heap_before=%dKiB heap_after=%dKiB total_alloc_delta=%dMiB num_gc=%d",
		msStart.HeapAlloc/1024,
		msEnd.HeapAlloc/1024,
		(msEnd.TotalAlloc-msStart.TotalAlloc)/(1024*1024),
		msEnd.NumGC-msStart.NumGC,
	)
}

func TestStressWatcherBurstAndGoroutineLeak(t *testing.T) {
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const dirCount = 150
	for d := range dirCount {
		if err := os.MkdirAll(filepath.Join(repo, fmt.Sprintf("src/dir_%03d", d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	runtime.GC()
	baselineGoroutines := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w, err := watch.New(ctx, watch.Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		Debounce: 60 * time.Millisecond,
		MaxWait:  200 * time.Millisecond,
		MaxDirs:  300,
	})
	if err != nil {
		t.Fatalf("watch.New failed: %v", err)
	}

	// Fire 400 rapid writes across 150 directories (~400ms burst).
	const writes = 400
	t0 := time.Now()
	for i := range writes {
		rel := filepath.Join(repo, fmt.Sprintf("src/dir_%03d/f_%02d.go", i%dirCount, i%5))
		if err := os.WriteFile(rel, []byte(fmt.Sprintf("package d\nconst v = %d\n", i)), 0o644); err != nil {
			t.Fatalf("burst write %d: %v", i, err)
		}
		if i%20 == 0 {
			time.Sleep(15 * time.Millisecond)
		}
	}
	burstDur := time.Since(t0)

	// Drain coalesced events for up to 1.2s.
	eventBatches := 0
	totalPaths := 0
	deadline := time.After(1200 * time.Millisecond)
drainLoop:
	for {
		select {
		case ev, ok := <-w.Events():
			if !ok {
				break drainLoop
			}
			eventBatches++
			totalPaths += len(ev.Paths)
		case <-deadline:
			break drainLoop
		}
	}

	if eventBatches == 0 {
		t.Fatal("expected at least 1 coalesced watcher event after 400 writes")
	}
	if eventBatches >= writes {
		t.Fatalf("expected debouncing/coalescing (< %d batches), got %d batches", writes, eventBatches)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("w.Close failed: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	runtime.GC()
	afterGoroutines := runtime.NumGoroutine()

	t.Logf("STRESS_WATCH writes=%d dirs=%d burst=%s coalesced_batches=%d paths_reported=%d degraded=%v goroutines=%d->%d",
		writes, dirCount, burstDur, eventBatches, totalPaths, w.Degraded(), baselineGoroutines, afterGoroutines)

	if afterGoroutines > baselineGoroutines+2 {
		t.Fatalf("potential goroutine leak after watcher close: baseline=%d after=%d", baselineGoroutines, afterGoroutines)
	}
}
