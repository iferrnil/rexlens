package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexeditor/internal/comments"
	"github.com/lang/rexeditor/internal/snapshot"
)

func TestModelResponsiveLayoutAndTreeSideToggle(t *testing.T) {
	t.Parallel()

	m := newModel(Options{
		RepoDir:  ".",
		Scope:    snapshot.ScopeUncommitted,
		TreeSide: TreeLeft,
	})

	summary := snapshot.DiffSummary{
		Scope:          snapshot.ScopeUncommitted,
		TotalFiles:     1,
		TotalAdditions: 1,
		TotalDeletions: 1,
		Files: []snapshot.FileChange{
			{
				Path:      "main.go",
				Status:    "M",
				Kind:      snapshot.KindFile,
				Additions: 1,
				Deletions: 1,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -1,2 +1,2 @@ package main",
						OldStart: 1,
						OldCount: 2,
						NewStart: 1,
						NewCount: 2,
						Lines: []snapshot.DiffLine{
							{Kind: snapshot.LineDel, OldLine: 1, Text: "const x = 1"},
							{Kind: snapshot.LineAdd, NewLine: 1, Text: "const x = 2"},
						},
					},
				},
			},
		},
	}

	next, _ := m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	// Wide pane shows sidebar on left.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)
	if !m.sidebarVisible() || m.treeSide != TreeLeft {
		t.Fatalf("expected left sidebar visible at width 120, got side=%s", m.treeSide)
	}
	if !m.isPointInSidebar(5) || m.isPointInSidebar(115) {
		t.Fatalf("unexpected hit-testing for left sidebar")
	}

	// Shift+B flips sidebar to right.
	next, _ = m.Update(tea.KeyPressMsg{Text: "B"})
	m = next.(Model)
	if m.treeSide != TreeRight {
		t.Fatalf("expected treeSide to flip to right, got %s", m.treeSide)
	}
	if m.isPointInSidebar(5) || !m.isPointInSidebar(115) {
		t.Fatalf("unexpected hit-testing for right sidebar")
	}

	view := m.View()
	if !strings.Contains(view.Content, "main.go") {
		t.Fatalf("expected rendered view to contain file name main.go")
	}

	// Narrow pane auto-hides sidebar.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 64, Height: 24})
	m = next.(Model)
	if m.sidebarVisible() {
		t.Fatalf("expected sidebar to auto-hide at narrow width 64")
	}
}

func TestParseEditorCommand(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		raw      string
		wantBin  string
		wantArgs []string
	}{
		{
			name:     "empty falls back to vi",
			raw:      "",
			wantBin:  "vi",
			wantArgs: []string{"+42", "/repo/main.go"},
		},
		{
			name:     "nvim with extra flags",
			raw:      "nvim -u NONE",
			wantBin:  "nvim",
			wantArgs: []string{"-u", "NONE", "+42", "/repo/main.go"},
		},
		{
			name:     "code without wait adds wait once",
			raw:      "code",
			wantBin:  "code",
			wantArgs: []string{"--wait", "--goto", "/repo/main.go:42"},
		},
		{
			name:     "code with wait does not duplicate wait",
			raw:      "code --wait",
			wantBin:  "code",
			wantArgs: []string{"--wait", "--goto", "/repo/main.go:42"},
		},
		{
			name:     "helix uses path:line",
			raw:      "/opt/homebrew/bin/hx",
			wantBin:  "/opt/homebrew/bin/hx",
			wantArgs: []string{"/repo/main.go:42"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotBin, gotArgs := parseEditorCommand(tc.raw, "/repo/main.go", 42)
			if gotBin != tc.wantBin {
				t.Fatalf("bin = %q, want %q", gotBin, tc.wantBin)
			}
			if !slices.Equal(gotArgs, tc.wantArgs) {
				t.Fatalf("args = %v, want %v", gotArgs, tc.wantArgs)
			}
		})
	}
}

func TestOpenExternalEditorBlocksDeletedFileAndPreservesCursor(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	m := newModel(Options{
		RepoDir: dir,
		Scope:   snapshot.ScopeUncommitted,
	})
	m.selectedPath = "deleted.go"

	next, cmd := m.openExternalEditor()
	m = next.(Model)
	if cmd != nil {
		t.Fatalf("expected nil cmd for deleted file")
	}
	if !strings.Contains(m.statusMsg, "does not exist") {
		t.Fatalf("expected missing-file warning, got %q", m.statusMsg)
	}

	// Verify keepCursor prevents jumpToFirstChange on reload after editor returns.
	m.rows = make([]renderedRow, 10)
	m.cursorRow = 7
	next, _ = m.Update(actionDoneMsg{status: "Returned from nvim", reload: true, keepCursor: true})
	m = next.(Model)
	if !m.preserveCursor {
		t.Fatalf("expected preserveCursor to be armed")
	}
}

func TestGlobalCommentsOverlayPreviewFilterAndJump(t *testing.T) {
	t.Parallel()

	m := newModel(Options{
		RepoDir: t.TempDir(),
		Scope:   snapshot.ScopeUncommitted,
	})

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{
				Path:   "a.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -1,1 +1,1 @@",
						NewStart: 1,
						NewCount: 1,
						Lines:    []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "const a = 1"}},
					},
				},
			},
			{
				Path:   "b.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -10,1 +10,1 @@",
						NewStart: 10,
						NewCount: 1,
						Lines:    []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 10, Text: "func target() {}"}},
					},
				},
			},
		},
	}

	cmts := []comments.Comment{
		{
			ID:        "c-1",
			Path:      "a.go",
			Side:      comments.SideNew,
			StartLine: 1,
			EndLine:   1,
			Snippet:   "const a = 1",
			Body:      "already resolved note",
			Status:    comments.StatusResolved,
		},
		{
			ID:        "c-2",
			Path:      "b.go",
			Side:      comments.SideNew,
			StartLine: 10,
			EndLine:   10,
			Snippet:   "func target() {}",
			Body:      "please add error check here",
			Status:    comments.StatusOpen,
		},
	}

	next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 28})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: summary, comments: cmts})
	m = next.(Model)

	if m.selectedPath != "a.go" {
		t.Fatalf("expected initial file a.go, got %q", m.selectedPath)
	}

	// Open global comments panel with C.
	next, _ = m.Update(tea.KeyPressMsg{Text: "C"})
	m = next.(Model)
	if !m.commentsListMode {
		t.Fatalf("expected commentsListMode to be active")
	}

	view := m.View().Content
	if !strings.Contains(view, "already resolved note") || !strings.Contains(view, "please add error check here") {
		t.Fatalf("expected overlay to show all comments")
	}

	// Filter to open-only with f.
	next, _ = m.Update(tea.KeyPressMsg{Text: "f"})
	m = next.(Model)
	if !m.commentsOpenOnly || len(m.filteredComments()) != 1 {
		t.Fatalf("expected open-only filter with 1 comment, got openOnly=%v count=%d", m.commentsOpenOnly, len(m.filteredComments()))
	}

	// Press Enter to jump across files to b.go:10.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.commentsListMode {
		t.Fatalf("expected commentsListMode to close after Enter")
	}
	if m.selectedPath != "b.go" {
		t.Fatalf("expected selectedPath b.go after jump, got %q", m.selectedPath)
	}
	if len(m.jumpStack) != 1 || m.jumpStack[0].path != "a.go" {
		t.Fatalf("expected jumpStack to record previous file a.go, got %+v", m.jumpStack)
	}
}

func TestMainstreamKeybindingsNoConflict(t *testing.T) {
	t.Parallel()

	m := newModel(Options{
		RepoDir: t.TempDir(),
		Scope:   snapshot.ScopeUncommitted,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)
	m.activePane = focusDiff
	m.hScroll = 16

	// h scrolls left instead of opening help.
	next, _ = m.Update(tea.KeyPressMsg{Text: "h"})
	m = next.(Model)
	if m.showHelp {
		t.Fatalf("h must not open help overlay")
	}
	if m.hScroll != 8 {
		t.Fatalf("expected h to scroll left to 8, got %d", m.hScroll)
	}

	// ? opens help and ? closes help.
	next, _ = m.Update(tea.KeyPressMsg{Text: "?"})
	m = next.(Model)
	if !m.showHelp {
		t.Fatalf("expected ? to open help overlay")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "?"})
	m = next.(Model)
	if m.showHelp {
		t.Fatalf("expected ? to close help overlay")
	}

	// / in diff pane opens in-file search; Ctrl+P opens file tree filter.
	next, _ = m.Update(tea.KeyPressMsg{Text: "/"})
	m = next.(Model)
	if !m.searchMode || m.filterMode {
		t.Fatalf("expected / in diff pane to open searchMode, got search=%v filter=%v", m.searchMode, m.filterMode)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.filterMode || m.activePane != focusFiles {
		t.Fatalf("expected Ctrl+P to open file filter, got filter=%v pane=%v", m.filterMode, m.activePane)
	}
}

func TestHelpScrollAndCommandPalette(t *testing.T) {
	t.Parallel()

	m := newModel(Options{
		RepoDir: t.TempDir(),
		Scope:   snapshot.ScopeUncommitted,
	})
	// Small height where help overlay must scroll to reach bottom actions.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 18})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Text: "?"})
	m = next.(Model)
	if !m.showHelp || m.helpScroll != 0 {
		t.Fatalf("expected help open at scroll 0")
	}
	topView := m.View().Content
	if strings.Contains(topView, "Edit comment in-place") {
		t.Fatalf("expected bottom help item to be scrolled off on short terminal")
	}

	// Scroll to bottom with G and verify bottom item is now visible.
	next, _ = m.Update(tea.KeyPressMsg{Text: "G"})
	m = next.(Model)
	if m.helpScroll == 0 {
		t.Fatalf("expected helpScroll > 0 after G")
	}
	bottomView := m.View().Content
	if !strings.Contains(bottomView, "Edit comment in-place") {
		t.Fatalf("expected bottom help item visible after scrolling to end")
	}

	// Close help, open Command Palette with :, filter for "split", and run it.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Text: ":"})
	m = next.(Model)
	if !m.paletteMode {
		t.Fatalf("expected paletteMode active after ':'")
	}
	for _, ch := range "split" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.paletteMode {
		t.Fatalf("expected paletteMode closed after Enter")
	}
	if !m.splitMode {
		t.Fatalf("expected splitMode toggled true via Command Palette")
	}
}

func TestSplitEdgeWhitespaceKeepsIndentationUniform(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in        string
		wantLead  string
		wantCore  string
		wantTrail string
	}{
		{in: "\t\t", wantLead: "\t\t", wantCore: "", wantTrail: ""},
		{in: "    ", wantLead: "    ", wantCore: "", wantTrail: ""},
		{in: "\tfooBar", wantLead: "\t", wantCore: "fooBar", wantTrail: ""},
		{in: "  foo bar  ", wantLead: "  ", wantCore: "foo bar", wantTrail: "  "},
		{in: "exact", wantLead: "", wantCore: "exact", wantTrail: ""},
	}

	for _, tc := range cases {
		lead, core, trail := splitEdgeWhitespace(tc.in)
		if lead != tc.wantLead || core != tc.wantCore || trail != tc.wantTrail {
			t.Fatalf("splitEdgeWhitespace(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tc.in, lead, core, trail, tc.wantLead, tc.wantCore, tc.wantTrail)
		}
	}
}

func TestPruneCompletedCommentsKeepsOpenOnly(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	store := comments.NewStore(repo)
	seed := []comments.Comment{
		{ID: "c-open", Path: "a.go", StartLine: 1, EndLine: 1, Body: "keep me", Status: comments.StatusOpen},
		{ID: "c-res", Path: "a.go", StartLine: 2, EndLine: 2, Body: "done", Status: comments.StatusResolved},
		{ID: "c-stale", Path: "b.go", StartLine: 3, EndLine: 3, Body: "old", Status: comments.StatusStale},
	}
	if err := store.Save(seed); err != nil {
		t.Fatalf("seed comments: %v", err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	cmd := m.pruneCompletedCommentsCmd()
	msg := cmd()
	done, ok := msg.(actionDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("unexpected prune result: %+v", msg)
	}
	if !strings.Contains(done.status, "Cleaned 2") {
		t.Fatalf("expected Cleaned 2 status, got %q", done.status)
	}

	remaining, err := store.Load()
	if err != nil {
		t.Fatalf("load remaining comments: %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != "c-open" {
		t.Fatalf("expected only c-open remaining, got %+v", remaining)
	}
}

func TestDiffClickAndRevertSafetyGuards(t *testing.T) {
	t.Parallel()

	m := newModel(Options{
		RepoDir: t.TempDir(),
		Scope:   snapshot.ScopeUncommitted,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{
			{
				Path:   "main.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -1,3 +1,3 @@",
						NewStart: 1,
						NewCount: 3,
						Lines: []snapshot.DiffLine{
							{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "line1"},
							{Kind: snapshot.LineAdd, NewLine: 2, Text: "line2"},
							{Kind: snapshot.LineContext, OldLine: 2, NewLine: 3, Text: "line3"},
						},
					},
				},
			},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)
	m.activePane = focusFiles

	// Left-click inside diff pane (X=60 is right of the left sidebar; Y=5 -> row 2 when topOffset=3).
	next, _ = m.Update(tea.MouseClickMsg{X: 60, Y: 5, Button: tea.MouseLeft})
	m = next.(Model)
	if m.activePane != focusDiff || m.cursorRow != 2 {
		t.Fatalf("expected click to focus diff and move cursor to row 2, got pane=%v row=%d", m.activePane, m.cursorRow)
	}

	// First X arms two-step confirmation instead of immediately reverting.
	next, cmd := m.Update(tea.KeyPressMsg{Text: "X"})
	m = next.(Model)
	if cmd != nil || m.revertConfirmPath != "main.go" {
		t.Fatalf("expected first X to arm confirmation without executing, got cmd=%v confirm=%q", cmd, m.revertConfirmPath)
	}

	// Esc cancels confirmation.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.revertConfirmPath != "" {
		t.Fatalf("expected Esc to clear revert confirmation")
	}

	// Commit Tree scope blocks both hunk and file revert.
	m.scope = snapshot.ScopeCommit
	next, cmd = m.Update(tea.KeyPressMsg{Text: "x"})
	m = next.(Model)
	if cmd != nil || !strings.Contains(m.statusMsg, "read-only") {
		t.Fatalf("expected read-only warning in commit scope, got cmd=%v status=%q", cmd, m.statusMsg)
	}
}

func TestSplitModeRendersInlineComments(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{
			{
				Path:   "main.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -1,1 +1,1 @@",
						OldStart: 1,
						NewStart: 1,
						Lines: []snapshot.DiffLine{
							{Kind: snapshot.LineDel, OldLine: 1, Text: "old := 1"},
							{Kind: snapshot.LineAdd, NewLine: 1, Text: "new := 2"},
						},
					},
				},
			},
		},
	}
	cmts := []comments.Comment{
		{
			ID:        "c-split",
			Path:      "main.go",
			Side:      comments.SideNew,
			StartLine: 1,
			EndLine:   1,
			Body:      "split comment visible",
			Status:    comments.StatusOpen,
		},
	}

	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: summary, comments: cmts})
	m = next.(Model)

	// Toggle split mode with s.
	next, _ = m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if !m.splitMode {
		t.Fatalf("expected splitMode true")
	}
	if !strings.Contains(m.View().Content, "split comment visible") {
		t.Fatalf("expected inline comment rendered in split mode")
	}
}

func TestSilentReloadDetectsFingerprintChangeWhenCommentCountUnchanged(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:   snapshot.ScopeUncommitted,
		BaseRef: "BASE1",
		HeadRef: "HEAD1",
		Files:   []snapshot.FileChange{{Path: "a.go", Status: "M", Kind: snapshot.KindFile}},
	}
	openCmt := []comments.Comment{{ID: "c1", Path: "a.go", Side: comments.SideNew, StartLine: 1, EndLine: 1, Body: "note", Status: comments.StatusOpen}}
	next, _ = m.Update(diffLoadedMsg{summary: summary, comments: openCmt, fingerprint: "fp-1"})
	m = next.(Model)

	// Same count (1) and same refs, only status changed externally + new fingerprint.
	resolvedCmt := []comments.Comment{{ID: "c1", Path: "a.go", Side: comments.SideNew, StartLine: 1, EndLine: 1, Body: "note", Status: comments.StatusResolved}}
	next, _ = m.Update(diffLoadedMsg{summary: summary, comments: resolvedCmt, fingerprint: "fp-2", silent: true})
	m = next.(Model)
	if m.comments[0].Status != comments.StatusResolved {
		t.Fatalf("expected silent reload with new fingerprint to update comment status, got %s", m.comments[0].Status)
	}
}

func TestEditCommentInPlaceAndMultilineBadge(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	store := comments.NewStore(repo)
	if err := store.Save([]comments.Comment{
		{ID: "c-edit", Path: "a.go", Side: comments.SideNew, StartLine: 10, EndLine: 15, Body: "old body", Status: comments.StatusOpen},
	}); err != nil {
		t.Fatalf("seed comment: %v", err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	m.comments, _ = store.Load()

	// Render multiline badge check.
	badge := m.renderInlineComment(m.comments[0], 100)
	if !strings.Contains(badge, "L10-15") {
		t.Fatalf("expected multiline range badge L10-15 in inline comment, got %q", badge)
	}

	// Edit from comments overlay via e.
	m.commentsListMode = true
	next, _ := m.Update(tea.KeyPressMsg{Text: "e"})
	m = next.(Model)
	if !m.commentMode || m.commentEditID != "c-edit" || m.commentInput != "old body" {
		t.Fatalf("expected comment edit mode armed, got mode=%v id=%q input=%q", m.commentMode, m.commentEditID, m.commentInput)
	}

	// Move Home, Ctrl+K clear, type updated body, Enter saves via updateCommentBodyCmd.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	m = next.(Model)
	for _, ch := range "fixed body" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected save cmd on Enter")
	}
	msg := cmd()
	done, ok := msg.(actionDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("unexpected update result: %+v", msg)
	}
	loaded, err := store.Load()
	if err != nil || len(loaded) != 1 || loaded[0].Body != "fixed body" {
		t.Fatalf("expected persisted updated body 'fixed body', got %+v (err=%v)", loaded, err)
	}
}

func TestExtractSelectedCodeAndHorizontalScrollHeader(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	l1 := snapshot.DiffLine{Kind: snapshot.LineContext, NewLine: 1, Text: "\tif x > 0 {"}
	l2 := snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 2, Text: "\t\treturn x"}
	m.rows = []renderedRow{
		{line: &l1},
		{line: &l1}, // wrapped continuation chunk of l1 must be deduplicated
		{isComment: true, commentID: "c1"},
		{line: &l2},
	}
	m.visualMode = true
	m.visualAnchor = 0
	m.cursorRow = 3

	got, cnt := m.extractSelectedCode()
	if cnt != 2 || got != "\tif x > 0 {\n\t\treturn x" {
		t.Fatalf("unexpected extracted code (%d lines): %q", cnt, got)
	}

	m.hScroll = 16
	header := m.renderHeader()
	if !strings.Contains(header, "col +16") {
		t.Fatalf("expected header to show horizontal scroll indicator 'col +16', got %q", header)
	}
}

func TestOverlayMouseClickSelectsAndActivates(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Text: ":"})
	m = next.(Model)
	if !m.paletteMode || m.paletteCursor != 0 {
		t.Fatalf("expected palette open at cursor 0")
	}

	// Click row index 2 (listTop=6 -> Y=8) selects item 2.
	next, _ = m.Update(tea.MouseClickMsg{X: 20, Y: 8, Button: tea.MouseLeft})
	m = next.(Model)
	if m.paletteCursor != 2 || !m.paletteMode {
		t.Fatalf("expected single click to move cursor to 2 without closing, got cursor=%d mode=%v", m.paletteCursor, m.paletteMode)
	}
}

func TestToggleFileReviewedAutoAdvancesAndInvalidatesOnEdit(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{
				Path:   "a.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{Header: "@@ -1,1 +1,1 @@", NewStart: 1, NewCount: 1, Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "v1"}}},
				},
			},
			{
				Path:   "b.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{Header: "@@ -1,1 +1,1 @@", NewStart: 1, NewCount: 1, Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "b1"}}},
				},
			},
		},
	}

	next, _ = m.Update(diffLoadedMsg{summary: summary, fingerprint: "fp-1"})
	m = next.(Model)
	if m.selectedPath != "a.go" {
		t.Fatalf("expected initial file a.go, got %q", m.selectedPath)
	}

	// Press Space in diff pane: marks a.go reviewed and auto-advances to b.go.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if !m.isFileReviewed("a.go") {
		t.Fatalf("expected a.go to be marked reviewed")
	}
	if m.selectedPath != "b.go" {
		t.Fatalf("expected auto-advance to b.go, got %q", m.selectedPath)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "✓ 1/2") || !strings.Contains(view, "✓ a.go") {
		t.Fatalf("expected header badge and sidebar checkmark for a.go, got:\n%s", view)
	}

	// Simulate agy editing a.go again: digest changes so reviewed checkmark invalidates automatically.
	summary.Files[0].Hunks[0].Lines[0].Text = "v2"
	next, _ = m.Update(diffLoadedMsg{summary: summary, fingerprint: "fp-2", silent: true})
	m = next.(Model)
	if m.isFileReviewed("a.go") {
		t.Fatalf("expected a.go reviewed mark to invalidate after new edit")
	}
}

func TestBranchScopeKeyAndReadOnlyRevertGuard(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	// Press 4 to switch to Branch scope.
	next, cmd := m.Update(tea.KeyPressMsg{Text: "4"})
	m = next.(Model)
	if m.scope != snapshot.ScopeBranch || cmd == nil {
		t.Fatalf("expected ScopeBranch and reload cmd on key '4', got scope=%s cmd=%v", m.scope, cmd)
	}

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeBranch,
		Label:      "vs main",
		TotalFiles: 1,
		Files: []snapshot.FileChange{
			{
				Path:   "feat.go",
				Status: "A",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{Header: "@@ -0,0 +1,1 @@", NewStart: 1, NewCount: 1, Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "package feat"}}},
				},
			},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	header := ansi.Strip(m.renderHeader())
	if !strings.Contains(header, "4:Branch") || !strings.Contains(header, "vs main") {
		t.Fatalf("expected header to render 4:Branch and vs main, got %q", header)
	}

	// Both hunk revert and file revert must be blocked as read-only in Branch scope.
	next, cmd = m.Update(tea.KeyPressMsg{Text: "x"})
	m = next.(Model)
	if cmd != nil || !strings.Contains(m.statusMsg, "read-only") {
		t.Fatalf("expected hunk revert read-only guard in branch scope, got cmd=%v status=%q", cmd, m.statusMsg)
	}

	next, cmd = m.Update(tea.KeyPressMsg{Text: "X"})
	m = next.(Model)
	if cmd != nil || !strings.Contains(m.statusMsg, "read-only") {
		t.Fatalf("expected file revert read-only guard in branch scope, got cmd=%v status=%q", cmd, m.statusMsg)
	}
}

func TestCommentKindTabCycleSaveAndRender(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{
			{
				Path:   "lock.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{Header: "@@ -1,1 +1,1 @@", NewStart: 1, NewCount: 1, Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "mu.Lock()"}}},
				},
			},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)
	m.activePane = focusDiff
	m.cursorRow = 1

	// Open comment input with c, press Tab once -> question.
	next, _ = m.Update(tea.KeyPressMsg{Text: "c"})
	m = next.(Model)
	if !m.commentMode || m.commentKind != comments.KindIssue {
		t.Fatalf("expected commentMode with default KindIssue")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if m.commentKind != comments.KindQuestion {
		t.Fatalf("expected Tab to cycle to KindQuestion, got %q", m.commentKind)
	}
	footer := ansi.Strip(m.renderFooter())
	if !strings.Contains(footer, "question") || !strings.Contains(footer, "issue") {
		t.Fatalf("expected footer prompt to display segmented kind selector with question, got %q", footer)
	}

	for _, ch := range "why lock here?" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected save cmd on Enter")
	}
	_ = cmd()

	loaded, err := comments.NewStore(repo).Load()
	if err != nil || len(loaded) != 1 || loaded[0].Kind != comments.KindQuestion {
		t.Fatalf("expected persisted KindQuestion comment, got %+v (err=%v)", loaded, err)
	}

	m.comments = loaded
	inline := ansi.Strip(m.renderInlineComment(loaded[0], 100))
	if !strings.Contains(inline, "[question]") {
		t.Fatalf("expected inline comment to show [question], got %q", inline)
	}
	overlay := ansi.Strip(m.renderCommentsOverlay(20))
	if !strings.Contains(overlay, "[question]") {
		t.Fatalf("expected comments overlay to show [question], got:\n%s", overlay)
	}
}

func TestGeneralCommentAndCompactExportToggle(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	store := comments.NewStore(repo)
	if err := store.Save([]comments.Comment{
		{ID: "c-1", Path: "a.go", Side: comments.SideNew, StartLine: 3, EndLine: 3, Body: "existing", Status: comments.StatusOpen},
	}); err != nil {
		t.Fatalf("seed comments: %v", err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)
	m.comments, _ = store.Load()
	m.commentsListMode = true

	// Press 'v' to toggle compact export mode.
	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	if !m.compactExport {
		t.Fatalf("expected compactExport true after 'v'")
	}
	if !strings.Contains(ansi.Strip(m.renderCommentsOverlay(20)), "compact") {
		t.Fatalf("expected comments overlay title to display compact mode")
	}

	// Press 'a' to add a general (overall) comment.
	next, _ = m.Update(tea.KeyPressMsg{Text: "a"})
	m = next.(Model)
	if !m.commentMode || !m.commentGeneral || m.commentsListMode {
		t.Fatalf("expected commentGeneral mode active, got mode=%v general=%v list=%v", m.commentMode, m.commentGeneral, m.commentsListMode)
	}
	if !strings.Contains(ansi.Strip(m.renderFooter()), "General") {
		t.Fatalf("expected footer to show General prompt")
	}

	for _, ch := range "split into smaller helpers" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected saveGeneralCommentCmd on Enter")
	}
	_ = cmd()

	loaded, err := store.Load()
	if err != nil || len(loaded) != 2 {
		t.Fatalf("expected 2 persisted comments, got %+v (err=%v)", loaded, err)
	}
	if loaded[1].Path != "" || loaded[1].StartLine != 0 || loaded[1].Body != "split into smaller helpers" {
		t.Fatalf("unexpected general comment payload: %+v", loaded[1])
	}

	m.comments = loaded
	m.commentsCursor = 1
	overlay := ansi.Strip(m.renderCommentsOverlay(20))
	if !strings.Contains(overlay, "general") || strings.Contains(overlay, ":0") {
		t.Fatalf("expected overlay to render 'general' without ':0', got:\n%s", overlay)
	}
}

func TestReviewSingleFileModeInMemoryZeroDiskIntrusion(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	planPath := filepath.Join(dir, "PLAN.md")
	planBody := "# Overview\nSome intro line\n## Phase 1\nDetails here\n"
	if err := os.WriteFile(planPath, []byte(planBody), 0o644); err != nil {
		t.Fatalf("write PLAN.md: %v", err)
	}

	m := newModel(Options{
		RepoDir:        dir,
		ReviewFile:     "PLAN.md",
		MemoryComments: true,
	})
	if !m.wrapLines || m.showSidebar || m.selectedPath != "PLAN.md" {
		t.Fatalf("unexpected review mode init: wrap=%v sidebar=%v path=%q", m.wrapLines, m.showSidebar, m.selectedPath)
	}

	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 26})
	m = next.(Model)
	msg := loadReviewFileCmd(dir, "PLAN.md", true, nil)()
	next, _ = m.Update(msg)
	m = next.(Model)

	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "rexeditor · review") || !strings.Contains(view, "PLAN.md") || !strings.Contains(view, "in-memory") {
		t.Fatalf("expected review header in view, got:\n%s", view)
	}

	// Open Outline ('o') and verify Markdown headings extracted.
	next, _ = m.Update(tea.KeyPressMsg{Text: "o"})
	m = next.(Model)
	if !m.outlineMode || len(m.outlineSymbols) != 2 || m.outlineSymbols[1].Name != "Phase 1" {
		t.Fatalf("expected 2 markdown headings in outline, got mode=%v syms=%+v", m.outlineMode, m.outlineSymbols)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// Add an in-memory comment on line 1 and ensure .git is NEVER created on disk.
	m.cursorRow = 0
	next, _ = m.Update(tea.KeyPressMsg{Text: "c"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	for _, ch := range "clarify goal" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected memory save cmd on Enter")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	if len(m.comments) != 1 || m.comments[0].Kind != comments.KindQuestion || m.comments[0].Body != "clarify goal" {
		t.Fatalf("unexpected in-memory comments: %+v", m.comments)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("expected zero .git directory creation in non-git review mode, got err=%v", err)
	}
	m.statusMsg = ""
	reviewFooter := ansi.Strip(m.renderFooter())
	if !strings.Contains(reviewFooter, "o headings") {
		t.Fatalf("expected dedicated review footer with 'o headings', got %q", reviewFooter)
	}
}

func TestUXSemanticPolish(t *testing.T) {
	t.Parallel()

	// 1. Opening 'm' with 0 comments works (unlocks adding a general comment cleanly).
	repo := t.TempDir()
	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Text: "m"})
	m = next.(Model)
	if !m.commentsListMode {
		t.Fatalf("expected 'm' to open comments panel even when 0 comments exist")
	}
	emptyView := ansi.Strip(m.renderCommentsOverlay(20))
	if !strings.Contains(emptyView, "press 'a' to add a general comment") {
		t.Fatalf("expected helpful empty-state prompt in comments overlay, got:\n%s", emptyView)
	}

	// 2. Seed a comment and press Tab in comments panel to cycle kind in-place (issue -> question).
	store := comments.NewStore(repo)
	if err := store.Save([]comments.Comment{
		{ID: "c1", Path: "a.go", Side: comments.SideNew, StartLine: 1, EndLine: 1, Kind: comments.KindIssue, Snippet: "const a = 1", Body: "check", Status: comments.StatusOpen},
	}); err != nil {
		t.Fatalf("seed comments: %v", err)
	}
	m.comments, _ = store.Load()
	m.commentsCursor = 0
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected update cmd when pressing Tab in comments panel")
	}
	_ = cmd()
	updated, err := store.Load()
	if err != nil || len(updated) != 1 || updated[0].Kind != comments.KindQuestion {
		t.Fatalf("expected Tab in comments panel to update Kind to question, got %+v (err=%v)", updated, err)
	}

	// 3. Toggle 'v' compact export shows immediate visual feedback in snippet preview.
	m.comments = updated
	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	compactView := ansi.Strip(m.renderCommentsOverlay(20))
	if !strings.Contains(compactView, "omitted in compact export") {
		t.Fatalf("expected compact preview notice after toggling 'v', got:\n%s", compactView)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// 4. Wide terminal comment footer shows all 4 segmented intent pills.
	m.commentMode = true
	m.commentGeneral = true
	m.commentKind = comments.KindSuggestion
	wideFooter := ansi.Strip(m.renderFooter())
	for _, pill := range []string{"issue", "question", "suggestion", "nit"} {
		if !strings.Contains(wideFooter, pill) {
			t.Fatalf("expected segmented pill %q in wide comment footer, got %q", pill, wideFooter)
		}
	}
	m.commentMode = false
	m.commentGeneral = false

	// 5. Reviewed file shows [✓ reviewed] badge in footer.
	m.statusMsg = ""
	fc := snapshot.FileChange{Path: "a.go", Status: "M", Kind: snapshot.KindFile}
	m.summary.Files = []snapshot.FileChange{fc}
	m.selectedIdx = 0
	m.selectedPath = "a.go"
	m.reviewedFiles["a.go"] = fileChangeDigest(fc)
	idleFooter := ansi.Strip(m.renderFooter())
	if !strings.Contains(idleFooter, "[✓ reviewed]") {
		t.Fatalf("expected [✓ reviewed] badge in footer, got %q", idleFooter)
	}
}

func TestGeneratedLockfileCollapseAndLazyRendering(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir()})
	m.width = 120
	m.height = 40
	m.loading = false
	m.activePane = focusDiff
	m.fullContext = false

	hunkLines := make([]snapshot.DiffLine, 0, 90)
	for i := range 90 {
		hunkLines = append(hunkLines, snapshot.DiffLine{
			Kind:    snapshot.LineAdd,
			NewLine: i + 1,
			Text:    fmt.Sprintf("github.com/example/pkg%d v1.0.0 h1:abc%d", i, i),
		})
	}

	m.summary = snapshot.DiffSummary{
		Files: []snapshot.FileChange{
			{
				Path:      "go.sum",
				Status:    "M",
				Kind:      snapshot.KindFile,
				Additions: 90,
				Hunks: []snapshot.Hunk{
					{Header: "@@ -1,0 +1,90 @@", Lines: hunkLines},
				},
			},
		},
	}
	m.selectedIdx = 0
	m.selectedPath = "go.sum"
	m.rebuildDiffRows()

	if len(m.rows) != 1 || m.rows[0].line != nil {
		t.Fatalf("expected large go.sum diff to collapse to 1 placeholder row, got %d rows", len(m.rows))
	}
	collapsed := ansi.Strip(m.renderDiffPane(10))
	if !strings.Contains(collapsed, "Generated/lockfile diff collapsed") || !strings.Contains(collapsed, "press Enter to expand") {
		t.Fatalf("expected collapse notice in diff pane, got:\n%s", collapsed)
	}

	// Press Enter to expand and verify lazy row specs are emitted when wrapLines=false.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if len(m.rows) < 90 {
		t.Fatalf("expected expanded go.sum rows >= 90, got %d", len(m.rows))
	}
	if m.rows[1].lazy == nil || m.rows[1].lazy.kind != lazyRowUnified {
		t.Fatalf("expected lazyRowUnified row when wrapLines=false, got %+v", m.rows[1].lazy)
	}
	if m.rows[1].text != "" {
		t.Fatalf("expected lazy row text to remain unrendered until viewport draw, got %q", m.rows[1].text)
	}
	paneOut := ansi.Strip(m.renderDiffPane(10))
	if !strings.Contains(paneOut, "github.com/example/pkg0") {
		t.Fatalf("expected viewport renderRowText to render visible lazy row, got:\n%s", paneOut)
	}

	// Split mode without wrapLines also emits lazy split rows and renders cleanly.
	m.splitMode = true
	m.rebuildDiffRows()
	if m.rows[1].lazy == nil || m.rows[1].lazy.kind != lazyRowSplit {
		t.Fatalf("expected lazyRowSplit row in splitMode, got %+v", m.rows[1].lazy)
	}
	splitOut := ansi.Strip(m.renderDiffPane(10))
	if !strings.Contains(splitOut, "github.com/example/pkg0") {
		t.Fatalf("expected split viewport renderRowText output, got:\n%s", splitOut)
	}
}

func TestStatusSentLifecycleToggleAndPrune(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), MemoryComments: true})
	m.width = 120
	m.height = 40
	m.comments = []comments.Comment{
		{ID: "c-sent", Path: "a.go", Side: comments.SideNew, StartLine: 1, EndLine: 1, Kind: comments.KindIssue, Body: "sent item", Status: comments.StatusSent},
		{ID: "c-open", Path: "a.go", Side: comments.SideNew, StartLine: 2, EndLine: 2, Kind: comments.KindQuestion, Body: "open item", Status: comments.StatusOpen},
	}

	if got := m.openCommentCount(); got != 1 {
		t.Fatalf("expected openCommentCount=1 when one is sent and one open, got %d", got)
	}

	overlay := ansi.Strip(m.renderCommentsOverlay(16))
	if !strings.Contains(overlay, "[sent]") || !strings.Contains(overlay, "sent item") {
		t.Fatalf("expected [sent] badge in comments overlay, got:\n%s", overlay)
	}

	// Mark open comments sent via markCommentsSent -> c-open transitions to StatusSent.
	msg := markCommentsSent(m.repoDir, true, m.comments, []string{"c-open"}, "Pasted")
	memMsg, ok := msg.(memoryCommentsMsg)
	if !ok {
		t.Fatalf("expected memoryCommentsMsg, got %T", msg)
	}
	next, _ := m.Update(memMsg)
	m = next.(Model)
	if got := m.openCommentCount(); got != 0 {
		t.Fatalf("expected openCommentCount=0 after markCommentsSent, got %d", got)
	}

	// Calling sendOpenCommentsToPane now explains why no unsent open comments remain.
	next, cmd := m.sendOpenCommentsToPane()
	m = next.(Model)
	if cmd != nil {
		t.Fatalf("expected nil cmd when no unsent open comments remain")
	}
	if !strings.Contains(m.statusMsg, "press t on a [sent] comment to re-open") {
		t.Fatalf("unexpected status message when only sent comments remain: %q", m.statusMsg)
	}

	// Toggle c-sent with toggleCommentStatusByID -> re-opens to StatusOpen.
	tMsg := m.toggleCommentStatusByID("c-sent")()
	next, _ = m.Update(tMsg)
	m = next.(Model)
	if m.comments[0].Status != comments.StatusOpen {
		t.Fatalf("expected toggling StatusSent to re-open comment, got %s", m.comments[0].Status)
	}

	// Prune removes remaining sent comment c-open while keeping re-opened c-sent.
	pMsg := m.pruneCompletedCommentsCmd()()
	next, _ = m.Update(pMsg)
	m = next.(Model)
	if len(m.comments) != 1 || m.comments[0].ID != "c-sent" {
		t.Fatalf("expected prune to drop StatusSent comment and keep StatusOpen, got %+v", m.comments)
	}
	if !strings.Contains(m.statusMsg, "sent/resolved/stale") {
		t.Fatalf("expected prune status to mention sent/resolved/stale, got %q", m.statusMsg)
	}
}
