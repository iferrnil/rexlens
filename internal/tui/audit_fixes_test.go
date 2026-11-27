package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexeditor/internal/snapshot"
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

	// Sidebar height must equal exact contentHeight()+2 without wrapping selected rows.
	sidebarLines := strings.Split(ansi.Strip(m.renderSidebar(m.contentHeight())), "\n")
	wantLines := m.contentHeight() + 2
	if len(sidebarLines) != wantLines {
		t.Fatalf("expected sidebar height %d without wrapped selected rows, got %d:\n%s", wantLines, len(sidebarLines), strings.Join(sidebarLines, "\n"))
	}
}

func TestPasteMsgWorksAcrossAllTextInputs(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 28})
	m = next.(Model)

	m.commentMode = true
	m.commentTarget = &snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 1, Text: "x"}
	next, _ = m.Update(tea.PasteMsg{Content: "line1\nline2\x1b[31m!"})
	m = next.(Model)
	if m.commentInput != "line1 line2!" {
		t.Fatalf("expected sanitized paste into commentInput, got %q", m.commentInput)
	}
	m.commentMode = false

	m.filterMode = true
	next, _ = m.Update(tea.PasteMsg{Content: "main.go"})
	m = next.(Model)
	if m.filterQuery != "main.go" {
		t.Fatalf("expected paste into filterQuery, got %q", m.filterQuery)
	}
	m.filterMode = false

	m.searchMode = true
	next, _ = m.Update(tea.PasteMsg{Content: "token"})
	m = next.(Model)
	if m.searchQuery != "token" {
		t.Fatalf("expected paste into searchQuery, got %q", m.searchQuery)
	}
	m.searchMode = false

	m.grepMode = true
	m.grepInputFocused = true
	next, _ = m.Update(tea.PasteMsg{Content: "Needle"})
	m = next.(Model)
	if m.grepQuery != "Needle" {
		t.Fatalf("expected paste into grepQuery, got %q", m.grepQuery)
	}
	m.grepMode = false

	m.paletteMode = true
	m.paletteCursor = 3
	next, _ = m.Update(tea.PasteMsg{Content: "split"})
	m = next.(Model)
	if m.paletteQuery != "split" || m.paletteCursor != 0 {
		t.Fatalf("expected paste into paletteQuery and cursor reset, got query=%q cursor=%d", m.paletteQuery, m.paletteCursor)
	}
}

func TestDeferredSilentReloadDoesNotPoisonFingerprintAndSendingFlagStaysIsolated(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	diffA := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "app.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1 +1 @@",
				OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "v1"}},
			}},
		}},
	}
	next, _ = m.Update(diffLoadedMsg{summary: diffA, fingerprint: "fp-A"})
	m = next.(Model)

	// Enter visualMode (busy) and receive silent reload with fp-B.
	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	diffB := diffA
	diffB.Files = []snapshot.FileChange{{
		Path:   "app.go",
		Status: "M",
		Kind:   snapshot.KindFile,
		Hunks: []snapshot.Hunk{{
			Header:   "@@ -1 +1 @@",
			OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
			Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "v2"}},
		}},
	}}
	next, _ = m.Update(diffLoadedMsg{summary: diffB, fingerprint: "fp-B", silent: true})
	m = next.(Model)
	if m.fingerprint != "fp-A" || !m.pendingUpdate {
		t.Fatalf("expected fingerprint preserved as fp-A while busy and pendingUpdate=true, got fp=%q pending=%v", m.fingerprint, m.pendingUpdate)
	}

	// Non-send actionDoneMsg (e.g. copyAsyncCmd) must NOT clear m.sending.
	m.sending = true
	next, _ = m.Update(actionDoneMsg{status: "Copied"})
	m = next.(Model)
	if !m.sending {
		t.Fatalf("expected non-send actionDoneMsg not to clear m.sending")
	}

	// Exiting visualMode and receiving fp-B again applies diffB cleanly.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: diffB, fingerprint: "fp-B", silent: true})
	m = next.(Model)
	if m.fingerprint != "fp-B" || m.pendingUpdate {
		t.Fatalf("expected deferred fp-B reload applied after exit, got fp=%q pending=%v", m.fingerprint, m.pendingUpdate)
	}
}

func TestSplitDeletionActionsLeftSearchWrapDedupAndAlignedDivider(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	m = next.(Model)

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
	next, _ = m.Update(diffLoadedMsg{summary: diff})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if !m.isSplitActive() {
		t.Fatalf("expected split active at width 160")
	}

	// Row 1 pairs oldModifiedSide | newAddedSide.
	// Row 2 pairs oldOnlyDeletedNeedle | <nil>: single-row copy ('y') and comment ('c') must work on pure-deletion row.
	m.cursorRow = 2
	code, cnt := m.extractSelectedCode()
	if cnt != 1 || code != "oldOnlyDeletedNeedle" {
		t.Fatalf("expected extractSelectedCode on pure-deletion split row, got cnt=%d code=%q", cnt, code)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "c"})
	m = next.(Model)
	if !m.commentMode || m.commentTarget == nil || m.commentTarget.OldLine != 2 {
		t.Fatalf("expected 'c' on pure-deletion split row to open comment targeting OldLine 2, got mode=%v target=%+v", m.commentMode, m.commentTarget)
	}
	m.commentMode = false

	// '/' search finds deleted-side needle in split mode.
	m.searchQuery = "oldOnlyDeletedNeedle"
	m.computeSearchMatches()
	if len(m.searchMatches) != 1 || m.searchMatches[0] != 2 {
		t.Fatalf("expected split search to match left-side deletion at row 2, got %v", m.searchMatches)
	}

	// Render width equality between nil cell and populated cell in split view.
	colW := 30
	nilCell := m.renderSplitCell("split.go", nil, colW, true, false)
	popCell := m.renderSplitCell("split.go", &snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 1, Text: "hi"}, colW, false, false)
	if ansi.StringWidth(nilCell) != colW || ansi.StringWidth(popCell) != colW {
		t.Fatalf("expected equal split cell width %d, got nil=%d pop=%d", colW, ansi.StringWidth(nilCell), ansi.StringWidth(popCell))
	}

	// Wrap deduplication: wrapped continuation chunks must count once in searchMatches.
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

func TestAsyncJumpPreservedAndReviewReloadRefreshes(t *testing.T) {
	t.Parallel()

	// 1. Async filePreviewLoadedMsg preserves pendingJumpLine in commit view.
	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeCommit})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)
	m.summary = snapshot.DiffSummary{
		Scope:    snapshot.ScopeCommit,
		HeadRef:  "deadbeef",
		AllFiles: []string{"big.go"},
	}
	cmd := m.openFileAtLine("big.go", 4)
	if cmd == nil || m.pendingJumpLine != 4 {
		t.Fatalf("expected async preview cmd and pendingJumpLine=4, got cmd=%v jump=%d", cmd != nil, m.pendingJumpLine)
	}
	key := m.previewCacheKey("big.go")
	next, _ = m.Update(filePreviewLoadedMsg{
		seq:   m.loadSeq,
		key:   key,
		lines: []string{"line 1", "line 2", "line 3", "line 4 target", "line 5"},
	})
	m = next.(Model)
	if m.pendingJumpLine != 0 || m.cursorRow != 3 {
		t.Fatalf("expected cursor landed on line 4 (row 3) and pendingJumpLine cleared, got row=%d jump=%d", m.cursorRow, m.pendingJumpLine)
	}

	// 2. Single-file review 'r' reload actually reads updated disk content.
	dir := t.TempDir()
	plan := filepath.Join(dir, "PLAN.md")
	if err := os.WriteFile(plan, []byte("first version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rev := newModel(Options{RepoDir: dir, ReviewFile: "PLAN.md", MemoryComments: true})
	next, _ = rev.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	rev = next.(Model)
	next, _ = rev.Update(loadReviewFileCmd(rev.loadSeq, dir, "PLAN.md", rev.commentStore, false)())
	rev = next.(Model)
	if err := os.WriteFile(plan, []byte("updated version on disk\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	next, rCmd := rev.Update(tea.KeyPressMsg{Text: "r"})
	rev = next.(Model)
	if rCmd == nil {
		t.Fatalf("expected 'r' in review mode to return async reload command")
	}
	next, _ = rev.Update(rCmd())
	rev = next.(Model)
	if !strings.Contains(ansi.Strip(rev.View().Content), "updated version on disk") {
		t.Fatalf("expected updated disk content after 'r' in review mode, got:\n%s", ansi.Strip(rev.View().Content))
	}
}

func TestKeymapQuickOpenWheelWindowAndRexFallback(t *testing.T) {
	// 1. KeySpec accepts literal " ", and reassigned keys are pruned from old action.
	cfg, err := ParseKeyBindingsJSON(`{"toggleReviewed": " ", "quickOpen": "f"}`)
	if err != nil {
		t.Fatal(err)
	}
	km := NewKeymap(cfg)
	if !km.Matches(actToggleReviewed, "space") || km.Primary(actToggleReviewed) != "Space" {
		t.Fatalf("expected literal space string to bind Space, got %q", km.Primary(actToggleReviewed))
	}
	if km.Primary(actToggleFullContext) != "—" || km.Matches(actToggleFullContext, "f") {
		t.Fatalf("expected stolen key 'f' removed from toggleFullContext, got primary=%q", km.Primary(actToggleFullContext))
	}

	// 2. Quick Open down/enter selects 2nd file and syncs treeCursor.
	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "all"})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: snapshot.DiffSummary{
		Scope:    snapshot.ScopeUncommitted,
		AllFiles: []string{"alpha.go", "beta.go"},
	}})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.selectedPath != "beta.go" || m.treeCursor < 0 || m.treeRows[m.treeCursor].path != "beta.go" {
		t.Fatalf("expected Quick Open to select beta.go and sync treeCursor, got path=%q cursor=%d", m.selectedPath, m.treeCursor)
	}

	// 3. Horizontal wheel left/right adjusts hScroll instead of scrolling diffScroll down.
	m.wrapLines = false
	m.diffScroll = 0
	m.activePane = focusDiff
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelRight, X: 60, Y: 10})
	m = next.(Model)
	if m.diffScroll != 0 || m.hScroll != 4 {
		t.Fatalf("expected MouseWheelRight to increase hScroll=4 without changing diffScroll, got diff=%d h=%d", m.diffScroll, m.hScroll)
	}

	// 4. Sliding cursor window keeps cursor offset within max width.
	longText := strings.Repeat("abcde", 20)
	win, cursorCol := sliceTextWindow(longText, len([]rune(longText)), 24)
	if ansi.StringWidth(win) > 24 || cursorCol >= 24 || cursorCol <= 0 || !strings.HasPrefix(win, "…") {
		t.Fatalf("unexpected sliding cursor window: width=%d cursorCol=%d text=%q", ansi.StringWidth(win), cursorCol, win)
	}

	// 5. Closed CLI fallbackBlock falls back to live peer block in Rex session view.
	binDir := t.TempDir()
	viewPayload, err := json.Marshal(map[string]any{
		"windows": []any{map[string]any{
			"layers": []any{map[string]any{
				"kind": "tiled",
				"blocks": []any{
					map[string]any{"block_id": "self-blk"},
					map[string]any{"block_id": "live-peer"},
				},
			}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rexScript := "#!/bin/sh\nprintf '%s\\n' '" + string(viewPayload) + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_SESSION", "sess-1")
	t.Setenv("REX_BLOCK", "self-blk")
	gotSess, gotBlk := loadSourcePane(t.Context(), t.TempDir(), "sess-1", "closed-fallback-blk")
	if gotSess != "sess-1" || gotBlk != "live-peer" {
		t.Fatalf("expected closed fallbackBlock to resolve live peer, got sess=%q blk=%q", gotSess, gotBlk)
	}

	// 6. Unchanged file preview >= 10000 lines in wrap mode aligns continuation gutter with 5-digit line numbers.
	mWrap := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	mWrap.wrapLines = true
	next, _ = mWrap.Update(tea.WindowSizeMsg{Width: 48, Height: 24})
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
	first10k := ansi.Strip(mWrap.rows[9999].text)
	cont10k := ansi.Strip(mWrap.rows[10000].text)
	if strings.Index(first10k, "│") != strings.Index(cont10k, "│") {
		t.Fatalf("expected 10000-line wrap continuation gutter aligned with line 10000:\nfirst=%q\ncont =%q", first10k, cont10k)
	}
}

func TestJumpChangeBlocksWrapProgressAndIndependentFromSearch(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 16})
	m = next.(Model)

	hunkLines := make([]snapshot.DiffLine, 0, 20)
	hunkLines = append(hunkLines, snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 1, Text: "firstChange needle"})
	for ln := 2; ln <= 10; ln++ {
		hunkLines = append(hunkLines, snapshot.DiffLine{Kind: snapshot.LineContext, OldLine: ln, NewLine: ln, Text: "ctx"})
	}
	hunkLines = append(hunkLines, snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 11, Text: "secondSubBlock"})
	for ln := 12; ln <= 15; ln++ {
		hunkLines = append(hunkLines, snapshot.DiffLine{Kind: snapshot.LineContext, OldLine: ln, NewLine: ln, Text: "needle ctx"})
	}
	hunkLines = append(hunkLines, snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 16, Text: "thirdSubBlock"})

	next, _ = m.Update(diffLoadedMsg{summary: snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "jumps.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,16 +1,16 @@",
				OldStart: 1, OldCount: 16, NewStart: 1, NewCount: 16,
				Lines: hunkLines,
			}},
		}},
	}})
	m = next.(Model)

	// Starts at hunk header (stop 1/3). '}' steps to secondSubBlock, then thirdSubBlock, then wraps to top.
	next, _ = m.Update(tea.KeyPressMsg{Text: "}"})
	m = next.(Model)
	if m.rows[m.cursorRow].line == nil || m.rows[m.cursorRow].line.Text != "secondSubBlock" || m.statusMsg != "Change 2/3" {
		t.Fatalf("expected '}' to land on secondSubBlock (Change 2/3), got row=%d status=%q", m.cursorRow, m.statusMsg)
	}
	if m.diffScroll >= m.cursorRow || m.diffScroll == 0 {
		t.Fatalf("expected viewport scrolled with context above cursorRow=%d, got diffScroll=%d", m.cursorRow, m.diffScroll)
	}

	next, _ = m.Update(tea.KeyPressMsg{Text: "}"})
	m = next.(Model)
	if m.rows[m.cursorRow].line == nil || m.rows[m.cursorRow].line.Text != "thirdSubBlock" || m.statusMsg != "Change 3/3" {
		t.Fatalf("expected second '}' to land on thirdSubBlock (Change 3/3), got row=%d status=%q", m.cursorRow, m.statusMsg)
	}

	next, _ = m.Update(tea.KeyPressMsg{Text: "}"})
	m = next.(Model)
	if m.cursorRow != 0 || !strings.Contains(m.statusMsg, "Change 1/3") || !strings.Contains(m.statusMsg, "wrapped to top") {
		t.Fatalf("expected '}' at last change to wrap to top (Change 1/3), got row=%d status=%q", m.cursorRow, m.statusMsg)
	}

	next, _ = m.Update(tea.KeyPressMsg{Text: "{"})
	m = next.(Model)
	if m.rows[m.cursorRow].line == nil || m.rows[m.cursorRow].line.Text != "thirdSubBlock" || !strings.Contains(m.statusMsg, "Change 3/3") || !strings.Contains(m.statusMsg, "wrapped to bottom") {
		t.Fatalf("expected '{' at top to wrap to bottom (Change 3/3), got row=%d status=%q", m.cursorRow, m.statusMsg)
	}

	// While '/' search is active, 'n' jumps search matches whereas '{' / '}' still jump change blocks.
	m.searchQuery = "needle"
	m.computeSearchMatches()
	m.cursorRow = 0
	next, _ = m.Update(tea.KeyPressMsg{Text: "n"})
	m = next.(Model)
	if m.rows[m.cursorRow].line == nil || !strings.Contains(m.rows[m.cursorRow].line.Text, "needle") {
		t.Fatalf("expected 'n' to jump search match while searching, got row=%d", m.cursorRow)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "}"})
	m = next.(Model)
	if m.rows[m.cursorRow].line == nil || m.rows[m.cursorRow].line.Text != "thirdSubBlock" || m.statusMsg != "Change 3/3" {
		t.Fatalf("expected '}' to jump change blocks even during active search, got row=%d status=%q", m.cursorRow, m.statusMsg)
	}
}
