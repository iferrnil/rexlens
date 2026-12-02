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
	if m.commentInput != "line1\nline2!" {
		t.Fatalf("expected sanitized multiline paste into commentInput, got %q", m.commentInput)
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

func TestCommentsModalCheckboxClickAndReviewContext(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeBranch,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{Path: "a.go", Status: "M", Kind: snapshot.KindFile},
			{Path: "b.go", Status: "M", Kind: snapshot.KindFile},
		},
	}
	m := newSizedTestModel(t, 120, 30, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeBranch}, summary)
	m.comments = []comments.Comment{
		{
			ID:            "c1",
			Path:          "a.go",
			Side:          comments.SideNew,
			StartLine:     3,
			Status:        comments.StatusOpen,
			Body:          "branch comment",
			ReviewContext: "Review Context: `branch-diff` (`feat` vs `main`, merge-base `abc1234`)\nTarget: Edit files directly.",
		},
		{
			ID:        "c2",
			Path:      "b.go",
			Side:      comments.SideNew,
			StartLine: 7,
			Status:    comments.StatusOpen,
			Body:      "second comment",
		},
	}

	next, _ := m.Update(tea.KeyPressMsg{Text: "m"})
	m = next.(Model)
	if m.mode != modeCommentsList {
		t.Fatalf("expected modeCommentsList open")
	}

	overlayPlain := ansi.Strip(m.renderCommentsOverlay(m.contentHeight()))
	if !strings.Contains(overlayPlain, "branch-diff (feat vs main, merge-base abc1234)") {
		t.Fatalf("expected compact ReviewContext in comments preview, got:\n%s", overlayPlain)
	}

	// Left click on row 1's `[ ]` checkbox toggles selection without jumping or closing.
	rect := m.modalBoxRect(modalComments, m.contentHeight())
	hdrLines := len(m.commentsOverlayHeaderLines(rect.innerW))
	row1Y := m.overlayHeaderLines() + rect.y + 1 + hdrLines + 1
	checkboxX := rect.x + 1 + 3
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: checkboxX, Y: row1Y})
	m = next.(Model)
	if m.mode != modeCommentsList || !m.commentsSelected["c2"] || m.commentsCursor != 1 {
		t.Fatalf("expected checkbox click to toggle c2 selection without closing, mode=%v sel=%v cursor=%d", m.mode, m.commentsSelected, m.commentsCursor)
	}

	// Second click on body text column of row 1 jumps & closes modal.
	bodyX := rect.x + 1 + 20
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: bodyX, Y: row1Y})
	m = next.(Model)
	if m.mode != modeNone || m.selectedPath != "b.go" {
		t.Fatalf("expected body click on selected row to jump to b.go and close modal, mode=%v path=%q", m.mode, m.selectedPath)
	}
}

func TestFilterClickCommitsAndSearchClickMovesCursor(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{Path: "alpha.go", Status: "M", Kind: snapshot.KindFile, Hunks: []snapshot.Hunk{{Header: "@@ -1 +1 @@", Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "a"}}}}},
			{Path: "beta.go", Status: "M", Kind: snapshot.KindFile, Hunks: []snapshot.Hunk{{Header: "@@ -1 +1 @@", Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "b"}}}}},
		},
	}
	m := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "changed"}, summary)

	// Ctrl+P opens filter; clicking beta.go row in sidebar opens beta.go and focuses diff.
	next, _ := m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	m = next.(Model)
	betaRow := -1
	for i, tr := range m.treeRows {
		if tr.path == "beta.go" {
			betaRow = i
			break
		}
	}
	if betaRow < 0 {
		t.Fatalf("expected beta.go in treeRows")
	}
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 5, Y: 3 + betaRow})
	m = next.(Model)
	if m.mode != modeNone || m.selectedPath != "beta.go" || m.activePane != focusDiff {
		t.Fatalf("expected clicking sidebar row in modeFilter to open beta.go, mode=%v path=%q pane=%v", m.mode, m.selectedPath, m.activePane)
	}

	// Clicking outside sidebar rows cancels persistent filter cleanly.
	m.activePane = focusFiles
	next, _ = m.Update(tea.KeyPressMsg{Text: "/"})
	m = next.(Model)
	m.filterQuery = "beta"
	m.rebuildTree()
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.sidebarWidth() + 5, Y: 5})
	m = next.(Model)
	if m.mode != modeNone || m.filterQuery != "" {
		t.Fatalf("expected clicking outside sidebar in modeFilter to cancel filter, mode=%v query=%q", m.mode, m.filterQuery)
	}
}

func TestCommentFloatingModalKindClickMultiLineAndEmptyOutsideDismiss(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "app.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,1 +1,1 @@",
				OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "func run() error {"}},
			}},
		}},
	}
	m := newSizedTestModel(t, 120, 28, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	m.fullContext = false
	m.rebuildDiffRows()
	m.activePane = focusDiff
	m.cursorRow = 1

	next, _ := m.Update(tea.KeyPressMsg{Text: "c"})
	m = next.(Model)
	if m.mode != modeComment {
		t.Fatalf("expected modeComment open")
	}

	view := m.View()
	plain := ansi.Strip(view.Content)
	if !strings.Contains(plain, "Comment app.go:1") || !strings.Contains(plain, "│ func run() error {") {
		t.Fatalf("expected floating comment modal with file title and snippet preview, got:\n%s", plain)
	}
	if view.Cursor == nil {
		t.Fatalf("expected cursor inside floating comment composer")
	}

	// Shift+Enter inserts newline instead of submitting.
	for _, ch := range "line one" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	m = next.(Model)
	for _, ch := range "line two" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	if m.mode != modeComment || m.commentInput != "line one\nline two" {
		t.Fatalf("expected Shift+Enter to insert newline without closing, mode=%v input=%q", m.mode, m.commentInput)
	}

	// Clicking "suggestion" pill selects KindSuggestion.
	rect := m.modalBoxRect(modalComment, m.contentHeight())
	kindY := m.overlayHeaderLines() + rect.y + 2
	suggX := rect.x + 2 + len(" issue ") + len(" question ") + 2
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: suggX, Y: kindY})
	m = next.(Model)
	if m.commentKind != comments.KindSuggestion {
		t.Fatalf("expected clicking suggestion pill to switch commentKind, got %q", m.commentKind)
	}

	// Non-empty draft is protected against outside click.
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1, Y: 1})
	m = next.(Model)
	if m.mode != modeComment || m.commentInput != "line one\nline two" {
		t.Fatalf("expected non-empty draft preserved on outside click, mode=%v input=%q", m.mode, m.commentInput)
	}

	// Empty composer dismisses cleanly on outside click.
	m.commentInput = ""
	m.commentCursor = 0
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 1, Y: 1})
	m = next.(Model)
	if m.mode != modeNone {
		t.Fatalf("expected empty comment modal dismissed on outside click, mode=%v", m.mode)
	}
}

func TestLiveDiffSearchIncrementalCountAndZeroMatchRetention(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "search.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,4 +1,4 @@",
				OldStart: 1, OldCount: 4, NewStart: 1, NewCount: 4,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package demo"},
					{Kind: snapshot.LineAdd, NewLine: 2, Text: "needle alpha"},
					{Kind: snapshot.LineContext, OldLine: 3, NewLine: 3, Text: "middle"},
					{Kind: snapshot.LineAdd, NewLine: 4, Text: "needle beta"},
				},
			}},
		}},
	}
	m := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	m.fullContext = false
	m.rebuildDiffRows()
	m.activePane = focusDiff
	m.cursorRow = 3 // row "middle"

	next, _ := m.Update(tea.KeyPressMsg{Text: "/"})
	m = next.(Model)
	for _, ch := range "needle" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	if len(m.searchMatches) != 2 || m.searchMatchIdx != 0 || m.cursorRow != m.searchMatches[0] {
		t.Fatalf("expected live search to find 2 matches and preview match 0, matches=%v idx=%d cursor=%d", m.searchMatches, m.searchMatchIdx, m.cursorRow)
	}
	if foot := ansi.Strip(m.renderFooter()); !strings.Contains(foot, "[1/2") {
		t.Fatalf("expected live footer counter '[1/2', got %q", foot)
	}

	// Arrow Down steps live preview to 2/2.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	if m.searchMatchIdx != 1 || m.cursorRow != m.searchMatches[1] {
		t.Fatalf("expected Down in modeSearch to preview match 1, idx=%d cursor=%d", m.searchMatchIdx, m.cursorRow)
	}

	// Typing typo yields 0 matches; Enter stays in modeSearch so user can fix query.
	next, _ = m.Update(tea.KeyPressMsg{Text: "Z"})
	m = next.(Model)
	if len(m.searchMatches) != 0 || !strings.Contains(ansi.Strip(m.renderFooter()), "[0 matches") {
		t.Fatalf("expected 0 matches badge, len=%d footer=%q", len(m.searchMatches), ansi.Strip(m.renderFooter()))
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeSearch {
		t.Fatalf("expected Enter on 0 matches to stay in modeSearch, got mode=%v", m.mode)
	}

	// Esc clears search and restores cursor anchor to row 3 ("middle").
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.mode != modeNone || m.searchQuery != "" || m.cursorRow != 3 {
		t.Fatalf("expected Esc to clear search and restore saved cursor row 3, mode=%v query=%q row=%d", m.mode, m.searchQuery, m.cursorRow)
	}
}

func TestGrepClickPromptAndBackspaceRefocusesInput(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 28, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	m.mode = modeGrep
	m.grepInputFocused = false
	m.grepQuery = "hello"
	m.grepCursorPos = 5
	m.grepHits = []SearchHit{{Path: "a.go", Line: 1, Text: "hello world"}}

	// Clicking prompt row refocuses input without activating list item.
	rect := m.modalBoxRect(modalGrep, m.contentHeight())
	promptY := m.overlayHeaderLines() + rect.y + 2
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: rect.x + 12, Y: promptY})
	m = next.(Model)
	if !m.grepInputFocused || m.mode != modeGrep {
		t.Fatalf("expected clicking grep prompt row to refocus input, focused=%v mode=%v", m.grepInputFocused, m.mode)
	}

	// When list is focused, Backspace switches back to input and deletes last char.
	m.grepInputFocused = false
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = next.(Model)
	if !m.grepInputFocused || m.grepQuery != "hell" {
		t.Fatalf("expected Backspace on grep list to refocus input and delete char, focused=%v query=%q", m.grepInputFocused, m.grepQuery)
	}
}

func TestCommentsOverlayDisplaysAgentBadgeAndHeaderCount(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 28, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
	})
	m.mode = modeCommentsList
	m.comments = []comments.Comment{
		{ID: "a1", Path: "main.go", Side: comments.SideNew, StartLine: 10, EndLine: 10, Kind: comments.KindNote, Author: "agy", Status: comments.StatusOpen, Body: "agent note here"},
		{ID: "h1", Path: "main.go", Side: comments.SideNew, StartLine: 20, EndLine: 20, Kind: comments.KindIssue, Author: "human", Status: comments.StatusOpen, Body: "human issue here"},
	}
	m.recomputeDerivedCaches()
	m.commentsOpenOnly = true
	m.commentsCursor = 0

	overlay := ansi.Strip(m.renderCommentsOverlay(m.contentHeight()))
	if !strings.Contains(overlay, "2 open (1 agent) / 2 total") {
		t.Fatalf("expected agent count in comments overlay header, got:\n%s", overlay)
	}
	if !strings.Contains(overlay, "[@agy]") || !strings.Contains(overlay, "[note]") {
		t.Fatalf("expected [@agy] [note] badge in comments overlay list and preview, got:\n%s", overlay)
	}
}

func TestP2OverlayInputMultiselectAndGrepClickGuards(t *testing.T) {
	t.Parallel()

	// 1. Cursor-only Left arrow in modeSearch preserves stepped searchMatchIdx instead of resetting to 0.
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "s.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,3 +1,3 @@",
				OldStart: 1, OldCount: 3, NewStart: 1, NewCount: 3,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineAdd, NewLine: 1, Text: "needle one"},
					{Kind: snapshot.LineContext, OldLine: 2, NewLine: 2, Text: "mid"},
					{Kind: snapshot.LineAdd, NewLine: 3, Text: "needle two"},
				},
			}},
		}},
	}
	m := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	m.fullContext = false
	m.rebuildDiffRows()
	next, _ := m.Update(tea.KeyPressMsg{Text: "/"})
	m = next.(Model)
	for _, ch := range "needle" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	if m.searchMatchIdx != 1 {
		t.Fatalf("expected match index 1 before Left arrow, got %d", m.searchMatchIdx)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	m = next.(Model)
	if m.searchMatchIdx != 1 {
		t.Fatalf("expected Left arrow in modeSearch to keep searchMatchIdx=1, got %d", m.searchMatchIdx)
	}

	// 2. Hidden filtered-out selected comment is excluded from selectedCommentsList/Count, and Enter clears selection.
	m.mode = modeCommentsList
	m.comments = []comments.Comment{
		{ID: "r1", Path: "s.go", Side: comments.SideNew, StartLine: 1, Status: comments.StatusResolved, Body: "done"},
		{ID: "o1", Path: "s.go", Side: comments.SideNew, StartLine: 3, Status: comments.StatusOpen, Body: "open"},
	}
	m.commentsSelected = map[string]bool{"r1": true}
	m.commentsOpenOnly = true
	if m.selectedCommentsCount() != 0 || len(m.selectedCommentsList()) != 0 {
		t.Fatalf("expected hidden resolved selection excluded under Filter: open, count=%d", m.selectedCommentsCount())
	}
	m.commentsSelected["o1"] = true
	m.commentsCursor = 0
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.mode != modeNone || len(m.commentsSelected) != 0 {
		t.Fatalf("expected Enter jump in comments modal to close and clear selection, mode=%v sel=%v", m.mode, m.commentsSelected)
	}

	// 3. Clicking row 0 in modeGrep while input is focused focuses list without prematurely jumping.
	m.mode = modeGrep
	m.grepInputFocused = true
	m.grepCursor = 0
	m.grepHits = []SearchHit{{Path: "s.go", Line: 1, Text: "needle one"}}
	rect := m.modalBoxRect(modalGrep, m.contentHeight())
	row0Y := m.overlayHeaderLines() + rect.y + 1 + 3
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: rect.x + 10, Y: row0Y})
	m = next.(Model)
	if m.mode != modeGrep || m.grepInputFocused {
		t.Fatalf("expected first click on grep row 0 from input focus to stay in modeGrep and focus list, mode=%v focused=%v", m.mode, m.grepInputFocused)
	}
}
