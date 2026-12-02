package tui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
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

func TestDiffTopBorderAndCompactFooterFallback(t *testing.T) {
	t.Parallel()

	fc := snapshot.FileChange{
		Path:   "internal/pkg/中文文件_test.go",
		Status: "M",
		Kind:   snapshot.KindFile,
		Hunks: []snapshot.Hunk{{
			Header:   "@@ -1,1 +1,1 @@",
			OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
			Lines: []snapshot.DiffLine{
				{Kind: snapshot.LineAdd, NewLine: 42, Text: `const tok = "ghp_abcdefghijklmnopqrstuvwxyz1234"`},
			},
		}},
	}
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files:      []snapshot.FileChange{fc},
	}

	for _, w := range []int{80, 100, 120, 160} {
		m := newSizedTestModel(t, w, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
		m.fullContext = false
		m.reviewedFiles[fc.Path] = fileChangeDigest(fc)
		m.recomputeDerivedCaches()
		m.rebuildDiffRows()
		m.cursorRow = 1
		m.statusMsg = "Saved comment — footer replaced temporarily"

		pane := ansi.Strip(m.renderDiffPane(m.contentHeight()))
		lines := strings.Split(pane, "\n")
		if gotW := ansi.StringWidth(lines[0]); gotW != m.diffWidth() {
			t.Fatalf("width=%d: expected diff top border width %d, got %d (%q)", w, m.diffWidth(), gotW, lines[0])
		}
		if !strings.Contains(lines[0], "中文文件_test.go") || !strings.Contains(lines[0], "L42") {
			t.Fatalf("width=%d: expected path and line indicator in diff top border, got %q", w, lines[0])
		}
		if w >= 120 && (!strings.Contains(lines[0], "[✓ reviewed]") || !strings.Contains(lines[0], "[! ")) {
			t.Fatalf("width=%d: expected reviewed and risk badges in diff top border even when statusMsg set, got %q", w, lines[0])
		}
	}

	// Compact mode preserves reviewed/risk badges in footer since top border box is omitted.
	compact := newSizedTestModel(t, 66, 18, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	compact.reviewedFiles[fc.Path] = fileChangeDigest(fc)
	compact.recomputeDerivedCaches()
	compact.statusMsg = ""
	footer := ansi.Strip(compact.renderFooter())
	if !strings.Contains(footer, "[✓ reviewed]") || !strings.Contains(footer, "[! ") {
		t.Fatalf("expected compact footer fallback to preserve reviewed and risk badges, got %q", footer)
	}
}

func TestEmptyScopeViewGuidance(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		scope    snapshot.Scope
		mustHave []string
	}{
		{name: "uncommitted", scope: snapshot.ScopeUncommitted, mustHave: []string{"Working tree clean", "2:Commits", "3:Branch", "a full repo"}},
		{name: "branch", scope: snapshot.ScopeBranch, mustHave: []string{"No differences against base branch", ": pick base", "1:Changes"}},
		{name: "commit", scope: snapshot.ScopeCommit, mustHave: []string{"No changed files in this commit", ",/. step commit"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: tc.scope}, snapshot.DiffSummary{Scope: tc.scope})
			view := ansi.Strip(m.renderBaseBody(m.contentHeight(), m.contentHeight()+2))
			if strings.Contains(view, "scope uncommitted") {
				t.Fatalf("unexpected raw enum name in empty state: %q", view)
			}
			for _, sub := range tc.mustHave {
				if !strings.Contains(view, sub) {
					t.Fatalf("%s: expected %q in empty view:\n%s", tc.name, sub, view)
				}
			}
		})
	}
}

func TestHeaderDeduplicationAndSplitBadge(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:          snapshot.ScopeUncommitted,
		TotalFiles:     2,
		TotalAdditions: 5,
		TotalDeletions: 1,
		Files: []snapshot.FileChange{
			{Path: "a.go", Status: "M", Kind: snapshot.KindFile, Hunks: []snapshot.Hunk{{Header: "@@ -1 +1 @@"}}},
			{Path: "b.go", Status: "M", Kind: snapshot.KindFile},
		},
	}
	m := newSizedTestModel(t, 140, 28, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	hdr := ansi.Strip(m.renderHeader())
	if strings.Contains(hdr, "2 files") || strings.Contains(hdr, "[unified]") {
		t.Fatalf("expected header with visible sidebar to omit redundant file count and [unified], got %q", hdr)
	}

	m.splitMode = true
	splitHdr := ansi.Strip(m.renderHeader())
	if !strings.Contains(splitHdr, "[split]") {
		t.Fatalf("expected header to show [split] when split view is active, got %q", splitHdr)
	}

	m.showSidebar = false
	hiddenHdr := ansi.Strip(m.renderHeader())
	if !strings.Contains(hiddenHdr, "2 files") {
		t.Fatalf("expected header to restore '2 files' when sidebar is hidden, got %q", hiddenHdr)
	}
}

func TestRenderInlineAgentCommentBadge(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	agentRows := m.renderInlineCommentLines(comments.Comment{
		ID:        "a1",
		Status:    comments.StatusOpen,
		Kind:      comments.KindNote,
		Author:    "agy",
		StartLine: 14,
		EndLine:   14,
		Body:      "intentionally kept nil guard",
	}, 90)
	agentOut := ansi.Strip(strings.Join(agentRows, "\n"))
	if !strings.Contains(agentOut, "[@agy]") || !strings.Contains(agentOut, "[note]") {
		t.Fatalf("expected [@agy] and [note] in inline agent comment, got:\n%s", agentOut)
	}

	humanRows := m.renderInlineCommentLines(comments.Comment{
		ID:        "h1",
		Status:    comments.StatusOpen,
		Kind:      comments.KindIssue,
		Author:    "human",
		StartLine: 15,
		EndLine:   15,
		Body:      "rename helper",
	}, 90)
	humanOut := ansi.Strip(strings.Join(humanRows, "\n"))
	if strings.Contains(humanOut, "@") || !strings.Contains(humanOut, "[issue]") {
		t.Fatalf("expected human inline comment to omit @ badge, got:\n%s", humanOut)
	}
}

func TestChangesFilterHeaderBadgeSidebarTitleEmptyViewAndResume(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	m := newSizedTestModel(t, 120, 26, Options{
		RepoDir:       repo,
		Scope:         snapshot.ScopeUncommitted,
		ChangesFilter: snapshot.ChangesStaged,
	}, snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Label: "staged",
		Files: []snapshot.FileChange{{Path: "a.go", Status: "M", Kind: snapshot.KindFile}},
	})
	m.resumeExe = "/usr/local/bin/rexlens"
	m.resumeDir = repo

	hdr := ansi.Strip(m.renderHeader())
	if !strings.Contains(hdr, "• staged") {
		t.Fatalf("expected header to render '• staged' badge, got %q", hdr)
	}
	_, rightTitle := m.sidebarBorderTitles()
	if !strings.Contains(rightTitle, "staged") {
		t.Fatalf("expected sidebar right title to show 'staged', got %q", rightTitle)
	}
	resume := m.buildProgramResume()
	if resume == nil || !slices.Contains(resume.Args, "--changes") || !slices.Contains(resume.Args, "staged") {
		t.Fatalf("expected ProgramResume args to include '--changes staged', got %+v", resume)
	}

	// Clicking the '• staged' header badge cycles to unstaged.
	line1 := strings.Split(hdr, "\n")[0]
	idx := strings.Index(line1, "• staged")
	badgeX := ansi.StringWidth(line1[:idx]) + 2
	next, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: badgeX, Y: 0})
	nm := next.(Model)
	if nm.changesFilter != snapshot.ChangesUnstaged || cmd == nil {
		t.Fatalf("expected clicking '• staged' badge to switch to unstaged and trigger reload, filter=%q cmd=%v", nm.changesFilter, cmd)
	}

	// Empty state messaging adapts for staged/unstaged filters even under default tree-mode=all.
	nm.showAllFiles = true
	nm.summary = snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted, Label: "unstaged", AllFiles: []string{"tracked.go"}}
	nm.rebuildTree()
	nm.loading = false
	baseBody := ansi.Strip(nm.renderBaseBody(nm.contentHeight(), nm.contentHeight()+2))
	if !strings.Contains(baseBody, "No unstaged changes") || !strings.Contains(baseBody, "show all changes") {
		t.Fatalf("expected unstaged empty guidance reachable under default tree-mode=all, got:\n%s", baseBody)
	}
}

func TestMultilineSanitizeCompactFooterNarrowInlineWrapAndHunkSearchRestore(t *testing.T) {
	t.Parallel()

	// 1. sanitizeSingleLine folds newlines to spaces instead of gluing words together.
	if got := sanitizeSingleLine("fix race\nadd test"); got != "fix race add test" {
		t.Fatalf("expected newline folded to space, got %q", got)
	}

	// 2. Compact mode comment composer never emits multi-line footer even on Shift+Enter or existing multi-line text.
	compactM := newSizedTestModel(t, 60, 18, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	compactM.mode = modeComment
	compactM.commentGeneral = true
	compactM.commentInput = "first\nsecond"
	compactM.commentCursor = len([]rune(compactM.commentInput))
	next, _ := compactM.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	compactM = next.(Model)
	foot, _, _ := compactM.renderFooterWithCursor()
	if strings.Contains(foot, "\n") {
		t.Fatalf("expected compact footer strictly single-line, got %q", foot)
	}

	// 3. Narrow inline comment with long agent badge wraps body on rows 1..2 without clipping, and CJK wraps across lines.
	m := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	narrowRows := m.renderInlineCommentLines(comments.Comment{
		ID:        "a-narrow",
		Status:    comments.StatusResolved,
		Kind:      comments.KindSuggestion,
		Author:    "claude-sonnet-4",
		StartLine: 10,
		EndLine:   20,
		Body:      "这是一段没有空格的中文说明用来验证窄屏和中文自动折行不会丢失后面的关键内容",
	}, 46)
	narrowOut := ansi.Strip(strings.Join(narrowRows, "\n"))
	if len(narrowRows) < 2 || !strings.Contains(narrowOut, "[@claude-sonnet-4]") || !strings.Contains(narrowOut, "验证窄屏") {
		t.Fatalf("expected narrow agent CJK comment to wrap onto continuation lines, rows=%d:\n%s", len(narrowRows), narrowOut)
	}

	// 4. Live '/' search opened on a hunk header (r.line == nil) restores row on Esc and on Backspace to empty.
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "h.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,2 +1,2 @@",
				OldStart: 1, OldCount: 2, NewStart: 1, NewCount: 2,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package h"},
					{Kind: snapshot.LineAdd, NewLine: 2, Text: "needle target"},
				},
			}},
		}},
	}
	sm := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	sm.fullContext = false
	sm.rebuildDiffRows()
	sm.cursorRow = 0 // hunk header row (r.line == nil)
	next, _ = sm.Update(tea.KeyPressMsg{Text: "/"})
	sm = next.(Model)
	for _, ch := range "needle" {
		next, _ = sm.Update(tea.KeyPressMsg{Text: string(ch)})
		sm = next.(Model)
	}
	if sm.cursorRow == 0 {
		t.Fatalf("expected live search to jump away from hunk header row 0")
	}
	next, _ = sm.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	sm = next.(Model)
	if sm.cursorRow != 0 {
		t.Fatalf("expected Esc from hunk-header search to restore row 0, got %d", sm.cursorRow)
	}

	// 5. Mouse click clears armed 2-step confirmations; buildProgramResume inserts '--' before leading-dash reviewFile;
	// renderKindSelector highlights KindNote; header renders active changesFilter even with stale summary.Label;
	// isCollapsedGeneratedNotice rejects Truncated lockfiles.
	sm.quitConfirm = true
	sm.inlineDeleteConfirmID = "c1"
	sm.revertConfirmPath = "h.go"
	sm.revertConfirmHunk = "h.go:0"
	sm.statusMsg = "Press q again to quit"
	next, _ = sm.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 2, Y: 5})
	sm = next.(Model)
	if sm.quitConfirm || sm.inlineDeleteConfirmID != "" || sm.revertConfirmPath != "" || sm.revertConfirmHunk != "" || sm.statusMsg != "" {
		t.Fatalf("expected mouse click to clear all armed confirmations and stale statusMsg=%q", sm.statusMsg)
	}

	// Ctrl+O on an unavailable historical/deleted file refuses jump with clear status instead of broken view.
	sm.jumpStack = []jumpPoint{{path: "deleted-in-worktree.go", line: 10}}
	next, _ = sm.Update(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	sm = next.(Model)
	if sm.selectedPath == "deleted-in-worktree.go" || !strings.Contains(sm.statusMsg, "Cannot jump back") {
		t.Fatalf("expected Ctrl+O to refuse unavailable file, selected=%q status=%q", sm.selectedPath, sm.statusMsg)
	}

	// Async preview reload after silent/preserved diffLoadedMsg keeps cursor anchor instead of jumping to first hunk.
	sm.hasPendingPreviewAnchor = true
	sm.pendingPreviewAnchor = cursorAnchor{path: sm.selectedPath, hasLine: true, newLine: 2, relOffset: 1}
	key := sm.previewCacheKey(sm.selectedPath)
	next, _ = sm.Update(filePreviewLoadedMsg{seq: sm.loadSeq, key: key, lines: []string{"package h", "needle target"}})
	sm = next.(Model)
	if sm.hasPendingPreviewAnchor || sm.cursorRow < 0 || sm.cursorRow >= len(sm.rows) || sm.rows[sm.cursorRow].line == nil || sm.rows[sm.cursorRow].line.NewLine != 2 {
		t.Fatalf("expected handleFilePreviewLoaded to restore pendingPreviewAnchor at line 2, cursorRow=%d", sm.cursorRow)
	}

	revM := newModel(Options{RepoDir: t.TempDir(), ReviewFile: "-notes.md"})
	revM.resumeExe = "rexlens"
	revM.resumeDir = revM.repoDir
	if r := revM.buildProgramResume(); r == nil || !slices.Contains(r.Args, "--") || r.Args[len(r.Args)-1] != "-notes.md" {
		t.Fatalf("expected '--' separator before leading-dash reviewFile in ProgramResume, got %+v", r)
	}

	if pills := ansi.Strip(sm.renderKindSelector(comments.KindNote, true)); !strings.Contains(pills, "note") {
		t.Fatalf("expected renderKindSelector to include 'note' pill when editing KindNote, got %q", pills)
	}

	sm.scope = snapshot.ScopeUncommitted
	sm.changesFilter = snapshot.ChangesStaged
	sm.summary.Label = "stale-commit-hash"
	if hdr := ansi.Strip(sm.renderHeader()); !strings.Contains(hdr, "• staged") || strings.Contains(hdr, "stale-commit-hash") {
		t.Fatalf("expected header to render '• staged' rather than stale summary.Label, got %q", hdr)
	}

	truncLock := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files:      []snapshot.FileChange{{Path: "package-lock.json", Status: "M", Kind: snapshot.KindFile, Truncated: true, Additions: 200}},
	})
	if truncLock.isCollapsedGeneratedNotice() {
		t.Fatalf("expected Truncated lockfile not to match isCollapsedGeneratedNotice()")
	}
}
