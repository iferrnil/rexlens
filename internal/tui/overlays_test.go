package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func TestPasteMsgWorksAcrossAllTextInputs(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 28, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})

	m.mode = modeComment
	m.commentTarget = &snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 1, Text: "x"}
	next, _ := m.Update(tea.PasteMsg{Content: "line1\nline2\x1b[31m!"})
	m = next.(Model)
	if m.commentInput != "line1 line2!" {
		t.Fatalf("expected sanitized paste into commentInput, got %q", m.commentInput)
	}
	m.mode = modeNone

	m.mode = modeFilter
	next, _ = m.Update(tea.PasteMsg{Content: "main.go"})
	m = next.(Model)
	if m.filterQuery != "main.go" {
		t.Fatalf("expected paste into filterQuery, got %q", m.filterQuery)
	}
	m.mode = modeNone

	m.mode = modeSearch
	next, _ = m.Update(tea.PasteMsg{Content: "token"})
	m = next.(Model)
	if m.searchQuery != "token" {
		t.Fatalf("expected paste into searchQuery, got %q", m.searchQuery)
	}
	m.mode = modeNone

	m.mode = modeGrep
	m.grepInputFocused = true
	next, _ = m.Update(tea.PasteMsg{Content: "Needle"})
	m = next.(Model)
	if m.grepQuery != "Needle" {
		t.Fatalf("expected paste into grepQuery, got %q", m.grepQuery)
	}
	m.mode = modeNone

	m.mode = modePalette
	m.paletteCursor = 3
	next, _ = m.Update(tea.PasteMsg{Content: "split"})
	m = next.(Model)
	if m.paletteQuery != "split" || m.paletteCursor != 0 {
		t.Fatalf("expected paste into paletteQuery and cursor reset, got query=%q cursor=%d", m.paletteQuery, m.paletteCursor)
	}
}

func TestGrepOverlayLoadingErrorTruncatedStates(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 100, 24, Options{RepoDir: t.TempDir()}, snapshot.DiffSummary{})
	m.mode = modeGrep
	m.grepInputFocused = true
	m.grepQuery = "Needle"
	m.grepCursorPos = len("Needle")

	next, cmd := m.handleGrepKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.grepLoading || cmd == nil {
		t.Fatalf("expected enter in grep input to set grepLoading=true and return cmd")
	}
	outLoading, _ := m.renderGrepOverlay(m.contentHeight())
	plainLoading := ansi.Strip(outLoading)
	if !strings.Contains(plainLoading, "(searching…)") || !strings.Contains(plainLoading, "Searching repository...") {
		t.Fatalf("expected loading indicator in grep overlay, got:\n%s", plainLoading)
	}

	next, _ = m.Update(globalSearchMsg{
		hasSeq:    true,
		seq:       m.grepSeq,
		query:     "Needle",
		hits:      []SearchHit{{Path: "a.go", Line: 10, Text: "Needle()"}},
		truncated: true,
	})
	m = next.(Model)
	outTrunc, _ := m.renderGrepOverlay(m.contentHeight())
	if !strings.Contains(ansi.Strip(outTrunc), "(1+ matches, truncated)") {
		t.Fatalf("expected truncated count badge, got:\n%s", ansi.Strip(outTrunc))
	}

	next, _ = m.Update(globalSearchMsg{
		hasSeq: true,
		seq:    m.grepSeq,
		query:  "Needle",
		hits:   []SearchHit{},
	})
	m = next.(Model)
	outEmpty, _ := m.renderGrepOverlay(m.contentHeight())
	if !strings.Contains(ansi.Strip(outEmpty), "No matches found") {
		t.Fatalf("expected 'No matches found' when hits empty, got:\n%s", ansi.Strip(outEmpty))
	}
}

func TestCommentsOverlayLifecyclePreFocusConfirmWrapAndClicks(t *testing.T) {
	t.Parallel()

	// 1. Old-side comment formatting.
	if got := formatCommentLoc(comments.Comment{Path: "a.go", Side: comments.SideOld, StartLine: 7, EndLine: 7}); got != "a.go:old L7" {
		t.Fatalf("expected a.go:old L7, got %q", got)
	}
	if got := formatCommentLoc(comments.Comment{Path: "a.go", Side: comments.SideOld, StartLine: 7, EndLine: 9}); got != "a.go:old L7-9" {
		t.Fatalf("expected a.go:old L7-9, got %q", got)
	}

	// 2. Send lifecycle closes overlay only on non-err reload.
	m := newModel(Options{RepoDir: t.TempDir()})
	m.comments = []comments.Comment{{ID: "c1", Status: comments.StatusOpen, Body: "check"}}
	m.mode = modeCommentsList
	m.sending = true
	next, _ := m.Update(actionDoneMsg{fromSend: true, err: context.DeadlineExceeded})
	m = next.(Model)
	if m.mode != modeCommentsList || m.sending {
		t.Fatalf("expected failed send to keep commentsListMode open, mode=%v sending=%v", m.mode, m.sending)
	}
	m.sending = true
	next, _ = m.Update(actionDoneMsg{fromSend: true, reload: true, keepCursor: true, status: "Pasted 1 open comment(s)"})
	m = next.(Model)
	if m.mode == modeCommentsList || m.sending {
		t.Fatalf("expected successful send to close commentsListMode, mode=%v sending=%v", m.mode, m.sending)
	}

	// 3. Batch 2 P1 #11: pre-focus matching file/line, 2-step confirm for D/p, wrapped 2-line hints & multi-line body preview.
	longBody := "First detail about nil pointer check in parser loop followed by second detail about fallback behavior and recovery."
	summary := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			{Path: "a.go", Status: "M", Kind: snapshot.KindFile},
			{Path: "b.go", Status: "M", Kind: snapshot.KindFile},
		},
	}
	cm := newSizedTestModel(t, 82, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, MemoryComments: true}, summary)
	cm.selectedIdx = 1
	cm.selectedPath = "b.go"
	cm.comments = []comments.Comment{
		{ID: "c1", Path: "a.go", Side: comments.SideNew, StartLine: 3, Status: comments.StatusSent, Body: "already sent"},
		{ID: "c2", Path: "b.go", Side: comments.SideNew, StartLine: 12, Status: comments.StatusOpen, Body: longBody},
	}

	next, _ = cm.Update(tea.KeyPressMsg{Text: "m"})
	cm = next.(Model)
	if cm.mode != modeCommentsList || cm.commentsCursor != 1 {
		t.Fatalf("expected m to pre-focus comment c2 for selectedPath=b.go (idx=1), got mode=%v cursor=%d", cm.mode, cm.commentsCursor)
	}

	// Narrower width wraps comments overlay hints to 2 lines and wraps preview body without single-line clipping.
	hdrLines := cm.commentsOverlayHeaderLines(max(20, cm.width-4))
	if len(hdrLines) < 4 {
		t.Fatalf("expected wrapped 2-line hint header at width 82, got %d lines: %#v", len(hdrLines), hdrLines)
	}
	renderedOverlay := ansi.Strip(cm.renderCommentsOverlay(cm.contentHeight()))
	if !strings.Contains(renderedOverlay, "fallback behavior") {
		t.Fatalf("expected wrapped preview body to show multi-line tail 'fallback behavior', got:\n%s", renderedOverlay)
	}

	// First D arms confirmation, Esc cancels, second D executes delete.
	next, cmd := cm.Update(tea.KeyPressMsg{Text: "D"})
	cm = next.(Model)
	if cmd != nil || cm.commentsDeleteConfirmID != "c2" {
		t.Fatalf("expected first D to arm commentsDeleteConfirmID=c2 without cmd, got cmd=%v id=%q", cmd, cm.commentsDeleteConfirmID)
	}
	next, _ = cm.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	cm = next.(Model)
	if cm.commentsDeleteConfirmID != "" {
		t.Fatalf("expected Esc to clear commentsDeleteConfirmID, got %q", cm.commentsDeleteConfirmID)
	}
	next, _ = cm.Update(tea.KeyPressMsg{Text: "D"})
	cm = next.(Model)
	next, cmd = cm.Update(tea.KeyPressMsg{Text: "D"})
	cm = next.(Model)
	if cmd == nil || cm.commentsDeleteConfirmID != "" {
		t.Fatalf("expected second D to dispatch delete cmd and clear confirm, got cmd=%v id=%q", cmd, cm.commentsDeleteConfirmID)
	}

	// First p arms prune confirmation, second p executes prune.
	next, cmd = cm.Update(tea.KeyPressMsg{Text: "p"})
	cm = next.(Model)
	if cmd != nil || !cm.commentsPruneConfirm {
		t.Fatalf("expected first p to arm commentsPruneConfirm without cmd, got cmd=%v confirm=%v", cmd, cm.commentsPruneConfirm)
	}
	next, cmd = cm.Update(tea.KeyPressMsg{Text: "p"})
	cm = next.(Model)
	if cmd == nil || cm.commentsPruneConfirm {
		t.Fatalf("expected second p to dispatch prune cmd and clear confirm, got cmd=%v confirm=%v", cmd, cm.commentsPruneConfirm)
	}

	// Clicking row 0 inside comments overlay hits c1 even when hint bar wrapped to 2 lines.
	cm.commentsCursor = 1
	clickY := 3 + len(hdrLines)
	next, _ = cm.Update(tea.MouseClickMsg{X: 10, Y: clickY, Button: tea.MouseLeft})
	cm = next.(Model)
	if cm.commentsCursor != 0 {
		t.Fatalf("expected click at list top Y=%d (after %d header lines) to select row 0, got cursor=%d", clickY, len(hdrLines), cm.commentsCursor)
	}
}

func TestBranchPickerOverlayAndCustomRef(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 36, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})

	next, _ := m.executePaletteAction("select-branch-base")
	nm := next.(Model)
	if nm.mode != modeBranchPicker {
		t.Fatal("expected modeBranchPicker active")
	}

	// Horizontal wheel and right-click copy must be ignored while branch picker is open.
	next, wheelCmd := nm.Update(tea.MouseWheelMsg{X: 60, Y: 10, Button: tea.MouseWheelRight})
	nm = next.(Model)
	if nm.hScroll != 0 || wheelCmd != nil {
		t.Fatalf("expected MouseWheelRight ignored in modeBranchPicker, hScroll=%d cmd=%v", nm.hScroll, wheelCmd)
	}
	next, rightCmd := nm.Update(tea.MouseClickMsg{X: 60, Y: 10, Button: tea.MouseRight})
	nm = next.(Model)
	if rightCmd != nil {
		t.Fatalf("expected MouseRight ignored in modeBranchPicker, got cmd=%v", rightCmd)
	}

	next, _ = nm.Update(branchRefsLoadedMsg{refs: []string{"main", "develop", "release/v2"}})
	nm = next.(Model)
	if len(nm.filteredBranchRefs()) != 3 {
		t.Fatalf("expected 3 branch refs, got %v", nm.filteredBranchRefs())
	}

	for _, ch := range "dev" {
		next, _ = nm.Update(tea.KeyPressMsg{Text: string(ch)})
		nm = next.(Model)
	}
	if filtered := nm.filteredBranchRefs(); len(filtered) != 1 || filtered[0] != "develop" {
		t.Fatalf("expected filtered=[develop], got %v", filtered)
	}

	next, cmd := nm.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	nm = next.(Model)
	if nm.mode == modeBranchPicker || nm.scope != snapshot.ScopeBranch || nm.branchBase != "develop" || cmd == nil {
		t.Fatalf("expected ScopeBranch with branchBase=develop and reload cmd, got mode=%v scope=%s base=%q cmd=%v",
			nm.mode, nm.scope, nm.branchBase, cmd)
	}
}

func TestLipGlossCompositorFloatingModalsAndHelpLegend(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{{
			Path:      "main.go",
			Status:    "M",
			Kind:      snapshot.KindFile,
			Additions: 1,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1 +1 @@",
				OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "UNDERLYING_DIFF_SENTINEL"}},
			}},
		}},
	}
	m := newSizedTestModel(t, 120, 36, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "changed"}, summary)

	// 1. Command Palette on wide terminal renders as centered modal over base diff + cursor inside box.
	next, _ := m.Update(tea.KeyPressMsg{Text: ":"})
	pm := next.(Model)
	pv := pm.View()
	plainPalette := ansi.Strip(pv.Content)
	if !strings.Contains(plainPalette, "Command Palette") || !strings.Contains(plainPalette, "UNDERLYING_DIFF_SENTINEL") {
		t.Fatalf("expected palette modal overlaid on underlying diff, got:\n%s", plainPalette)
	}
	palRect := pm.modalBoxRect(modalPalette, pm.contentHeight())
	if !palRect.floating || pv.Cursor == nil || pv.Cursor.X < palRect.x || pv.Cursor.X >= palRect.x+palRect.boxW {
		t.Fatalf("expected cursor inside floating palette rect %+v, got cursor=%+v", palRect, pv.Cursor)
	}

	// 2. Help modal composes over base, includes ! C T G risk legend & s/| split alias, scrolls, and closes on outside click.
	helpText := ansi.Strip(strings.Join(m.helpBodyLines(), "\n"))
	if !strings.Contains(helpText, "! C T G") || !strings.Contains(helpText, "s/|") {
		t.Fatalf("expected help legend for '! C T G' and split alias 's/|', got:\n%s", helpText)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "?"})
	hm := next.(Model)
	plainHelp := ansi.Strip(hm.View().Content)
	if !strings.Contains(plainHelp, "Shortcuts") || !strings.Contains(plainHelp, "UNDERLYING_DIFF_SENTINEL") {
		t.Fatalf("expected help modal overlaid on underlying diff, got:\n%s", plainHelp)
	}
	hm.scrollHelp(10000)
	if hm.helpScroll != hm.maxHelpScroll() || hm.maxHelpScroll() <= 0 {
		t.Fatalf("expected help scroll clamped to positive maxHelpScroll, got %d / %d", hm.helpScroll, hm.maxHelpScroll())
	}
	next, _ = hm.Update(tea.MouseClickMsg{X: 0, Y: hm.overlayHeaderLines(), Button: tea.MouseLeft})
	hm = next.(Model)
	if hm.mode == modeHelp {
		t.Fatal("expected click outside floating help modal to close help")
	}

	// 3. Branch Base Picker floats and closes on outside click.
	next, _ = m.executePaletteAction("select-branch-base")
	bm := next.(Model)
	next, _ = bm.Update(branchRefsLoadedMsg{refs: []string{"main", "develop"}})
	bm = next.(Model)
	plainBranch := ansi.Strip(bm.View().Content)
	if !strings.Contains(plainBranch, "Switch Branch Base") || !strings.Contains(plainBranch, "UNDERLYING_DIFF_SENTINEL") {
		t.Fatalf("expected branch picker overlaid on underlying diff, got:\n%s", plainBranch)
	}
	next, _ = bm.Update(tea.MouseClickMsg{X: 0, Y: bm.overlayHeaderLines(), Button: tea.MouseLeft})
	bm = next.(Model)
	if bm.mode == modeBranchPicker {
		t.Fatal("expected click outside floating branch picker to close it")
	}

	// 4. Comments panel and Repo Search float over base diff on wide terminal and close on outside click.
	next, _ = m.Update(tea.KeyPressMsg{Text: "m"})
	cm := next.(Model)
	plainComments := ansi.Strip(cm.View().Content)
	if !strings.Contains(plainComments, "Comments") || !strings.Contains(plainComments, "UNDERLYING_DIFF_SENTINEL") {
		t.Fatalf("expected comments modal overlaid on underlying diff, got:\n%s", plainComments)
	}
	cmtRect := cm.modalBoxRect(modalComments, cm.contentHeight())
	if !cmtRect.floating {
		t.Fatalf("expected comments modal to float at 120x36, got %+v", cmtRect)
	}
	next, _ = cm.Update(tea.MouseClickMsg{X: 0, Y: cm.overlayHeaderLines(), Button: tea.MouseLeft})
	cm = next.(Model)
	if cm.mode == modeCommentsList {
		t.Fatal("expected click outside floating comments modal to close it")
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	gm := next.(Model)
	plainGrep := ansi.Strip(gm.View().Content)
	if !strings.Contains(plainGrep, "Repo Search") || !strings.Contains(plainGrep, "UNDERLYING_DIFF_SENTINEL") {
		t.Fatalf("expected repo search modal overlaid on underlying diff, got:\n%s", plainGrep)
	}
	grepRect := gm.modalBoxRect(modalGrep, gm.contentHeight())
	if !grepRect.floating {
		t.Fatalf("expected repo search modal to float at 120x36, got %+v", grepRect)
	}
	next, _ = gm.Update(tea.MouseClickMsg{X: 0, Y: gm.overlayHeaderLines(), Button: tea.MouseLeft})
	gm = next.(Model)
	if gm.mode == modeGrep {
		t.Fatal("expected click outside floating grep modal to close it")
	}

	// 5. Narrow terminal falls back to full-area (floating=false).
	narrow := m
	narrow.width = 80
	narrow.height = 24
	if narrowRect := narrow.modalBoxRect(modalPalette, narrow.contentHeight()); narrowRect.floating {
		t.Fatalf("expected narrow terminal (<90 cols) to fall back to non-floating modal, got %+v", narrowRect)
	}
}

func TestQuickOpenCtrlPAndCtrlCQuitAcrossOverlays(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 25, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "all"}, snapshot.DiffSummary{
		Scope:    snapshot.ScopeUncommitted,
		AllFiles: []string{"alpha.go", "beta.go"},
	})

	next, _ := m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.selectedPath != "beta.go" || m.treeCursor < 0 || m.treeRows[m.treeCursor].path != "beta.go" {
		t.Fatalf("expected Quick Open to select beta.go and sync treeCursor, got path=%q cursor=%d", m.selectedPath, m.treeCursor)
	}

	// Sidebar `/` persistent filter keeps filterQuery after Enter, restricts `]` stepping, and clears on Esc.
	fm := newSizedTestModel(t, 120, 25, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "changed"}, snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			{Path: "alpha.go", Status: "M", Kind: snapshot.KindFile},
			{Path: "pkg/mod_a.go", Status: "M", Kind: snapshot.KindFile},
			{Path: "pkg/mod_b.go", Status: "M", Kind: snapshot.KindFile},
		},
	})
	fm.activePane = focusFiles
	next, _ = fm.Update(tea.KeyPressMsg{Text: "/"})
	fm = next.(Model)
	if fm.mode != modeFilter || !fm.filterPersistent {
		t.Fatalf("expected '/' in sidebar to enter persistent filterMode, got mode=%v persistent=%v", fm.mode, fm.filterPersistent)
	}
	for _, ch := range "mod_" {
		next, _ = fm.Update(tea.KeyPressMsg{Text: string(ch)})
		fm = next.(Model)
	}
	next, _ = fm.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	fm = next.(Model)
	if fm.mode == modeFilter || fm.filterQuery != "mod_" || fm.selectedPath != "pkg/mod_a.go" {
		t.Fatalf("expected Enter in persistent filter to keep filterQuery='mod_' and open pkg/mod_a.go, got mode=%v query=%q path=%q",
			fm.mode, fm.filterQuery, fm.selectedPath)
	}
	next, _ = fm.Update(tea.KeyPressMsg{Text: "]"})
	fm = next.(Model)
	if fm.selectedPath != "pkg/mod_b.go" {
		t.Fatalf("expected ']' to advance to next filtered file pkg/mod_b.go, got %q", fm.selectedPath)
	}
	next, _ = fm.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	fm = next.(Model)
	if fm.filterQuery != "" || fm.filterPersistent {
		t.Fatalf("expected Esc to clear persistent tree filter, got query=%q persistent=%v", fm.filterQuery, fm.filterPersistent)
	}

	for _, mode := range []uiMode{modeFilter, modeGrep, modeSearch, modeComment} {
		tm := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
		tm.mode = mode
		_, cmd := tm.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		if cmd == nil {
			t.Fatalf("expected Ctrl+C to return quit cmd in mode %d", mode)
		}
		if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
			t.Fatalf("expected tea.QuitMsg for Ctrl+C in mode %d", mode)
		}
	}
}
