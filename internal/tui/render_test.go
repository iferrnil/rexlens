package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func TestViewEnablesFocusReportingAndSidebarFitsExactWidth(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeSide: TreeLeft})
	if v0 := m.View(); !v0.ReportFocus {
		t.Fatalf("expected ReportFocus=true on zero-size initial View()")
	}

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{
				Path:      "main.go",
				Status:    "M",
				Kind:      snapshot.KindFile,
				Additions: 1,
				Hunks: []snapshot.Hunk{{
					Header:   "@@ -1,1 +1,2 @@",
					OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 2,
					Lines: []snapshot.DiffLine{
						{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package main"},
						{Kind: snapshot.LineAdd, NewLine: 2, Text: "func added() {}"},
					},
				}},
			},
			{Path: "other.go", Status: "M", Kind: snapshot.KindFile},
		},
	}

	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)
	m.activePane = focusFiles

	v := m.View()
	if !v.ReportFocus {
		t.Fatalf("expected ReportFocus=true on rendered View()")
	}

	sidebarLines := strings.Split(ansi.Strip(m.renderSidebar(m.contentHeight())), "\n")
	wantLines := m.contentHeight() + 2
	if len(sidebarLines) != wantLines {
		t.Fatalf("expected sidebar height %d without wrapped selected rows, got %d:\n%s", wantLines, len(sidebarLines), strings.Join(sidebarLines, "\n"))
	}
}

func TestSplitDeletionActionsLeftSearchWrapDedupAndAlignedDivider(t *testing.T) {
	t.Parallel()

	diff := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "split.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,2 +1,1 @@",
				OldStart: 1, OldCount: 2, NewStart: 1, NewCount: 1,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineDel, OldLine: 1, Text: "oldModifiedSide"},
					{Kind: snapshot.LineDel, OldLine: 2, Text: "oldOnlyDeletedNeedle"},
					{Kind: snapshot.LineAdd, NewLine: 1, Text: "newAddedSide"},
				},
			}},
		}},
	}
	m := newSizedTestModel(t, 160, 30, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, diff)
	next, _ := m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if !m.isSplitActive() {
		t.Fatalf("expected split active at width 160")
	}

	m.cursorRow = 2
	code, cnt := m.extractSelectedCode()
	if cnt != 1 || code != "oldOnlyDeletedNeedle" {
		t.Fatalf("expected extractSelectedCode on pure-deletion split row, got cnt=%d code=%q", cnt, code)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "c"})
	m = next.(Model)
	if m.mode != modeComment || m.commentTarget == nil || m.commentTarget.OldLine != 2 {
		t.Fatalf("expected 'c' on pure-deletion split row to open comment targeting OldLine 2, got mode=%v target=%+v", m.mode, m.commentTarget)
	}
	m.mode = modeNone

	m.searchQuery = "oldOnlyDeletedNeedle"
	m.computeSearchMatches()
	if len(m.searchMatches) != 1 || m.searchMatches[0] != 2 {
		t.Fatalf("expected split search to match left-side deletion at row 2, got %v", m.searchMatches)
	}

	colW := 30
	nilCell := m.renderSplitCell("split.go", nil, colW, true, false)
	popCell := m.renderSplitCell("split.go", &snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 1, Text: "hi"}, colW, false, false)
	if ansi.StringWidth(nilCell) != colW || ansi.StringWidth(popCell) != colW {
		t.Fatalf("expected equal split cell width %d, got nil=%d pop=%d", colW, ansi.StringWidth(nilCell), ansi.StringWidth(popCell))
	}

	m.splitMode = false
	m.wrapLines = true
	m.searchQuery = "longWrapToken"
	next, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	m = next.(Model)
	longDiff := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "wrap.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1 +1 @@",
				OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "longWrapToken " + strings.Repeat("abcdefgh ", 12)}},
			}},
		}},
	}
	next, _ = m.Update(diffLoadedMsg{summary: longDiff})
	m = next.(Model)
	if len(m.searchMatches) != 1 {
		t.Fatalf("expected 1 deduplicated search match across wrapped chunks, got %v", m.searchMatches)
	}
}

func TestSplitHorizontalScrollHeaderAndFileReset(t *testing.T) {
	t.Parallel()

	longOld := "const veryLongVariableNameOldSide = \"abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ_OLD\""
	longNew := "const veryLongVariableNameNewSide = \"abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ_NEW\""
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{
				Path: "wide.go", Status: "M", Kind: snapshot.KindFile,
				Hunks: []snapshot.Hunk{{
					Header: "@@ -1,1 +1,1 @@",
					Lines: []snapshot.DiffLine{
						{Kind: snapshot.LineDel, OldLine: 1, Text: longOld},
						{Kind: snapshot.LineAdd, NewLine: 1, Text: longNew},
					},
				}},
			},
			{
				Path: "narrow.go", Status: "M", Kind: snapshot.KindFile,
				Hunks: []snapshot.Hunk{{
					Header: "@@ -1,1 +1,1 @@",
					Lines:  []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "ok"}},
				}},
			},
		},
	}
	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)
	m.splitMode = true
	m.wrapLines = true
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)
	if !m.isSplitActive() {
		t.Fatalf("expected split view active at width 120")
	}

	next, _ = m.Update(tea.KeyPressMsg{Text: "l"})
	m = next.(Model)
	if m.hScroll != 8 {
		t.Fatalf("expected 'l' in split view to advance hScroll to 8, got %d", m.hScroll)
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelRight, X: 60, Y: 5})
	m = next.(Model)
	if m.hScroll != 12 {
		t.Fatalf("expected MouseWheelRight in split view to advance hScroll to 12, got %d", m.hScroll)
	}
	headerPlain := ansi.Strip(m.renderHeader())
	if !strings.Contains(headerPlain, "col +12") {
		t.Fatalf("expected header badge 'col +12' in split view, got %q", headerPlain)
	}

	splitCell := ansi.Strip(m.renderSplitCell("wide.go", &snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 1, Text: longNew}, 50, false, false))
	if strings.Contains(splitCell, "const ") {
		t.Fatalf("expected split cell shifted past 'const ' when hScroll=12, got %q", splitCell)
	}

	m.visualMode = true
	m.splitSelectLeft = false
	next, _ = m.Update(tea.KeyPressMsg{Text: "h"})
	m = next.(Model)
	if !m.splitSelectLeft || m.hScroll != 12 {
		t.Fatalf("expected 'h' in split visual mode to select left side without changing hScroll, got left=%v hScroll=%d", m.splitSelectLeft, m.hScroll)
	}
	m.visualMode = false

	m.moveFileSelection(1)
	if m.hScroll != 0 {
		t.Fatalf("expected switching files to reset hScroll=0, got %d", m.hScroll)
	}
}

func TestConciseFooterHintsAcrossModes(t *testing.T) {
	t.Parallel()

	check := func(name string, setup func(*Model), expectCmd bool, mustContain ...string) {
		t.Helper()
		m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
		m.width = 160
		m.height = 30
		m.selectedPath = "app.go"
		setup(&m)
		m.statusMsg = ""
		plain := ansi.Strip(m.renderFooter())
		if strings.Count(plain, " · ") > 3 {
			t.Fatalf("%s: expected <= 4 concise footer hints, got %q", name, plain)
		}
		if !strings.Contains(plain, "? help") {
			t.Fatalf("%s: expected '? help' in footer, got %q", name, plain)
		}
		if expectCmd && !strings.Contains(plain, ": cmd") {
			t.Fatalf("%s: expected ': cmd' in footer, got %q", name, plain)
		}
		for _, sub := range mustContain {
			if !strings.Contains(plain, sub) {
				t.Fatalf("%s: expected %q in footer, got %q", name, sub, plain)
			}
		}
	}

	check("Changes", func(m *Model) { m.scope = snapshot.ScopeUncommitted }, true, "c comment", "q quit")
	check("Branch", func(m *Model) { m.scope = snapshot.ScopeBranch }, true, "c comment", ": cmd/base", "q quit")
	check("Commits", func(m *Model) { m.scope = snapshot.ScopeCommit }, true, "read-only", ",/. commit")
	check("Turns", func(m *Model) { m.scope = snapshot.ScopeLastTurn }, true, ",/. turn")
	check("Sidebar", func(m *Model) { m.activePane = focusFiles }, false, "h/l fold/open", "/ filter")
	check("Review", func(m *Model) { m.reviewFile = "PLAN.md"; m.selectedPath = "PLAN.md" }, false, "/ find", "c comment", "m send")
}

func TestEmptyHunkChangedFilesAndSanitizedViewAndPalette(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "moved.go"), []byte("package main\nfunc ok() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 3,
		Files: []snapshot.FileChange{
			{Path: "moved.go", OldPath: "old.go", Status: "R", Kind: snapshot.KindFile, Hunks: []snapshot.Hunk{}},
			{Path: "empty.txt", Status: "A", Kind: snapshot.KindFile, Hunks: []snapshot.Hunk{}},
			{Path: "submod", Status: "M", Kind: snapshot.KindSubmodule, Hunks: []snapshot.Hunk{}},
		},
	}
	next, cmd := m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)
	if cmd != nil {
		next, _ = m.Update(cmd())
		m = next.(Model)
	}

	if len(m.rows) == 0 || !strings.Contains(ansi.Strip(m.rows[0].text), "Renamed from old.go") {
		t.Fatalf("expected rename notice row, got %+v", m.rows)
	}
	if len(m.rows) < 3 {
		t.Fatalf("expected full-context preview rows below rename notice, got %d", len(m.rows))
	}

	m.selectedIdx = 1
	m.selectedPath = "empty.txt"
	m.rebuildDiffRows()
	if len(m.rows) != 1 || !strings.Contains(ansi.Strip(m.rows[0].text), "Empty file added") {
		t.Fatalf("expected empty file added notice, got %+v", m.rows)
	}

	m.selectedIdx = 2
	m.selectedPath = "submod"
	m.rebuildDiffRows()
	if len(m.rows) != 1 || !strings.Contains(ansi.Strip(m.rows[0].text), "Submodule updated") {
		t.Fatalf("expected submodule notice, got %+v", m.rows)
	}

	m.statusMsg = "bad\x1b[31mtext\x1b]0;evil\x07"
	viewOut := m.View().Content
	if strings.Contains(viewOut, "evil\x07") || strings.Contains(viewOut, "\x1b]0;") {
		t.Fatalf("expected OSC sequence stripped from statusMsg in View()")
	}
	m.statusMsg = ""
	m.loadErr = errors.New("boom\x1b]0;pwn\x07")
	errOut := m.View().Content
	if strings.Contains(errOut, "\x1b]0;") {
		t.Fatalf("expected OSC sequence stripped from loadErr in View()")
	}

	for _, act := range m.availablePaletteActions() {
		if act.id == "cycle-diff-theme" && act.shortcut != "" {
			t.Fatalf("expected empty shortcut for cycle-diff-theme, got %q", act.shortcut)
		}
	}
}

func TestWrap10kLineContinuationGutterAlignment(t *testing.T) {
	t.Parallel()

	mWrap := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	mWrap.wrapLines = true
	next, _ := mWrap.Update(tea.WindowSizeMsg{Width: 48, Height: 24})
	mWrap = next.(Model)
	lines10k := make([]string, 10000)
	for i := range lines10k {
		lines10k[i] = "x"
	}
	lines10k[9999] = strings.Repeat("wrap10k ", 10)
	mWrap.summary = snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted, AllFiles: []string{"big.txt"}}
	mWrap.selectedIdx = -1
	mWrap.selectedPath = "big.txt"
	*mWrap.previewCache = filePreviewCache{key: mWrap.previewCacheKey("big.txt"), lines: lines10k}
	mWrap.rebuildDiffRows()
	if len(mWrap.rows) < 10001 {
		t.Fatalf("expected wrapped 10000-line file to produce >10000 rows, got %d", len(mWrap.rows))
	}
	first10k := ansi.Strip(mWrap.renderRowText(mWrap.rows[9999], false))
	cont10k := ansi.Strip(mWrap.renderRowText(mWrap.rows[10000], false))
	if strings.Index(first10k, "│") != strings.Index(cont10k, "│") {
		t.Fatalf("expected 10000-line wrap continuation gutter aligned with line 10000:\nfirst=%q\ncont =%q", first10k, cont10k)
	}
}

func TestBatch2RenderSidebarBudgetModifiersAndInlineCommentWrap(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path: "main.go", Status: "M", Kind: snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header: "@@ -1 +1 @@",
				Lines:  []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "DIFF_SENTINEL_LINE"}},
			}},
		}},
	}

	// P1 #9: Split pane width 74 stays non-compact with min sidebar width 20.
	m74 := newSizedTestModel(t, 74, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "changed"}, summary)
	if m74.isCompact() || !m74.sidebarVisible() || m74.sidebarWidth() != 20 {
		t.Fatalf("expected width=74 non-compact with sidebarWidth=20, got compact=%v visible=%v sideW=%d",
			m74.isCompact(), m74.sidebarVisible(), m74.sidebarWidth())
	}

	// P1 #10: Stacked sidebar modifiers ("risk·unrev" / "risk·unrev·filter").
	m74.treeSortMode = TreeSortRisk
	m74.hideReviewed = true
	_, right := m74.sidebarBorderTitles()
	if right != "unrev·risk" {
		t.Fatalf("expected stacked sidebar modifier 'unrev·risk', got %q", right)
	}
	m74.filterQuery = "main"
	_, right = m74.sidebarBorderTitles()
	if right != "filter·unrev·risk" {
		t.Fatalf("expected stacked modifier with filter 'filter·unrev·risk', got %q", right)
	}
	m74.filterQuery = ""

	// P1 #8: Marking the last file reviewed with H active keeps the diff pane visible and renders sidebar empty state.
	next, _ := m74.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	rm := next.(Model)
	viewOut := ansi.Strip(rm.View().Content)
	if !strings.Contains(viewOut, "DIFF_SENTINEL_LINE") || !strings.Contains(viewOut, "All reviewed ✓") {
		t.Fatalf("expected diff pane retained and sidebar empty state shown when last file reviewed with H active, got:\n%s", viewOut)
	}

	// P1 #11: Long inline comment wraps cleanly into <= 3 single-line rows (zero embedded newlines).
	longComment := comments.Comment{
		ID:        "c-wrap",
		Status:    comments.StatusOpen,
		Kind:      comments.KindSuggestion,
		StartLine: 10,
		EndLine:   12,
		Body:      "This explanation is deliberately long enough to wrap across two or three lines inside a split pane diff column without any clipping loss.",
	}
	rows := rm.renderInlineCommentLines(longComment, 52)
	if len(rows) < 2 || len(rows) > 3 {
		t.Fatalf("expected wrapped inline comment to span 2..3 rows at width=52, got %d: %#v", len(rows), rows)
	}
	for i, r := range rows {
		if strings.Contains(r, "\n") {
			t.Fatalf("inline comment row %d must not contain newline: %q", i, r)
		}
	}
}

func TestCompactModeTruncatesLongNoticeAndDiffRows(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:      "go.sum",
			Status:    "M",
			Kind:      snapshot.KindFile,
			Additions: 120,
			Deletions: 10,
			Hunks:     []snapshot.Hunk{{Header: "@@ -1 +1 @@"}},
		}},
	}
	m := newSizedTestModel(t, 48, 18, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	if !m.isCompact() {
		t.Fatalf("expected compact mode at 48x18")
	}
	out := ansi.Strip(m.renderDiffPane(m.contentHeight()))
	for idx, line := range strings.Split(out, "\n") {
		if w := ansi.StringWidth(line); w > m.width {
			t.Fatalf("compact diff pane line %d exceeds width %d (got %d): %q", idx, m.width, w, line)
		}
	}
}

func TestWrappedSiblingChunkCacheAndCommentIndex(t *testing.T) {
	t.Parallel()

	longLine := "var longIdent = " + strings.Repeat("abcdefghij", 12)
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "wrap.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,1 +1,1 @@",
				OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineAdd, NewLine: 1, Text: longLine},
				},
			}},
		}},
		AllFiles: []string{"wrap.go", "plain.go"},
	}

	m := newSizedTestModel(t, 90, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "all"}, summary)
	m.fullContext = false
	m.wrapLines = true
	m.comments = []comments.Comment{
		{ID: "c1", Path: "wrap.go", Side: comments.SideNew, StartLine: 1, Status: comments.StatusOpen, Body: "indexed comment"},
	}
	m.recomputeDerivedCaches()
	m.rebuildDiffRows()

	// Find first wrapped code row (chunkIdx 0) and verify rendering it populates sibling chunks in rowCache.
	chunk0Idx := -1
	chunkCount := 0
	for i, r := range m.rows {
		if r.lazy != nil && r.lazy.kind == lazyRowUnified {
			if r.lazy.chunkIdx == 0 {
				chunk0Idx = i
			}
			chunkCount++
		}
	}
	if chunk0Idx < 0 || chunkCount < 2 {
		t.Fatalf("expected wrapped line with >=2 chunks, got start=%d count=%d", chunk0Idx, chunkCount)
	}
	m.syncRowCache()
	_ = m.renderCachedRowText(chunk0Idx, m.rows[chunk0Idx], false, 60, true)
	for ci := range chunkCount {
		if _, ok := m.rowCache.entries[rowCacheKey{rowIdx: chunk0Idx + ci, selected: false}]; !ok {
			t.Fatalf("expected sibling wrapped chunk %d pre-populated in rowCache", ci)
		}
	}

	// Verify inline comment was attached via fileCommentIndex.
	hasComment := false
	for _, r := range m.rows {
		if r.isComment && r.commentID == "c1" {
			hasComment = true
			break
		}
	}
	if !hasComment {
		t.Fatalf("expected inline comment c1 rendered via fileCommentIndex")
	}

	// Unchanged wrapped preview chunks must share the same *DiffLine pointer so visual selection deduplicates them.
	m.selectedIdx = -1
	m.selectedPath = "plain.go"
	*m.previewCache = filePreviewCache{key: m.previewCacheKey("plain.go"), lines: []string{longLine}}
	m.rebuildDiffRows()
	if len(m.rows) < 2 || m.rows[0].line != m.rows[1].line {
		t.Fatalf("expected unchanged wrapped preview chunks to share *DiffLine pointer, len=%d", len(m.rows))
	}
}
