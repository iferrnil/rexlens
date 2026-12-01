package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func buildLargeGoFileAndChange(totalLines, hunkCount int) ([]string, snapshot.FileChange) {
	lines := make([]string, totalLines)
	lines[0] = "package sample"
	for i := 1; i < totalLines; i++ {
		lines[i] = fmt.Sprintf("\tif err := validateStep%d(ctx, item_%d, cfg.Timeout); err != nil { return fmt.Errorf(\"step %d: %%w\", err) }", i%50, i, i)
	}

	hunks := make([]snapshot.Hunk, 0, hunkCount)
	step := max(10, totalLines/max(1, hunkCount))
	totalAdd, totalDel := 0, 0
	for h := range hunkCount {
		ln := h*step + 2
		if ln+3 >= totalLines {
			break
		}
		hunks = append(hunks, snapshot.Hunk{
			Header:   fmt.Sprintf("@@ -%d,3 +%d,3 @@", ln, ln),
			OldStart: ln,
			OldCount: 3,
			NewStart: ln,
			NewCount: 3,
			Lines: []snapshot.DiffLine{
				{Kind: snapshot.LineContext, OldLine: ln, NewLine: ln, Text: lines[ln-1]},
				{Kind: snapshot.LineDel, OldLine: ln + 1, Text: fmt.Sprintf("\tlegacyCall(%d, oldValue)", ln)},
				{Kind: snapshot.LineAdd, NewLine: ln + 1, Text: fmt.Sprintf("\tmodernCall(%d, newValue)", ln)},
				{Kind: snapshot.LineContext, OldLine: ln + 2, NewLine: ln + 2, Text: lines[ln+1]},
			},
		})
		totalAdd++
		totalDel++
	}

	fc := snapshot.FileChange{
		Path:      "internal/app/large_handler.go",
		Status:    "M",
		Kind:      snapshot.KindFile,
		Additions: totalAdd,
		Deletions: totalDel,
		Hunks:     hunks,
	}
	return lines, fc
}

func buildBenchModel(totalLines, hunkCount, changedFiles, commentCount int) Model {
	previewLines, mainFC := buildLargeGoFileAndChange(totalLines, hunkCount)
	files := make([]snapshot.FileChange, changedFiles)
	allFiles := make([]string, changedFiles)
	files[0] = mainFC
	allFiles[0] = mainFC.Path
	for i := 1; i < changedFiles; i++ {
		p := fmt.Sprintf("pkg/area%02d/file_%03d.go", i%16, i)
		allFiles[i] = p
		files[i] = snapshot.FileChange{
			Path:      p,
			Status:    "M",
			Kind:      snapshot.KindFile,
			Additions: 3,
			Deletions: 2,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,2 +1,2 @@",
				OldStart: 1, OldCount: 2, NewStart: 1, NewCount: 2,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineDel, OldLine: 1, Text: "\toldImpl()"},
					{Kind: snapshot.LineAdd, NewLine: 1, Text: "\tnewImpl()"},
				},
			}},
		}
	}

	cmts := make([]comments.Comment, commentCount)
	for i := range commentCount {
		cmts[i] = comments.Comment{
			ID:        fmt.Sprintf("c-%d", i),
			Path:      mainFC.Path,
			Side:      comments.SideNew,
			StartLine: (i*17)%max(1, totalLines-1) + 1,
			EndLine:   (i*17)%max(1, totalLines-1) + 1,
			Kind:      comments.KindIssue,
			Status:    comments.StatusOpen,
			Snippet:   "\tmodernCall(item, value)",
			Body:      fmt.Sprintf("Review comment #%d checking boundary condition and error handling", i),
		}
	}

	m := newModel(Options{
		Scope:          snapshot.ScopeUncommitted,
		TreeSide:       TreeRight,
		TreeMode:       "changed",
		MemoryComments: true,
	})
	m.width = 160
	m.height = 45
	m.loading = false
	m.summary = snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		HeadRef:    "WORKTREE",
		TotalFiles: len(files),
		Files:      files,
		AllFiles:   allFiles,
	}
	m.fingerprint = "bench-fp"
	m.comments = cmts
	m.selectedIdx = 0
	m.selectedPath = mainFC.Path
	*m.previewCache = filePreviewCache{
		key:   m.previewCacheKey(mainFC.Path),
		lines: previewLines,
	}
	m.recomputeDerivedCaches()
	m.rebuildTree()
	m.rebuildDiffRows()
	return m
}

func BenchmarkHighlightPrepareFileTokens(b *testing.B) {
	lines4k, _ := buildLargeGoFileAndChange(4000, 1)
	lines1k := lines4k[:1000]

	b.Run("lines=1000_cold", func(b *testing.B) {
		hl := newSyntaxHighlighter()
		b.ReportAllocs()
		for b.Loop() {
			hl.invalidateFileTokens()
			hl.prepareFileTokensWithKey("main.go", "k1", lines1k)
		}
	})

	b.Run("lines=4000_cold", func(b *testing.B) {
		hl := newSyntaxHighlighter()
		b.ReportAllocs()
		for b.Loop() {
			hl.invalidateFileTokens()
			hl.prepareFileTokensWithKey("main.go", "k2", lines4k)
		}
	})

	b.Run("lines=4000_warmCache", func(b *testing.B) {
		hl := newSyntaxHighlighter()
		hl.prepareFileTokensWithKey("main.go", "k3", lines4k)
		b.ReportAllocs()
		for b.Loop() {
			hl.prepareFileTokensWithKey("main.go", "k3", lines4k)
		}
	})
}

func BenchmarkRebuildDiffRows(b *testing.B) {
	modes := []struct {
		name  string
		split bool
		wrap  bool
	}{
		{name: "unified_nowrap", split: false, wrap: false},
		{name: "unified_wrap", split: false, wrap: true},
		{name: "split", split: true, wrap: false},
	}

	for _, tc := range modes {
		m := buildBenchModel(10000, 40, 100, 20)
		m.splitMode = tc.split
		m.wrapLines = tc.wrap
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				m.rebuildDiffRows()
			}
		})
	}
}

func BenchmarkViewFrameScroll(b *testing.B) {
	modes := []struct {
		name  string
		split bool
		wrap  bool
		step  int
	}{
		{name: "unified_nowrap_scroll", split: false, wrap: false, step: 1},
		{name: "unified_wrap_scroll", split: false, wrap: true, step: 1},
		{name: "split_scroll", split: true, wrap: false, step: 1},
		{name: "static_cache_hit", split: false, wrap: false, step: 0},
	}

	for _, tc := range modes {
		m := buildBenchModel(10000, 40, 200, 30)
		m.splitMode = tc.split
		m.wrapLines = tc.wrap
		m.rebuildDiffRows()
		// Pre-warm viewport cache so benchmark measures steady-state frame rendering.
		_ = m.View()

		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var v tea.View
			maxS := max(1, m.maxDiffScroll())
			for b.Loop() {
				if tc.step != 0 {
					if m.diffScroll >= maxS {
						m.diffScroll = 0
						m.cursorRow = 0
					} else {
						m.scrollDiffViewport(tc.step)
					}
				}
				v = m.View()
			}
			_ = v.Content
		})
	}
}

func BenchmarkViewFloatingModal(b *testing.B) {
	setupModal := func(kind string) Model {
		m := buildBenchModel(2000, 12, 100, 100)
		switch kind {
		case "palette":
			m.mode = modePalette
		case "comments_100":
			m.mode = modeCommentsList
		case "grep_150":
			m.mode = modeGrep
			hits := make([]SearchHit, 150)
			for i := range hits {
				hits[i] = SearchHit{
					Path: fmt.Sprintf("internal/pkg%02d/handler_%02d.go", i%10, i),
					Line: i*3 + 1,
					Text: strings.TrimSpace(`return processRequest(ctx, payload, opts)`),
				}
			}
			m.grepHits = hits
			m.grepInputFocused = true
		case "help":
			m.mode = modeHelp
		}
		return m
	}

	for _, kind := range []string{"palette", "comments_100", "grep_150", "help"} {
		m := setupModal(kind)
		_ = m.View()
		b.Run(kind, func(b *testing.B) {
			b.ReportAllocs()
			var v tea.View
			for b.Loop() {
				v = m.View()
			}
			_ = v.Content
		})
	}
}
