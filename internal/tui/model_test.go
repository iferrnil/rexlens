package tui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
	"github.com/lang/rexlens/internal/watch"
)

func (m Model) renderFooter() string {
	s, _, _ := m.renderFooterWithCursor()
	return s
}

func newSizedTestModel(t *testing.T, w, h int, opts Options, summary snapshot.DiffSummary) Model {
	t.Helper()
	m := newModel(opts)
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = next.(Model)
	if len(summary.Files) > 0 || len(summary.AllFiles) > 0 || summary.Scope != "" || summary.HeadRef != "" {
		next, _ = m.Update(diffLoadedMsg{summary: summary})
		m = next.(Model)
	}
	return m
}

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
			wantArgs: []string{"+42", "--", "/repo/main.go"},
		},
		{
			name:     "nvim with extra flags",
			raw:      "nvim -u NONE",
			wantBin:  "nvim",
			wantArgs: []string{"-u", "NONE", "+42", "--", "/repo/main.go"},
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

	// Open global comments panel with m.
	next, _ = m.Update(tea.KeyPressMsg{Text: "m"})
	m = next.(Model)
	if m.mode != modeCommentsList {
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
	if m.mode == modeCommentsList {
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
	if m.mode == modeHelp {
		t.Fatalf("h must not open help overlay")
	}
	if m.hScroll != 8 {
		t.Fatalf("expected h to scroll left to 8, got %d", m.hScroll)
	}

	// ? opens help and ? closes help.
	next, _ = m.Update(tea.KeyPressMsg{Text: "?"})
	m = next.(Model)
	if m.mode != modeHelp {
		t.Fatalf("expected ? to open help overlay")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "?"})
	m = next.(Model)
	if m.mode == modeHelp {
		t.Fatalf("expected ? to close help overlay")
	}

	// / in diff pane opens in-file search; Ctrl+P opens file tree filter.
	next, _ = m.Update(tea.KeyPressMsg{Text: "/"})
	m = next.(Model)
	if m.mode != modeSearch {
		t.Fatalf("expected / in diff pane to open searchMode, got mode=%v", m.mode)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.mode != modeFilter || m.activePane != focusFiles {
		t.Fatalf("expected Ctrl+P to open file filter, got mode=%v pane=%v", m.mode, m.activePane)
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
	if m.mode != modeHelp || m.helpScroll != 0 {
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
	if m.mode != modePalette {
		t.Fatalf("expected paletteMode active after ':'")
	}
	for _, ch := range "split" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.mode == modePalette {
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
	badge := strings.Join(m.renderInlineCommentLines(m.comments[0], 100), "\n")
	if !strings.Contains(badge, "L10-15") {
		t.Fatalf("expected multiline range badge L10-15 in inline comment, got %q", badge)
	}

	// Edit from comments overlay via e.
	m.mode = modeCommentsList
	next, _ := m.Update(tea.KeyPressMsg{Text: "e"})
	m = next.(Model)
	if m.mode != modeComment || m.commentEditID != "c-edit" || m.commentInput != "old body" {
		t.Fatalf("expected comment edit mode armed, got mode=%v id=%q input=%q", m.mode, m.commentEditID, m.commentInput)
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
	if m.mode != modePalette || m.paletteCursor != 0 {
		t.Fatalf("expected palette open at cursor 0")
	}

	// Click row index 2 inside the centered palette modal selects item 2 without closing.
	rect := m.modalBoxRect(modalPalette, m.contentHeight())
	clickX := rect.x + 4
	clickY := m.overlayHeaderLines() + rect.y + 1 + 3 + 2
	next, _ = m.Update(tea.MouseClickMsg{X: clickX, Y: clickY, Button: tea.MouseLeft})
	m = next.(Model)
	if m.paletteCursor != 2 || m.mode != modePalette {
		t.Fatalf("expected single click to move cursor to 2 without closing, got cursor=%d mode=%v", m.paletteCursor, m.mode)
	}

	// Clicking outside the centered floating modal closes the palette cleanly.
	if rect.floating {
		next, _ = m.Update(tea.MouseClickMsg{X: 0, Y: m.overlayHeaderLines(), Button: tea.MouseLeft})
		m = next.(Model)
		if m.mode == modePalette {
			t.Fatalf("expected click outside modal to close palette")
		}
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
	hasReviewedRow := false
	for _, line := range strings.Split(view, "\n") {
		if strings.Contains(line, "a.go") && strings.Contains(line, "✓") {
			hasReviewedRow = true
			break
		}
	}
	if !strings.Contains(view, "1/2 ✓") || !hasReviewedRow {
		t.Fatalf("expected sidebar border counter '1/2 ✓' and sidebar checkmark for a.go, got:\n%s", view)
	}
	if strings.Contains(ansi.Strip(m.renderHeader()), "1/2 ✓") {
		t.Fatalf("expected header to omit duplicate reviewed badge when sidebar is visible")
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

	// Press 3 to switch to Branch scope.
	next, cmd := m.Update(tea.KeyPressMsg{Text: "3"})
	m = next.(Model)
	if m.scope != snapshot.ScopeBranch || cmd == nil {
		t.Fatalf("expected ScopeBranch and reload cmd on key '3', got scope=%s cmd=%v", m.scope, cmd)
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
	sidebar := ansi.Strip(m.renderSidebar(m.contentHeight()))
	if !strings.Contains(header, "3:Branch") || !strings.Contains(sidebar, "vs main ▾") {
		t.Fatalf("expected header 3:Branch and sidebar 'vs main ▾', got header=%q sidebar:\n%s", header, sidebar)
	}
	m.showSidebar = false
	if hiddenHdr := ansi.Strip(m.renderHeader()); !strings.Contains(hiddenHdr, "vs main") {
		t.Fatalf("expected header to show 'vs main' when sidebar hidden, got %q", hiddenHdr)
	}
	m.showSidebar = true

	// Both hunk revert and file revert must be blocked as uncommitted-only in Branch scope.
	next, cmd = m.Update(tea.KeyPressMsg{Text: "x"})
	m = next.(Model)
	if cmd != nil || !strings.Contains(m.statusMsg, "uncommitted changes only") {
		t.Fatalf("expected hunk revert uncommitted-only guard in branch scope, got cmd=%v status=%q", cmd, m.statusMsg)
	}

	next, cmd = m.Update(tea.KeyPressMsg{Text: "X"})
	m = next.(Model)
	if cmd != nil || !strings.Contains(m.statusMsg, "uncommitted changes only") {
		t.Fatalf("expected file revert uncommitted-only guard in branch scope, got cmd=%v status=%q", cmd, m.statusMsg)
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
	if m.mode != modeComment || m.commentKind != comments.KindIssue {
		t.Fatalf("expected commentMode with default KindIssue")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if m.commentKind != comments.KindQuestion {
		t.Fatalf("expected Tab to cycle to KindQuestion, got %q", m.commentKind)
	}
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "question") || !strings.Contains(view, "issue") {
		t.Fatalf("expected comment composer to display segmented kind selector with question, got:\n%s", view)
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
	inline := ansi.Strip(strings.Join(m.renderInlineCommentLines(loaded[0], 100), "\n"))
	if !strings.Contains(inline, "[question]") {
		t.Fatalf("expected inline comment to show [question], got %q", inline)
	}
	overlay := ansi.Strip(m.renderCommentsOverlay(20))
	if !strings.Contains(overlay, "[question]") {
		t.Fatalf("expected comments overlay to show [question], got:\n%s", overlay)
	}
}

func TestGeneralCommentCreationAndOverlay(t *testing.T) {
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
	m.mode = modeCommentsList

	// Press 'a' to add a general (overall) comment.
	next, _ = m.Update(tea.KeyPressMsg{Text: "a"})
	m = next.(Model)
	if m.mode != modeComment || !m.commentGeneral {
		t.Fatalf("expected commentGeneral mode active, got mode=%v general=%v", m.mode, m.commentGeneral)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "General") {
		t.Fatalf("expected comment composer modal to show General title")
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
	msg := loadReviewFileCmd(m.loadSeq, dir, "PLAN.md", m.commentStore, false)()
	next, _ = m.Update(msg)
	m = next.(Model)

	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "rexlens · review") || !strings.Contains(view, "PLAN.md") || !strings.Contains(view, "in-memory") {
		t.Fatalf("expected review header in view, got:\n%s", view)
	}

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
	next, reloadCmd := m.Update(cmd())
	m = next.(Model)
	if reloadCmd != nil {
		next, _ = m.Update(reloadCmd())
		m = next.(Model)
	}
	if len(m.comments) != 1 || m.comments[0].Kind != comments.KindQuestion || m.comments[0].Body != "clarify goal" {
		t.Fatalf("unexpected in-memory comments: %+v", m.comments)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("expected zero .git directory creation in non-git review mode, got err=%v", err)
	}
	m.statusMsg = ""
	reviewFooter := ansi.Strip(m.renderFooter())
	if !strings.Contains(reviewFooter, "/ find") || !strings.Contains(reviewFooter, "c comment") || !strings.Contains(reviewFooter, "? help") {
		t.Fatalf("expected dedicated concise review footer with find/comment/help hints, got %q", reviewFooter)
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
	if m.mode != modeCommentsList {
		t.Fatalf("expected 'm' to open comments panel even when 0 comments exist")
	}
	emptyView := ansi.Strip(m.renderCommentsOverlay(20))
	if !strings.Contains(emptyView, "press 'a' to add a general comment") {
		t.Fatalf("expected helpful empty-state prompt in comments overlay, got:\n%s", emptyView)
	}

	// 2. Seed a comment: Tab toggles filter (open/all) safely without mutating Kind; K cycles Kind (issue -> question).
	store := comments.NewStore(repo)
	if err := store.Save([]comments.Comment{
		{ID: "c1", Path: "a.go", Side: comments.SideNew, StartLine: 1, EndLine: 1, Kind: comments.KindIssue, Snippet: "const a = 1", Body: "check", Status: comments.StatusOpen},
	}); err != nil {
		t.Fatalf("seed comments: %v", err)
	}
	m.comments, _ = store.Load()
	m.commentsCursor = 0
	next, tabCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if tabCmd != nil || !m.commentsOpenOnly {
		t.Fatalf("expected Tab in comments panel to toggle commentsOpenOnly without disk mutation, openOnly=%v cmd=%v", m.commentsOpenOnly, tabCmd)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if m.commentsOpenOnly {
		t.Fatalf("expected second Tab to restore commentsOpenOnly=false")
	}

	next, cmd := m.Update(tea.KeyPressMsg{Text: "K"})
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected update cmd when pressing K in comments panel")
	}
	_ = cmd()
	updated, err := store.Load()
	if err != nil || len(updated) != 1 || updated[0].Kind != comments.KindQuestion {
		t.Fatalf("expected K in comments panel to update Kind to question, got %+v (err=%v)", updated, err)
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// 3. Floating comment composer modal shows all 4 segmented intent pills.
	m.mode = modeComment
	m.commentGeneral = true
	m.commentKind = comments.KindSuggestion
	wideView := ansi.Strip(m.View().Content)
	for _, pill := range []string{"issue", "question", "suggestion", "nit"} {
		if !strings.Contains(wideView, pill) {
			t.Fatalf("expected segmented pill %q in comment modal, got:\n%s", pill, wideView)
		}
	}
	m.mode = modeNone
	m.commentGeneral = false

	// 5. Reviewed file shows [✓ reviewed] badge in diff top border at normal width, and in footer in compact mode.
	m.statusMsg = ""
	fc := snapshot.FileChange{Path: "a.go", Status: "M", Kind: snapshot.KindFile}
	m.summary.Files = []snapshot.FileChange{fc}
	m.selectedIdx = 0
	m.selectedPath = "a.go"
	m.reviewedFiles["a.go"] = fileChangeDigest(fc)
	diffPane := ansi.Strip(m.renderDiffPane(m.contentHeight()))
	if !strings.Contains(diffPane, "[✓ reviewed]") {
		t.Fatalf("expected [✓ reviewed] badge in diff top border, got:\n%s", diffPane)
	}
	m.width = 48
	m.height = 18
	compactFooter := ansi.Strip(m.renderFooter())
	if !strings.Contains(compactFooter, "[✓ reviewed]") {
		t.Fatalf("expected [✓ reviewed] badge in compact footer, got %q", compactFooter)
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
	seed := []comments.Comment{
		{ID: "c-sent", Path: "a.go", Side: comments.SideNew, StartLine: 1, EndLine: 1, Kind: comments.KindIssue, Body: "sent item", Status: comments.StatusSent},
		{ID: "c-open", Path: "a.go", Side: comments.SideNew, StartLine: 2, EndLine: 2, Kind: comments.KindQuestion, Body: "open item", Status: comments.StatusOpen},
	}
	if err := m.commentStore.Save(seed); err != nil {
		t.Fatalf("seed memory store: %v", err)
	}
	m.comments, _ = m.commentStore.Load()

	if got := m.openCommentCount(); got != 1 {
		t.Fatalf("expected openCommentCount=1 when one is sent and one open, got %d", got)
	}

	overlay := ansi.Strip(m.renderCommentsOverlay(16))
	if !strings.Contains(overlay, "[sent]") || !strings.Contains(overlay, "sent item") {
		t.Fatalf("expected [sent] badge in comments overlay, got:\n%s", overlay)
	}

	// Mark open comments sent via markCommentsSent -> c-open transitions to StatusSent.
	msg := markCommentsSent(m.commentStore, []string{"c-open"}, "Pasted")
	done, ok := msg.(actionDoneMsg)
	if !ok || !done.reload {
		t.Fatalf("expected actionDoneMsg{reload:true}, got %+v", msg)
	}
	m.comments, _ = m.commentStore.Load()
	if got := m.openCommentCount(); got != 0 {
		t.Fatalf("expected openCommentCount=0 after markCommentsSent, got %d", got)
	}

	// Calling sendOpenCommentsToPane now explains why no unsent open comments remain.
	next, cmd := m.sendOpenCommentsToPane()
	m = next.(Model)
	if cmd != nil {
		t.Fatalf("expected nil cmd when no unsent open comments remain")
	}
	if !strings.Contains(m.statusMsg, "No unsent open comments") {
		t.Fatalf("unexpected status message when only sent comments remain: %q", m.statusMsg)
	}

	// Toggle c-sent with toggleCommentStatusByID -> re-opens to StatusOpen.
	tMsg := m.toggleCommentStatusByID("c-sent")()
	next, _ = m.Update(tMsg)
	m = next.(Model)
	m.comments, _ = m.commentStore.Load()
	if m.comments[0].Status != comments.StatusOpen {
		t.Fatalf("expected toggling StatusSent to re-open comment, got %s", m.comments[0].Status)
	}

	// Prune removes remaining sent comment c-open while keeping re-opened c-sent.
	pMsg := m.pruneCompletedCommentsCmd()()
	next, _ = m.Update(pMsg)
	m = next.(Model)
	m.comments, _ = m.commentStore.Load()
	if len(m.comments) != 1 || m.comments[0].ID != "c-sent" {
		t.Fatalf("expected prune to drop StatusSent comment and keep StatusOpen, got %+v", m.comments)
	}
	if !strings.Contains(m.statusMsg, "sent/resolved/stale") {
		t.Fatalf("expected prune status to mention sent/resolved/stale, got %q", m.statusMsg)
	}
}

func TestMouseDragSelectHeaderTabClickAndOverlayWheel(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			{
				Path:   "app.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -1,3 +1,3 @@",
						NewStart: 1,
						Lines: []snapshot.DiffLine{
							{Kind: snapshot.LineAdd, NewLine: 1, Text: "lineOne()"},
							{Kind: snapshot.LineAdd, NewLine: 2, Text: "lineTwo()"},
							{Kind: snapshot.LineAdd, NewLine: 3, Text: "lineThree()"},
						},
					},
				},
			},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	// Plain left-click on row 1 selects line without activating visualMode.
	// Row 0 is hunk header; topOffset is 3, so Y=4,X=50 -> row 1 in diff pane ("lineOne()").
	next, _ = m.Update(tea.MouseClickMsg{X: 50, Y: 4, Button: tea.MouseLeft})
	m = next.(Model)
	if m.visualMode || m.cursorRow != 1 || !m.mouseDragging {
		t.Fatalf("expected single click on row 1 with mouseDragging=true and visualMode=false, got row=%d visual=%v drag=%v", m.cursorRow, m.visualMode, m.mouseDragging)
	}

	// Drag down to Y=6 (row 3: "lineThree()") activates multi-line visualMode cleanly.
	next, _ = m.Update(tea.MouseMotionMsg{X: 50, Y: 6, Button: tea.MouseLeft})
	m = next.(Model)
	if !m.visualMode || m.visualAnchor != 1 || m.cursorRow != 3 {
		t.Fatalf("expected dragged visual selection rows 1..3, got visual=%v anchor=%d cursor=%d", m.visualMode, m.visualAnchor, m.cursorRow)
	}
	next, _ = m.Update(tea.MouseReleaseMsg{X: 50, Y: 6, Button: tea.MouseLeft})
	m = next.(Model)
	if m.mouseDragging {
		t.Fatalf("expected mouseDragging cleared on release")
	}

	visualFooter := ansi.Strip(m.renderFooter())
	if !strings.Contains(visualFooter, "VISUAL · 3 lines") {
		t.Fatalf("expected footer VISUAL pill for 3 selected rows, got %q", visualFooter)
	}
	paneRaw := m.renderDiffPane(10)
	panePlain := ansi.Strip(paneRaw)
	if !strings.Contains(panePlain, "▌") || !strings.Contains(panePlain, "▸") {
		t.Fatalf("expected solid ▌ selection bar and ▸ cursor in diff pane, got:\n%s", panePlain)
	}
	unselectedRow := m.renderRowText(m.rows[1], false)
	selectedRow := m.renderRowText(m.rows[1], true)
	if selectedRow == unselectedRow {
		t.Fatalf("expected selected row styling to apply full-row visual tint")
	}

	code, cnt := m.extractSelectedCode()
	if cnt != 3 || code != "lineOne()\nlineTwo()\nlineThree()" {
		t.Fatalf("expected clean dragged code without gutter/+, got cnt=%d code=%q", cnt, code)
	}

	// Click 3:Branch header tab on Y=0 switches scope to ScopeBranch.
	// Title " rexlens" (8) + "  " (2) = 10;
	// Tab 1 " 1:Changes " (11) + " " (1) = 22;
	// Tab 2 " 2:Commits " (11) + " " (1) = 34 -> Tab 3 " 3:Branch " starts at X=34.
	next, cmd := m.Update(tea.MouseClickMsg{X: 38, Y: 0, Button: tea.MouseLeft})
	m = next.(Model)
	if m.scope != snapshot.ScopeBranch || cmd == nil {
		t.Fatalf("expected clicking 3:Branch tab at X=38,Y=0 to switch to ScopeBranch, got scope=%s cmd=%v", m.scope, cmd)
	}

	// Mouse wheel scrolls grep overlay cursor.
	m.mode = modeGrep
	m.grepInputFocused = true
	m.grepHits = []SearchHit{
		{Path: "a.go", Line: 1, Text: "hit1"},
		{Path: "b.go", Line: 2, Text: "hit2"},
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(Model)
	if m.grepInputFocused || m.grepCursor != 1 {
		t.Fatalf("expected mouse wheel down in grep overlay to focus list and move cursor to 1, got focused=%v cursor=%d", m.grepInputFocused, m.grepCursor)
	}
}

func TestUnfocusedLiveReloadPreservesFileAndCursorAnchor(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	initial := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			{
				Path:   "a.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{{
					Header:   "@@ -1,2 +1,2 @@",
					NewStart: 1,
					Lines: []snapshot.DiffLine{
						{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package a"},
						{Kind: snapshot.LineAdd, NewLine: 2, Text: "const v = 1"},
					},
				}},
			},
			{
				Path:   "b.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{{
					Header:   "@@ -10,3 +10,3 @@",
					NewStart: 10,
					Lines: []snapshot.DiffLine{
						{Kind: snapshot.LineContext, OldLine: 10, NewLine: 10, Text: "func keep() {"},
						{Kind: snapshot.LineAdd, NewLine: 11, Text: "  targetLine()"},
						{Kind: snapshot.LineContext, OldLine: 11, NewLine: 12, Text: "}"},
					},
				}},
			},
		},
	}

	next, _ = m.Update(diffLoadedMsg{summary: initial, fingerprint: "fp-1", headHash: "HEAD1"})
	m = next.(Model)

	// Switch to b.go and place cursor on logical line 11.
	m.openFileAtLine("b.go", 11)
	if m.selectedPath != "b.go" {
		t.Fatalf("expected b.go selected, got %q", m.selectedPath)
	}

	// Simulate user switching focus to adjacent agy pane (blurred).
	next, _ = m.Update(tea.BlurMsg{})
	m = next.(Model)
	if m.focused {
		t.Fatalf("expected focused=false after BlurMsg")
	}

	// Simulate agy inserting lines earlier in b.go so targetLine() shifts to line 14 and a new file c.go appears.
	updated := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			initial.Files[0],
			{
				Path:   "b.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{{
					Header:   "@@ -8,4 +8,4 @@",
					NewStart: 8,
					Lines: []snapshot.DiffLine{
						{Kind: snapshot.LineAdd, NewLine: 8, Text: "addedBefore1()"},
						{Kind: snapshot.LineAdd, NewLine: 9, Text: "addedBefore2()"},
						{Kind: snapshot.LineContext, OldLine: 10, NewLine: 10, Text: "func keep() {"},
						{Kind: snapshot.LineAdd, NewLine: 11, Text: "  targetLine()"},
						{Kind: snapshot.LineContext, OldLine: 11, NewLine: 12, Text: "}"},
					},
				}},
			},
			{
				Path:   "c.go",
				Status: "A",
				Kind:   snapshot.KindFile,
			},
		},
	}

	next, _ = m.Update(diffLoadedMsg{summary: updated, fingerprint: "fp-2", headHash: "HEAD1", silent: true})
	m = next.(Model)

	if m.pendingUpdate {
		t.Fatalf("expected unfocused live reload to render immediately without deferring")
	}
	if m.selectedPath != "b.go" || len(m.summary.Files) != 3 {
		t.Fatalf("expected selection kept on b.go with 3 files, got path=%q files=%d", m.selectedPath, len(m.summary.Files))
	}
	if m.cursorRow < 0 || m.cursorRow >= len(m.rows) || m.rows[m.cursorRow].line == nil || m.rows[m.cursorRow].line.NewLine != 11 {
		t.Fatalf("expected cursor anchored on logical line 11, got row=%d", m.cursorRow)
	}
}

func TestBusyDeferFlushSingleFlightAndSingleFileWatchRefresh(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	planPath := filepath.Join(repo, "PLAN.md")
	if err := os.WriteFile(planPath, []byte("# Title\n\nv1\n"), 0o644); err != nil {
		t.Fatalf("write PLAN.md: %v", err)
	}

	// Setup a tiny git repo for commit caching check too.
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	runGit("add", "PLAN.md")
	runGit("commit", "-m", "init")

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	// Load initial diff & check single-flight queue.
	next, _ = m.Update(diffLoadedMsg{
		summary:     snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted},
		fingerprint: "fp-1",
		headHash:    snapshot.HeadHash(t.Context(), repo),
	})
	m = next.(Model)

	m.reloading = true
	next, cmd := m.Update(watchEventMsg{event: watch.Event{Kind: watch.EventWorktree}, ok: true})
	m = next.(Model)
	if !m.reloadQueued || cmd != nil {
		t.Fatalf("expected watchEventMsg while reloading to queue instead of spawning parallel reload, queued=%v cmd=%v", m.reloadQueued, cmd)
	}

	// When in-flight reload returns unchanged, queued reload fires automatically.
	next, cmd = m.Update(diffLoadedMsg{
		summary:     m.summary,
		fingerprint: "fp-1",
		headHash:    m.cachedHead,
		silent:      true,
	})
	m = next.(Model)
	if m.reloadQueued || !m.reloading || cmd == nil {
		t.Fatalf("expected queued reload to dispatch immediately, queued=%v reloading=%v cmd=%v", m.reloadQueued, m.reloading, cmd)
	}

	// Finish reload, enter visualMode, verify watchEventMsg sets pendingUpdate and flushes on Esc.
	m.reloading = false
	m.visualMode = true
	next, cmd = m.Update(watchEventMsg{event: watch.Event{Kind: watch.EventWorktree}, ok: true})
	m = next.(Model)
	if !m.pendingUpdate || cmd != nil {
		t.Fatalf("expected busy visualMode to defer watchEventMsg into pendingUpdate, pending=%v cmd=%v", m.pendingUpdate, cmd)
	}

	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.visualMode || m.pendingUpdate || cmd == nil {
		t.Fatalf("expected Esc exiting visualMode to flush pendingUpdate reload, visual=%v pending=%v cmd=%v", m.visualMode, m.pendingUpdate, cmd)
	}

	// Commit cache reuse check inside loadDiffCmd.
	sentinel := []snapshot.CommitInfo{{Hash: m.cachedHead, ShortHash: "cached", Subject: "sentinel"}}
	loadedMsg := loadDiffCmdWithRange(diffLoadParams{
		repoDir:       repo,
		scope:         snapshot.ScopeUncommitted,
		turnIdx:       -1,
		cachedHead:    m.cachedHead,
		cachedCommits: sentinel,
		silent:        true,
	})()
	dlm, ok := loadedMsg.(diffLoadedMsg)
	if !ok || dlm.err != nil {
		t.Fatalf("unexpected loadDiffCmd msg: %+v", loadedMsg)
	}
	if len(dlm.commits) != 1 || dlm.commits[0].Subject != "sentinel" {
		t.Fatalf("expected commit list cache reuse when HeadHash matches, got %+v", dlm.commits)
	}

	// Single-file review mode refreshes on watchEventMsg when file changes on disk.
	rm := newModel(Options{RepoDir: repo, ReviewFile: "PLAN.md", MemoryComments: true})
	next, _ = rm.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	rm = next.(Model)
	next, _ = rm.Update(loadReviewFileCmd(0, repo, "PLAN.md", rm.commentStore, false)())
	rm = next.(Model)

	if err := os.WriteFile(planPath, []byte("# Title\n\nv2 live update\n"), 0o644); err != nil {
		t.Fatalf("update PLAN.md: %v", err)
	}
	next, rCmd := rm.Update(watchEventMsg{event: watch.Event{Kind: watch.EventWorktree}, ok: true})
	rm = next.(Model)
	if rCmd == nil {
		t.Fatalf("expected watchEventMsg in review mode to return reload cmd")
	}
	next, _ = rm.Update(rCmd())
	rm = next.(Model)
	if !strings.Contains(ansi.Strip(rm.View().Content), "v2 live update") {
		t.Fatalf("expected refreshed single-file view to contain 'v2 live update', got:\n%s", ansi.Strip(rm.View().Content))
	}
}

func TestCommentsMultiSelectSingleSendAndSmartSend(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	store := comments.NewStore(repo)
	seed := []comments.Comment{
		{ID: "c1", Path: "a.go", Side: comments.SideNew, StartLine: 1, EndLine: 1, Kind: comments.KindIssue, Body: "first open", Status: comments.StatusOpen},
		{ID: "c2", Path: "b.go", Side: comments.SideNew, StartLine: 2, EndLine: 2, Kind: comments.KindQuestion, Body: "second open", Status: comments.StatusOpen},
		{ID: "c3", Path: "c.go", Side: comments.SideNew, StartLine: 3, EndLine: 3, Kind: comments.KindNit, Body: "already sent", Status: comments.StatusSent},
	}
	if err := store.Save(seed); err != nil {
		t.Fatalf("seed comments: %v", err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 130, Height: 30})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{
		summary:     snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted},
		comments:    seed,
		fingerprint: "fp-1",
	})
	m = next.(Model)
	m.mode = modeCommentsList

	// Space checks c1 and advances cursor to c2.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if !m.commentsSelected["c1"] || m.commentsCursor != 1 || m.selectedCommentsCount() != 1 {
		t.Fatalf("expected c1 selected and cursor moved to 1, sel=%+v cursor=%d", m.commentsSelected, m.commentsCursor)
	}

	view := ansi.Strip(m.renderCommentsOverlay(22))
	if !strings.Contains(view, "[✓]") || !strings.Contains(view, "Selected: 1") || !strings.Contains(view, "s send 1 selected") {
		t.Fatalf("expected overlay to show [✓], Selected: 1, and dynamic send hint, got:\n%s", view)
	}

	// Esc clears selection before closing the overlay.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.mode != modeCommentsList || m.selectedCommentsCount() != 0 {
		t.Fatalf("expected Esc to clear selection without closing overlay, mode=%v sel=%d", m.mode, m.selectedCommentsCount())
	}

	// Re-select c1 only and press 's': must send 1 selected comment and clear selection.
	m.commentsCursor = 0
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	next, cmd := m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if cmd == nil || !m.sending || m.selectedCommentsCount() != 0 || m.statusMsg != "Sending 1 selected comment(s) to source pane..." {
		t.Fatalf("expected 's' with 1 checked to send selected subset, status=%q sel=%d cmd=%v", m.statusMsg, m.selectedCommentsCount(), cmd)
	}
	// Duplicate send while previous delivery is in flight is blocked.
	next, dupCmd := m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if dupCmd != nil || m.statusMsg != "Already sending to source pane..." {
		t.Fatalf("expected in-flight send to block duplicate 's', status=%q cmd=%v", m.statusMsg, dupCmd)
	}
	next, _ = m.Update(actionDoneMsg{status: "ok", fromSend: true})
	m = next.(Model)
	if m.sending {
		t.Fatalf("expected actionDoneMsg to clear sending flag")
	}

	// Verify markCommentsSent marks only c1 as sent, leaving c2 open.
	_ = markCommentsSent(store, []string{"c1"}, "ok")
	loaded, _ := store.Load()
	if loaded[0].Status != comments.StatusSent || loaded[1].Status != comments.StatusOpen {
		t.Fatalf("expected c1 sent and c2 still open, got %+v", loaded)
	}
	m.comments = loaded

	// With no selection, 's' sends remaining open comment(s) (c2 -> count 1 open).
	next, cmd = m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if cmd == nil || m.statusMsg != "Sending 1 open comment(s) to source pane..." {
		t.Fatalf("expected 's' with empty selection to send remaining open comment, status=%q cmd=%v", m.statusMsg, cmd)
	}
	next, _ = m.Update(actionDoneMsg{status: "ok", fromSend: true})
	m = next.(Model)

	// 'S' (Shift+s) sends only the highlighted single item (including [sent] c3).
	m.commentsCursor = 2
	next, cmd = m.Update(tea.KeyPressMsg{Text: "S"})
	m = next.(Model)
	if cmd == nil || m.statusMsg != "Sending 1 selected comment(s) to source pane..." {
		t.Fatalf("expected 'S' to send highlighted single comment c3, status=%q cmd=%v", m.statusMsg, cmd)
	}
}

func TestUnifiedDiffSingleNewLineGutterAndBlankDeletedNumbers(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			{
				Path:   "app.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -500,3 +42,3 @@",
						OldStart: 500,
						NewStart: 42,
						Lines: []snapshot.DiffLine{
							{Kind: snapshot.LineContext, OldLine: 500, NewLine: 42, Text: "func keep() {}"},
							{Kind: snapshot.LineDel, OldLine: 501, Text: "oldRemoved()"},
							{Kind: snapshot.LineAdd, NewLine: 43, Text: "newAdded()"},
						},
					},
				},
			},
		},
	}

	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	if len(m.rows) != 4 {
		t.Fatalf("expected 4 rows (hunk + 3 lines), got %d", len(m.rows))
	}

	ctxRow := ansi.Strip(m.renderRowText(m.rows[1], false))
	delRow := ansi.Strip(m.renderRowText(m.rows[2], false))
	addRow := ansi.Strip(m.renderRowText(m.rows[3], false))

	if !strings.Contains(ctxRow, "   42   ") || strings.Contains(ctxRow, "500") {
		t.Fatalf("expected context row to show only new line 42 without old line 500, got %q", ctxRow)
	}
	if !strings.HasPrefix(delRow, "      - oldRemoved()") || strings.Contains(delRow, "501") {
		t.Fatalf("expected deleted row to have blank gutter without old line 501, got %q", delRow)
	}
	if !strings.HasPrefix(addRow, "   43 + newAdded()") {
		t.Fatalf("expected added row to show single new line 43, got %q", addRow)
	}
}

func TestVisualSendCodeToAgentFormattingAndTruncation(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	m.selectedPath = "internal/demo/app.go"
	l1 := snapshot.DiffLine{Kind: snapshot.LineContext, OldLine: 10, NewLine: 10, Text: "func hello() {"}
	l2 := snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 11, Text: "    return"}
	m.rows = []renderedRow{
		{line: &l1},
		{line: &l1}, // wrapped duplicate must be deduplicated
		{line: &l2},
	}
	m.visualMode = true
	m.visualAnchor = 0
	m.cursorRow = 2

	footer := ansi.Strip(m.renderFooter())
	if !strings.Contains(footer, "s send to agent") {
		t.Fatalf("expected VISUAL footer to advertise 's send to agent', got %q", footer)
	}

	payload, cnt := m.formatSelectedCodeForAgent()
	if cnt != 2 ||
		!strings.HasPrefix(payload, "`internal/demo/app.go:10-11`\n```go\nfunc hello() {\n    return\n```\n") {
		t.Fatalf("unexpected agent code payload (cnt=%d):\n%q", cnt, payload)
	}

	// Pressing 's' in visualMode dispatches sendSelectedCodeToPane (does NOT toggle splitMode).
	next, cmd := m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if cmd == nil || m.visualMode || m.splitMode || m.statusMsg != "Sending 2 line(s) of code to source pane..." {
		t.Fatalf("expected 's' in visualMode to send code, visual=%v split=%v status=%q cmd=%v", m.visualMode, m.splitMode, m.statusMsg, cmd)
	}

	// Pressing 's' outside visualMode still toggles splitMode.
	next, _ = m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if !m.splitMode {
		t.Fatalf("expected 's' outside visualMode to toggle splitMode")
	}

	// Deleted-only selection anchors to old line numbers with (deleted) tag.
	d1 := snapshot.DiffLine{Kind: snapshot.LineDel, OldLine: 42, Text: "legacyCall()"}
	d2 := snapshot.DiffLine{Kind: snapshot.LineDel, OldLine: 43, Text: "cleanup()"}
	m.rows = []renderedRow{{line: &d1}, {line: &d2}}
	m.visualMode = true
	m.visualAnchor = 0
	m.cursorRow = 1
	delPayload, delCnt := m.formatSelectedCodeForAgent()
	if delCnt != 2 || !strings.Contains(delPayload, "`internal/demo/app.go:old L42-43 (deleted)`") {
		t.Fatalf("unexpected deleted-only payload (cnt=%d):\n%s", delCnt, delPayload)
	}

	// Selection >30 lines truncates preview to 25 lines + summary while keeping full line range.
	longRows := make([]renderedRow, 32)
	for i := range 32 {
		ln := snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: i + 1, Text: fmt.Sprintf("line %d", i+1)}
		longRows[i] = renderedRow{line: &ln}
	}
	m.rows = longRows
	m.visualAnchor = 0
	m.cursorRow = 31
	longPayload, longCnt := m.formatSelectedCodeForAgent()
	if longCnt != 32 ||
		!strings.Contains(longPayload, "`internal/demo/app.go:1-32`") ||
		!strings.Contains(longPayload, "... (+7 more lines)") {
		t.Fatalf("expected >30 lines truncation with full range header, cnt=%d payload:\n%s", longCnt, longPayload)
	}
}

func TestScopeAwareCapabilitiesAndDynamicTabs(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "all"})
	m.fullContext = false
	next, _ := m.Update(tea.WindowSizeMsg{Width: 130, Height: 30})
	m = next.(Model)

	hasAction := func(model Model, id string) bool {
		for _, a := range model.availablePaletteActions() {
			if a.id == id {
				return true
			}
		}
		return false
	}

	// Default (no turns): header shows 1:Changes, 2:Commits, 3:Branch and omits 4:Turns.
	uncommittedSummary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		AllFiles:   []string{"a.go", "unchanged.go"},
		Files: []snapshot.FileChange{{
			Path:   "a.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,1 +1,1 @@",
				NewStart: 1,
				Lines:    []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "v1"}},
			}},
		}},
	}
	cmts := []comments.Comment{{
		ID: "c1", Path: "a.go", Side: comments.SideNew, StartLine: 1, EndLine: 1, Body: "wt note", Status: comments.StatusOpen,
	}}
	next, _ = m.Update(diffLoadedMsg{summary: uncommittedSummary, comments: cmts})
	m = next.(Model)

	hdr := ansi.Strip(m.renderHeader())
	if !strings.Contains(hdr, "1:Changes") || !strings.Contains(hdr, "2:Commits") || !strings.Contains(hdr, "3:Branch") || strings.Contains(hdr, "4:Turns") {
		t.Fatalf("unexpected default tabs without turns: %q", hdr)
	}

	// Key '4' without turns warns politely and stays in ScopeUncommitted.
	next, cmd := m.Update(tea.KeyPressMsg{Text: "4"})
	m = next.(Model)
	if m.scope != snapshot.ScopeUncommitted || cmd != nil || !strings.Contains(m.statusMsg, "No Per Turn snapshots") {
		t.Fatalf("expected key '4' without turns to stay in uncommitted with hint, scope=%s cmd=%v status=%q", m.scope, cmd, m.statusMsg)
	}

	// 2:Commits: read-only, suppresses working-tree inline comments, blocks c/Space/a/e/x/X, hides unavailable palette actions.
	next, _ = m.Update(tea.KeyPressMsg{Text: "2"})
	m = next.(Model)
	commitSummary := uncommittedSummary
	commitSummary.Scope = snapshot.ScopeCommit
	next, _ = m.Update(diffLoadedMsg{summary: commitSummary, comments: cmts})
	m = next.(Model)

	commitHdr := ansi.Strip(m.renderHeader())
	if !strings.Contains(commitHdr, "[read-only]") || strings.Contains(commitHdr, "1 open") {
		t.Fatalf("expected [read-only] and no open-comment badge in Commits header, got %q", commitHdr)
	}
	if strings.Contains(ansi.Strip(m.View().Content), "wt note") {
		t.Fatalf("expected working-tree inline comment suppressed in read-only Commits diff")
	}

	// Blocked write keys in Commits.
	for _, k := range []string{"c", "t", "D", "m", "e"} {
		next, cmd = m.Update(tea.KeyPressMsg{Text: k})
		m = next.(Model)
		if cmd != nil || m.mode == modeComment || m.mode == modeCommentsList || !strings.Contains(m.statusMsg, "read-only") {
			t.Fatalf("expected key %q blocked as read-only in Commits, cmd=%v status=%q", k, cmd, m.statusMsg)
		}
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if m.isFileReviewed("a.go") {
		t.Fatalf("expected Space disabled in Commits")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "a"})
	m = next.(Model)
	if !m.showAllFiles {
		t.Fatalf("expected 'a' ignored quietly without mutating showAllFiles in Commits")
	}
	if hasAction(m, "add-comment") || hasAction(m, "revert-hunk") || hasAction(m, "tree-mode") || hasAction(m, "editor") || hasAction(m, "toggle-reviewed") {
		t.Fatalf("expected write/unavailable palette actions hidden in Commits")
	}

	m.visualMode = true
	if vis := ansi.Strip(m.renderFooter()); strings.Contains(vis, "send to agent") ||
		strings.Contains(vis, "ask agent") ||
		strings.Contains(vis, "c comment") ||
		!strings.Contains(vis, "y copy") ||
		!strings.Contains(vis, "Y path:line") {
		t.Fatalf("expected read-only VISUAL footer hint without send/comment actions, got %q", vis)
	}
	m.rows = []renderedRow{{line: &snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 1, Text: "x := 1"}}}
	m.visualAnchor = 0
	m.cursorRow = 0
	next, cmd = m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if cmd != nil || m.sending || !strings.Contains(m.statusMsg, "Read-only") {
		t.Fatalf("expected 's' blocked in read-only Commits visual mode, cmd=%v sending=%v status=%q", cmd, m.sending, m.statusMsg)
	}
	m.visualMode = false

	// 3:Branch: hides unchanged all-repo files even when showAllFiles=true, allows c/Space, hides revert & tree-mode.
	next, _ = m.Update(tea.KeyPressMsg{Text: "3"})
	m = next.(Model)
	branchSummary := uncommittedSummary
	branchSummary.Scope = snapshot.ScopeBranch
	branchSummary.Label = "feat → main"
	next, _ = m.Update(diffLoadedMsg{summary: branchSummary, comments: cmts})
	m = next.(Model)

	for _, r := range m.treeRows {
		if r.path == "unchanged.go" {
			t.Fatalf("expected 3:Branch tree to show branch-changed files only, found %q", r.path)
		}
	}
	if hasAction(m, "revert-hunk") || hasAction(m, "tree-mode") || !hasAction(m, "add-comment") || !hasAction(m, "toggle-reviewed") {
		t.Fatalf("unexpected palette actions availability in 3:Branch")
	}

	// Turns present: 4:Turns tab appears dynamically; earlier historical turn is read-only.
	m.turns = []snapshot.TurnRecord{{Index: 1}, {Index: 2}}
	m.turnIdx = 0
	m.scope = snapshot.ScopeLastTurn
	if !strings.Contains(ansi.Strip(m.renderHeader()), "4:Turns") || !m.isReadOnlyScope() || m.canRevert() {
		t.Fatalf("expected 4:Turns visible and historical turn index 0 treated as read-only")
	}
}

func TestSplitSideAwareVisualSelectionAndWrapGuard(t *testing.T) {
	t.Parallel()

	m := newModel(Options{
		RepoDir: ".",
		Scope:   snapshot.ScopeUncommitted,
	})
	m.splitMode = true
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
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
							{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package main"},
							{Kind: snapshot.LineDel, OldLine: 2, Text: "oldVal := 1"},
							{Kind: snapshot.LineAdd, NewLine: 2, Text: "newVal := 2"},
						},
					},
				},
			},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	// Guard w in split mode; non-visual l scrolls horizontally and 0 resets.
	next, _ = m.Update(tea.KeyPressMsg{Text: "w"})
	m = next.(Model)
	if m.wrapLines || !strings.Contains(m.statusMsg, "split") {
		t.Fatalf("expected w disabled in split mode, wrap=%v status=%q", m.wrapLines, m.statusMsg)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "l"})
	m = next.(Model)
	if m.hScroll != 8 {
		t.Fatalf("expected non-visual l to scroll hScroll to 8 in split mode, got %d", m.hScroll)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "0"})
	m = next.(Model)
	if m.hScroll != 0 {
		t.Fatalf("expected 0 to reset hScroll in split mode, got %d", m.hScroll)
	}
	for _, a := range m.availablePaletteActions() {
		if a.id == "wrap" {
			t.Fatalf("expected wrap palette action hidden in split mode")
		}
	}

	// Move cursor to the paired del/add row and enter visual mode.
	pairedRow := -1
	for i, r := range m.rows {
		if r.lazy != nil && r.lazy.kind == lazyRowSplit && r.lazy.line != nil && r.lazy.rightLine != nil && r.lazy.line.Kind == snapshot.LineDel {
			pairedRow = i
			break
		}
	}
	if pairedRow < 0 {
		t.Fatalf("expected paired split row in rendered rows")
	}
	m.cursorRow = pairedRow

	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	if !m.visualMode || m.splitSelectLeft {
		t.Fatalf("expected visualMode on right side by default, visual=%v left=%v", m.visualMode, m.splitSelectLeft)
	}
	if foot := ansi.Strip(m.renderFooter()); !strings.Contains(foot, "VISUAL (new)") || !strings.Contains(foot, "h/l side") {
		t.Fatalf("expected split visual new footer indicator, got %q", foot)
	}
	if code, cnt := m.extractSelectedCode(); cnt != 1 || code != "newVal := 2" {
		t.Fatalf("expected right cell extracted, got (%d, %q)", cnt, code)
	}
	rightRendered := m.renderRowText(m.rows[pairedRow], true)

	// Switch to old/left side with h.
	next, _ = m.Update(tea.KeyPressMsg{Text: "h"})
	m = next.(Model)
	if !m.splitSelectLeft {
		t.Fatalf("expected h in split visual mode to select left side")
	}
	if foot := ansi.Strip(m.renderFooter()); !strings.Contains(foot, "VISUAL (old)") {
		t.Fatalf("expected split visual old footer indicator, got %q", foot)
	}
	if code, cnt := m.extractSelectedCode(); cnt != 1 || code != "oldVal := 1" {
		t.Fatalf("expected left cell extracted, got (%d, %q)", cnt, code)
	}
	if agentText, _ := m.formatSelectedCodeForAgent(); !strings.Contains(agentText, "main.go:old L2") || !strings.Contains(agentText, "oldVal := 1") {
		t.Fatalf("expected agent payload for left side, got %q", agentText)
	}
	leftRendered := m.renderRowText(m.rows[pairedRow], true)
	if leftRendered == rightRendered {
		t.Fatalf("expected split row highlight to differ between left and right sides")
	}

	// Switch back to new/right side with l.
	next, _ = m.Update(tea.KeyPressMsg{Text: "l"})
	m = next.(Model)
	if m.splitSelectLeft {
		t.Fatalf("expected l in split visual mode to select right side")
	}

	// Mouse click on left vs right split cell sets active side.
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.sidebarWidth() + 5, Y: 4})
	m = next.(Model)
	if !m.splitSelectLeft {
		t.Fatalf("expected click in left split column to set splitSelectLeft=true")
	}
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.width - 5, Y: 4})
	m = next.(Model)
	if m.splitSelectLeft {
		t.Fatalf("expected click in right split column to set splitSelectLeft=false")
	}
}

func TestMixedUnifiedSelectionExtractionAndDiffFence(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: ".", Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{
			{
				Path:   "app.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -1,2 +1,2 @@ package main",
						OldStart: 1,
						OldCount: 2,
						NewStart: 1,
						NewCount: 2,
						Lines: []snapshot.DiffLine{
							{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package main"},
							{Kind: snapshot.LineDel, OldLine: 2, Text: "return 1"},
							{Kind: snapshot.LineAdd, NewLine: 2, Text: "return 2"},
						},
					},
				},
			},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	firstCode := -1
	lastCode := -1
	delRow := -1
	for i, r := range m.rows {
		if r.line == nil {
			continue
		}
		if firstCode < 0 {
			firstCode = i
		}
		lastCode = i
		if r.line.Kind == snapshot.LineDel {
			delRow = i
		}
	}
	if firstCode < 0 || delRow < 0 || lastCode <= firstCode {
		t.Fatalf("unexpected rows layout: first=%d del=%d last=%d", firstCode, delRow, lastCode)
	}

	// Mixed selection: y skips LineDel, v->s emits diff fence.
	m.visualMode = true
	m.visualAnchor = firstCode
	m.cursorRow = lastCode
	if code, cnt := m.extractSelectedCode(); cnt != 2 || code != "package main\nreturn 2" {
		t.Fatalf("expected mixed y extraction to skip deleted line, got (%d, %q)", cnt, code)
	}
	agentPayload, cnt := m.formatSelectedCodeForAgent()
	if cnt != 3 || !strings.Contains(agentPayload, "```diff\n") || !strings.Contains(agentPayload, "-return 1\n") || !strings.Contains(agentPayload, "+return 2\n") {
		t.Fatalf("expected diff fence for mixed selection, got (%d, %q)", cnt, agentPayload)
	}

	// Deleted-only selection: keeps deleted text and uses deleted location header.
	m.visualAnchor = delRow
	m.cursorRow = delRow
	if code, cnt := m.extractSelectedCode(); cnt != 1 || code != "return 1" {
		t.Fatalf("expected deleted-only selection to keep deleted line, got (%d, %q)", cnt, code)
	}
	delPayload, _ := m.formatSelectedCodeForAgent()
	if !strings.Contains(delPayload, "app.go:old L2 (deleted)") || !strings.Contains(delPayload, "```go\nreturn 1\n") {
		t.Fatalf("expected deleted-only agent payload, got %q", delPayload)
	}
}

func TestVisualLifecycleAndPureViewportMouseWheel(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: ".", Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)

	lines := make([]snapshot.DiffLine, 0, 40)
	for i := 1; i <= 40; i++ {
		lines = append(lines, snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: i, Text: fmt.Sprintf("line %d", i)})
	}
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{Path: "a.go", Status: "M", Kind: snapshot.KindFile, Hunks: []snapshot.Hunk{{Header: "@@ -0,0 +1,40 @@", NewStart: 1, NewCount: 40, Lines: lines}}},
			{Path: "b.go", Status: "M", Kind: snapshot.KindFile},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	m.visualMode = true
	m.visualAnchor = 2
	m.cursorRow = 5
	m.diffScroll = 0

	// Wheel scrolls viewport only without shifting visual bounds.
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: m.width - 5, Y: 5})
	m = next.(Model)
	if m.diffScroll != 3 || m.cursorRow != 5 || m.visualAnchor != 2 {
		t.Fatalf("expected pure viewport scroll, got diffScroll=%d cursorRow=%d anchor=%d", m.diffScroll, m.cursorRow, m.visualAnchor)
	}

	// Tab to sidebar clears visualMode.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if m.visualMode {
		t.Fatalf("expected Tab to sidebar to clear visualMode")
	}

	// Switching file or opening palette clears visualMode.
	m.activePane = focusDiff
	m.visualMode = true
	next, _ = m.Update(tea.KeyPressMsg{Text: ":"})
	m = next.(Model)
	if m.visualMode || m.mode != modePalette {
		t.Fatalf("expected ':' to clear visualMode and open palette")
	}
	m.mode = modeNone
	m.visualMode = true
	next, _ = m.Update(tea.KeyPressMsg{Text: "]"})
	m = next.(Model)
	if m.visualMode || m.selectedPath != "b.go" {
		t.Fatalf("expected ']' switching file to clear visualMode, visual=%v path=%q", m.visualMode, m.selectedPath)
	}
}

func TestMouseClicksDoNotDisruptBottomBarInputs(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: ".", Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	m = next.(Model)
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{
			{
				Path:   "a.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks:  []snapshot.Hunk{{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "x := 1"}}}},
			},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	// commentMode ignores mouse clicks & drags completely.
	m.mode = modeComment
	m.commentInput = "keep typing"
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.width - 5, Y: 4})
	m = next.(Model)
	next, _ = m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: m.width - 5, Y: 5})
	m = next.(Model)
	if m.mode != modeComment || m.commentInput != "keep typing" || m.mouseDragging {
		t.Fatalf("expected commentMode preserved across mouse click/drag, mode=%v input=%q drag=%v", m.mode, m.commentInput, m.mouseDragging)
	}

	// Left-click exits searchMode cleanly without starting drag and positions cursor on clicked diff row.
	m.mode = modeSearch
	m.cursorRow = 0
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.width - 5, Y: 4})
	m = next.(Model)
	if m.mode == modeSearch || m.mouseDragging || m.cursorRow != 1 {
		t.Fatalf("expected left click to close searchMode without drag and move cursor to clicked row 1, mode=%v drag=%v row=%d", m.mode, m.mouseDragging, m.cursorRow)
	}

	m.mode = modeFilter
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: m.width - 5, Y: 4})
	m = next.(Model)
	if m.mode == modeFilter || m.mouseDragging {
		t.Fatalf("expected left click to close filterMode without drag, mode=%v drag=%v", m.mode, m.mouseDragging)
	}
}

func TestSidebarFocusKeybindingsAndGuards(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)

	files := make([]snapshot.FileChange, 0, 30)
	for i := range 30 {
		files = append(files, snapshot.FileChange{
			Path:   fmt.Sprintf("dir/f%02d.go", i),
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,1 +1,1 @@",
				NewStart: 1,
				NewCount: 1,
				Lines:    []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "x := 1"}},
			}},
		})
	}
	next, _ = m.Update(diffLoadedMsg{summary: snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted, TotalFiles: len(files), Files: files}})
	m = next.(Model)

	// Tab into sidebar.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if m.activePane != focusFiles {
		t.Fatalf("expected focusFiles")
	}

	startDiffCursor := m.cursorRow
	// d / u / G / g operate on treeCursor in sidebar.
	next, _ = m.Update(tea.KeyPressMsg{Text: "d"})
	m = next.(Model)
	if m.treeCursor == 0 || m.cursorRow != startDiffCursor {
		t.Fatalf("expected 'd' in focusFiles to scroll treeCursor, treeCursor=%d cursorRow=%d", m.treeCursor, m.cursorRow)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "G"})
	m = next.(Model)
	if m.treeCursor != len(m.treeRows)-1 {
		t.Fatalf("expected 'G' to move treeCursor to end, got %d of %d", m.treeCursor, len(m.treeRows))
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "g"})
	m = next.(Model)
	if m.treeCursor != 0 {
		t.Fatalf("expected 'g' to move treeCursor to 0, got %d", m.treeCursor)
	}

	// Space on directory row collapses/expands dir; Space on changed file row marks reviewed.
	if !m.treeRows[0].isDir || !m.treeRows[0].expanded {
		t.Fatalf("expected row 0 to be expanded dir, got %+v", m.treeRows[0])
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if m.treeRows[0].expanded {
		t.Fatalf("expected Space on dir row to toggle collapse")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if !m.treeRows[0].expanded {
		t.Fatalf("expected Space on dir row to expand again")
	}

	// Move to first file row and press Space to toggle reviewed.
	m.treeCursor = 1
	targetPath := m.treeRows[1].path
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if !m.isFileReviewed(targetPath) || m.activePane != focusFiles {
		t.Fatalf("expected Space in focusFiles to mark %q reviewed and stay in sidebar", targetPath)
	}

	// Diff-line keys c, t, D, v, x are ignored quietly in focusFiles.
	for _, k := range []string{"c", "t", "D", "v", "x"} {
		next, cmd := m.Update(tea.KeyPressMsg{Text: k})
		m = next.(Model)
		if cmd != nil || m.mode == modeComment || m.visualMode {
			t.Fatalf("expected diff-line key %q ignored in focusFiles, cmd=%v mode=%v visual=%v", k, cmd, m.mode, m.visualMode)
		}
	}
}

func TestReviewModeAndUnchangedFilePaletteGuards(t *testing.T) {
	t.Parallel()

	// Single-file review mode guards.
	rev := newModel(Options{RepoDir: ".", ReviewFile: "notes/spec.md"})
	next, _ := rev.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	rev = next.(Model)
	next, _ = rev.Update(diffLoadedMsg{summary: snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted}})
	rev = next.(Model)

	for _, id := range []string{"sidebar", "flip-sidebar", "filter-tree", "search-repo", "split", "full-context"} {
		for _, a := range rev.availablePaletteActions() {
			if a.id == id {
				t.Fatalf("expected palette action %q hidden in single-file review mode", id)
			}
		}
	}
	origFull := rev.fullContext
	origSide := rev.treeSide
	for _, msg := range []tea.KeyPressMsg{
		{Text: "b"}, {Text: "B"}, {Text: "s"}, {Text: "f"}, {Text: "["}, {Text: "]"},
		{Code: 'p', Mod: tea.ModCtrl}, {Code: 'g', Mod: tea.ModCtrl},
	} {
		next, _ = rev.Update(msg)
		rev = next.(Model)
		if rev.showSidebar || rev.treeSide != origSide || rev.splitMode || rev.fullContext != origFull || rev.mode == modeFilter || rev.mode == modeGrep {
			t.Fatalf("expected review mode to block key %q", msg.String())
		}
	}

	// Unchanged file in normal uncommitted scope guards s / f.
	m := newModel(Options{RepoDir: ".", Scope: snapshot.ScopeUncommitted, TreeMode: "all"})
	next, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: snapshot.DiffSummary{
		Scope:    snapshot.ScopeUncommitted,
		AllFiles: []string{"plain.go"},
	}})
	m = next.(Model)
	if m.selectedIdx != -1 {
		t.Fatalf("expected selectedIdx == -1 for unchanged file, got %d", m.selectedIdx)
	}
	for _, id := range []string{"split", "full-context"} {
		for _, a := range m.availablePaletteActions() {
			if a.id == id {
				t.Fatalf("expected %q hidden for unchanged file", id)
			}
		}
	}
	origUnchangedFull := m.fullContext
	next, _ = m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Text: "f"})
	m = next.(Model)
	if m.splitMode || m.fullContext != origUnchangedFull {
		t.Fatalf("expected s/f ignored for unchanged file, split=%v full=%v", m.splitMode, m.fullContext)
	}
}

func TestQuickOpenCtrlPEnterOpensFirstMatchedFile(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: ".", Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{Path: "alpha.go", Status: "M", Kind: snapshot.KindFile},
			{Path: "sub/target.go", Status: "M", Kind: snapshot.KindFile},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)
	fullCount := len(m.treeRows)

	next, _ = m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.mode != modeFilter {
		t.Fatalf("expected Ctrl+P to enter filterMode")
	}
	for _, ch := range "target" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	if len(m.treeRows) == 0 || !m.treeRows[0].isDir {
		t.Fatalf("expected filtered tree to lead with parent dir row, got %+v", m.treeRows)
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.mode == modeFilter || m.filterQuery != "" {
		t.Fatalf("expected Enter in filterMode to exit and clear query, mode=%v query=%q", m.mode, m.filterQuery)
	}
	if m.selectedPath != "sub/target.go" || m.activePane != focusDiff {
		t.Fatalf("expected Quick Open Enter to open sub/target.go in focusDiff, path=%q pane=%v", m.selectedPath, m.activePane)
	}
	if len(m.treeRows) != fullCount {
		t.Fatalf("expected tree restored to %d rows, got %d", fullCount, len(m.treeRows))
	}
}

func TestFocusFilesNavigationAndPaneTransitions(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)

	files := []snapshot.FileChange{
		{
			Path:   "dir/a.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,1 +1,1 @@",
				NewStart: 1,
				NewCount: 1,
				Lines:    []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "a := 1"}},
			}},
		},
		{
			Path:   "dir/b.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{
				{
					Header:   "@@ -1,1 +1,1 @@",
					NewStart: 1,
					NewCount: 1,
					Lines:    []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "b1 := 1"}},
				},
				{
					Header:   "@@ -10,1 +10,1 @@",
					NewStart: 10,
					NewCount: 1,
					Lines:    []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 10, Text: "b2 := 2"}},
				},
			},
		},
	}
	next, _ = m.Update(diffLoadedMsg{summary: snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted, TotalFiles: len(files), Files: files}})
	m = next.(Model)

	// Switch focus to sidebar on second file row (index 2: dir, dir/a.go, dir/b.go).
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	m.treeCursor = 2
	if m.activePane != focusFiles || m.treeRows[2].path != "dir/b.go" {
		t.Fatalf("unexpected setup: pane=%v row=%+v", m.activePane, m.treeRows[2])
	}

	// 'h' on child file jumps up to parent directory row; 'h' again collapses dir.
	next, _ = m.Update(tea.KeyPressMsg{Text: "h"})
	m = next.(Model)
	if m.treeCursor != 0 || !m.treeRows[0].isDir || !m.treeRows[0].expanded {
		t.Fatalf("expected 'h' on file to jump to parent dir, cursor=%d row=%+v", m.treeCursor, m.treeRows[m.treeCursor])
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "h"})
	m = next.(Model)
	if m.treeRows[0].expanded {
		t.Fatalf("expected second 'h' on dir to collapse it")
	}

	// 'l' expands collapsed dir; 'l' on expanded dir moves to first child; 'l' on file opens it and focuses diff.
	next, _ = m.Update(tea.KeyPressMsg{Text: "l"})
	m = next.(Model)
	if !m.treeRows[0].expanded {
		t.Fatalf("expected 'l' on collapsed dir to expand it")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "l"})
	m = next.(Model)
	if m.treeCursor != 1 || m.treeRows[1].isDir {
		t.Fatalf("expected 'l' on expanded dir to enter first child, cursor=%d", m.treeCursor)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "l"})
	m = next.(Model)
	if m.activePane != focusDiff || m.selectedPath != "dir/a.go" {
		t.Fatalf("expected 'l' on file to open dir/a.go in focusDiff, path=%q pane=%v", m.selectedPath, m.activePane)
	}

	// Esc in focusFiles returns focus to focusDiff.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if m.activePane != focusFiles {
		t.Fatalf("expected focusFiles after Tab")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.activePane != focusDiff {
		t.Fatalf("expected Esc in focusFiles to return to focusDiff, got %v", m.activePane)
	}

	// '}' / '{' while in focusFiles switches focus back to focusDiff.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	m.treeCursor = 2
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Text: "}"})
	m = next.(Model)
	if m.activePane != focusDiff {
		t.Fatalf("expected '}' from focusFiles to switch focus to focusDiff")
	}

	// Diff-only keys in focusFiles explain why they didn't run instead of silent no-op.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	for _, k := range []string{"c", "v", "x", "y"} {
		m.statusMsg = ""
		next, cmd := m.Update(tea.KeyPressMsg{Text: k})
		m = next.(Model)
		if cmd != nil || m.mode == modeComment || m.visualMode || !strings.Contains(m.statusMsg, "Switch to diff pane") {
			t.Fatalf("expected %q in focusFiles to show focus hint without acting, cmd=%v status=%q", k, cmd, m.statusMsg)
		}
	}

	// 'Y' in focusFiles copies tree row path rather than failing; 'e' on directory warns instead of touching diff.
	m.treeCursor = 0
	next, copyCmd := m.Update(tea.KeyPressMsg{Text: "Y"})
	m = next.(Model)
	if copyCmd == nil {
		t.Fatalf("expected 'Y' on dir in focusFiles to invoke copy command")
	}
	next, editCmd := m.Update(tea.KeyPressMsg{Text: "e"})
	m = next.(Model)
	if editCmd != nil || !strings.Contains(m.statusMsg, "Select a file") {
		t.Fatalf("expected 'e' on dir in focusFiles to prompt selecting a file, cmd=%v status=%q", editCmd, m.statusMsg)
	}

	// Footer when focused in sidebar reflects tree actions once transient statusMsg is cleared.
	m.statusMsg = ""
	if footer := m.renderFooter(); !strings.Contains(footer, "fold/open") || !strings.Contains(footer, "filter") {
		t.Fatalf("expected sidebar-focused footer hints, got %q", footer)
	}
}

func TestQuickOpenEscRestoresPaneAndSidebar(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: ".", Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files:      []snapshot.FileChange{{Path: "alpha.go", Status: "M", Kind: snapshot.KindFile}},
	}})
	m = next.(Model)

	// Hide sidebar so we start in focusDiff with sidebar hidden.
	next, _ = m.Update(tea.KeyPressMsg{Text: "b"})
	m = next.(Model)
	if m.showSidebar || m.activePane != focusDiff {
		t.Fatalf("expected sidebar hidden and focusDiff, show=%v pane=%v", m.showSidebar, m.activePane)
	}

	// Ctrl+P opens sidebar in filterMode, then Esc restores previous pane & hidden sidebar.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.mode != modeFilter || !m.showSidebar || m.activePane != focusFiles {
		t.Fatalf("expected Ctrl+P to show sidebar in filterMode, mode=%v show=%v pane=%v", m.mode, m.showSidebar, m.activePane)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.mode == modeFilter || m.showSidebar || m.activePane != focusDiff {
		t.Fatalf("expected Esc to restore focusDiff & hidden sidebar, mode=%v show=%v pane=%v", m.mode, m.showSidebar, m.activePane)
	}
}

func TestOverlayNavigationConsistency(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)

	manyLines := make([]snapshot.DiffLine, 0, 30)
	for i := 1; i <= 30; i++ {
		text := fmt.Sprintf("line %02d", i)
		if i == 25 {
			text = "needle_target_row"
		}
		manyLines = append(manyLines, snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: i, Text: text})
	}
	next, _ = m.Update(diffLoadedMsg{summary: snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "main.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks:  []snapshot.Hunk{{Header: "@@ -1,0 +1,30 @@", NewStart: 1, NewCount: 30, Lines: manyLines}},
		}},
	}})
	m = next.(Model)

	// 1. In-file search centers target with context lines above.
	next, _ = m.Update(tea.KeyPressMsg{Text: "/"})
	m = next.(Model)
	for _, ch := range "needle_target_row" {
		next, _ = m.Update(tea.KeyPressMsg{Text: string(ch)})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.cursorRow == 0 || m.diffScroll >= m.cursorRow {
		t.Fatalf("expected search jump with context above, cursorRow=%d diffScroll=%d", m.cursorRow, m.diffScroll)
	}

	// 2. Repo Search: down from focused input focuses list when hits exist; End/Home/q work cleanly.
	m.mode = modeGrep
	m.grepInputFocused = true
	m.grepHits = []SearchHit{
		{Path: "main.go", Line: 1, Text: "a"},
		{Path: "main.go", Line: 2, Text: "b"},
		{Path: "main.go", Line: 3, Text: "c"},
	}
	m.grepCursor = 0
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	if m.grepInputFocused {
		t.Fatalf("expected Down in grep input with hits to focus result list")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "G"})
	m = next.(Model)
	if m.grepCursor != 2 {
		t.Fatalf("expected 'G' in grep list to jump to last hit, got %d", m.grepCursor)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "g"})
	m = next.(Model)
	if m.grepCursor != 0 {
		t.Fatalf("expected 'g' in grep list to jump to first hit, got %d", m.grepCursor)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "q"})
	m = next.(Model)
	if m.mode == modeGrep {
		t.Fatalf("expected 'q' in grep result list to close overlay")
	}

	// 3. Comments Panel supports PgDn/End/Home/Ctrl+N navigation.
	m.comments = []comments.Comment{
		{ID: "c1", Path: "main.go", StartLine: 1, Body: "one", Status: comments.StatusOpen},
		{ID: "c2", Path: "main.go", StartLine: 2, Body: "two", Status: comments.StatusOpen},
		{ID: "c3", Path: "main.go", StartLine: 3, Body: "three", Status: comments.StatusOpen},
	}
	m.mode = modeCommentsList
	m.commentsCursor = 0
	next, _ = m.Update(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.commentsCursor != 1 {
		t.Fatalf("expected Ctrl+N in comments panel to advance cursor to 1, got %d", m.commentsCursor)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "G"})
	m = next.(Model)
	if m.commentsCursor != 2 {
		t.Fatalf("expected 'G' in comments panel to jump to end, got %d", m.commentsCursor)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "g"})
	m = next.(Model)
	if m.commentsCursor != 0 {
		t.Fatalf("expected 'g' in comments panel to jump to top, got %d", m.commentsCursor)
	}
}

func TestDeferredSilentReloadDoesNotPoisonFingerprintAndSendingFlagStaysIsolated(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 30, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})

	diffA := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path: "app.go", Status: "M", Kind: snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header: "@@ -1 +1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "v1"}},
			}},
		}},
	}
	next, _ := m.Update(diffLoadedMsg{summary: diffA, fingerprint: "fp-A"})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	diffB := diffA
	diffB.Files = []snapshot.FileChange{{
		Path: "app.go", Status: "M", Kind: snapshot.KindFile,
		Hunks: []snapshot.Hunk{{
			Header: "@@ -1 +1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
			Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "v2"}},
		}},
	}}
	next, _ = m.Update(diffLoadedMsg{summary: diffB, fingerprint: "fp-B", silent: true})
	m = next.(Model)
	if m.fingerprint != "fp-A" || !m.pendingUpdate {
		t.Fatalf("expected fingerprint preserved as fp-A while busy and pendingUpdate=true, got fp=%q pending=%v", m.fingerprint, m.pendingUpdate)
	}

	m.sending = true
	next, _ = m.Update(actionDoneMsg{status: "Copied"})
	m = next.(Model)
	if !m.sending {
		t.Fatalf("expected non-send actionDoneMsg not to clear m.sending")
	}

	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: diffB, fingerprint: "fp-B", silent: true})
	m = next.(Model)
	if m.fingerprint != "fp-B" || m.pendingUpdate {
		t.Fatalf("expected deferred fp-B reload applied after exit, got fp=%q pending=%v", m.fingerprint, m.pendingUpdate)
	}
}

func TestAsyncJumpPreservedAndReviewReloadRefreshes(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 30, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeCommit}, snapshot.DiffSummary{
		Scope:    snapshot.ScopeCommit,
		HeadRef:  "deadbeef",
		AllFiles: []string{"big.go"},
	})
	cmd := m.openFileAtLine("big.go", 4)
	if cmd == nil || m.pendingJumpLine != 4 {
		t.Fatalf("expected async preview cmd and pendingJumpLine=4, got cmd=%v jump=%d", cmd != nil, m.pendingJumpLine)
	}
	key := m.previewCacheKey("big.go")
	next, _ := m.Update(filePreviewLoadedMsg{
		seq:   m.loadSeq,
		key:   key,
		lines: []string{"line 1", "line 2", "line 3", "line 4 target", "line 5"},
	})
	m = next.(Model)
	if m.pendingJumpLine != 0 || m.cursorRow != 3 {
		t.Fatalf("expected cursor landed on line 4 (row 3) and pendingJumpLine cleared, got row=%d jump=%d", m.cursorRow, m.pendingJumpLine)
	}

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

func TestJumpChangeBlocksWrapProgressAndIndependentFromSearch(t *testing.T) {
	t.Parallel()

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

	m := newSizedTestModel(t, 120, 16, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path: "jumps.go", Status: "M", Kind: snapshot.KindFile,
			Hunks: []snapshot.Hunk{{Header: "@@ -1,16 +1,16 @@", OldStart: 1, OldCount: 16, NewStart: 1, NewCount: 16, Lines: hunkLines}},
		}},
	})

	next, _ := m.Update(tea.KeyPressMsg{Text: "}"})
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

func TestMouseWheelWatchConfigGroupExpandAndBranchBannerClick(t *testing.T) {
	t.Parallel()

	// WatchConfig explicit false preserved.
	cfg := NormalizeWatchConfig(WatchConfig{LiveWatch: false})
	mWatch := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, Watch: cfg})
	if mWatch.watchCfg.LiveWatch {
		t.Fatalf("expected explicit LiveWatch=false preserved")
	}

	// Horizontal wheel + vertical wheel clamping cursorRow into viewport (P1 #6).
	lines := make([]snapshot.DiffLine, 0, 40)
	for i := 1; i <= 40; i++ {
		lines = append(lines, snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: i, Text: fmt.Sprintf("line %d", i)})
	}
	m := newSizedTestModel(t, 120, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files:      []snapshot.FileChange{{Path: "a.go", Status: "M", Kind: snapshot.KindFile, Hunks: []snapshot.Hunk{{Lines: lines}}}},
	})
	m.wrapLines = false
	m.diffScroll = 0
	m.cursorRow = 0
	m.activePane = focusDiff

	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelRight, X: 60, Y: 10})
	m = next.(Model)
	if m.diffScroll != 0 || m.hScroll != 4 {
		t.Fatalf("expected MouseWheelRight to increase hScroll=4 without changing diffScroll, got diff=%d h=%d", m.diffScroll, m.hScroll)
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 60, Y: 10})
	m = next.(Model)
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 60, Y: 10})
	m = next.(Model)
	if m.diffScroll != 6 || m.cursorRow < m.diffScroll {
		t.Fatalf("expected normal-mode wheel down to clamp cursorRow into viewport (>= %d), got diffScroll=%d cursorRow=%d", m.diffScroll, m.diffScroll, m.cursorRow)
	}

	// h / l in focusFiles collapse/expand commit group nodes.
	m.scope = snapshot.ScopeCommit
	m.commits = []snapshot.CommitInfo{{Hash: "abc1234", ShortHash: "abc1234", Subject: "init"}}
	m.commitIdx = 0
	m.selectedCommitHash = "abc1234"
	m.commitExpanded["abc1234"] = true
	m.rebuildTree()
	m.activePane = focusFiles
	m.treeCursor = 0
	next, _ = m.Update(tea.KeyPressMsg{Text: "h"})
	m = next.(Model)
	if m.commitExpanded["abc1234"] {
		t.Fatalf("expected 'h' in focusFiles to collapse commit group node")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "l"})
	m = next.(Model)
	if !m.commitExpanded["abc1234"] {
		t.Fatalf("expected 'l' in focusFiles to expand commit group node")
	}

	// P1 #13: Clicking ⎇ branch banner at Y=3 in sidebar opens Branch Base Picker.
	m.scope = snapshot.ScopeBranch
	m.summary.Label = "feat → main"
	next, _ = m.Update(tea.MouseClickMsg{X: 3, Y: 3, Button: tea.MouseLeft})
	m = next.(Model)
	if m.mode != modeBranchPicker {
		t.Fatal("expected clicking branch banner in sidebar to open branchPickerMode")
	}
}

func TestQueuedReloadPreservesCursorAfterInFlightSilentReload(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path: "app.go", Status: "M", Kind: snapshot.KindFile,
			Hunks: []snapshot.Hunk{
				{Header: "@@ -1,1 +1,1 @@", OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1, Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "line1"}}},
				{Header: "@@ -10,1 +10,1 @@", OldStart: 10, OldCount: 1, NewStart: 10, NewCount: 1, Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineContext, OldLine: 10, NewLine: 10, Text: "ctx10"},
					{Kind: snapshot.LineAdd, NewLine: 11, Text: "targetLine"},
				}},
			},
		}},
	}
	next, _ := m.Update(diffLoadedMsg{summary: summary, fingerprint: "fp-1"})
	m = next.(Model)

	targetRow := -1
	for i, r := range m.rows {
		if r.line != nil && r.line.NewLine == 11 {
			targetRow = i
			break
		}
	}
	if targetRow < 0 {
		t.Fatalf("expected target line 11 row")
	}
	m.cursorRow = targetRow
	m.reloading = true
	m.loadSeq = 10

	next, cmd := m.Update(actionDoneMsg{status: "Saved comment", reload: true, keepCursor: true})
	m = next.(Model)
	if cmd != nil || m.loading || !m.reloadQueued || !m.reloadQueuedPreserve {
		t.Fatalf("expected queued reload with preserveCursor, loading=%v queued=%v preserve=%v cmd=%v", m.loading, m.reloadQueued, m.reloadQueuedPreserve, cmd)
	}

	next, cmd = m.Update(diffLoadedMsg{seq: 10, hasSeq: true, summary: summary, fingerprint: "fp-1", silent: true})
	m = next.(Model)
	if cmd == nil || !m.preserveCursor {
		t.Fatalf("expected queued reload dispatched with preserveCursor armed, cmd=%v preserve=%v", cmd, m.preserveCursor)
	}

	next, _ = m.Update(diffLoadedMsg{seq: m.loadSeq, hasSeq: true, summary: summary, fingerprint: "fp-2", silent: false})
	m = next.(Model)
	if m.rows[m.cursorRow].line == nil || m.rows[m.cursorRow].line.NewLine != 11 {
		t.Fatalf("expected cursor preserved on NewLine 11 after queued reload, got row=%d line=%+v", m.cursorRow, m.rows[m.cursorRow].line)
	}
}

func TestMouseBoundsAndSearchExitAndSplitCompactInset(t *testing.T) {
	t.Parallel()

	lines := make([]snapshot.DiffLine, 0, 20)
	for i := 1; i <= 20; i++ {
		lines = append(lines, snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: i, Text: "line item"})
	}
	m := newSizedTestModel(t, 100, 12, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{Path: "a.go", Status: "M", Kind: snapshot.KindFile, Hunks: []snapshot.Hunk{{Header: "@@ -1,0 +1,20 @@", NewStart: 1, NewCount: 20, Lines: lines}}},
			{Path: "b.go", Status: "M", Kind: snapshot.KindFile},
		},
	})

	m.cursorRow = 1
	footerY := 2 + m.contentHeight()
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 5, Y: footerY})
	m = next.(Model)
	if m.cursorRow != 1 {
		t.Fatalf("expected footer click at Y=%d to be ignored, cursorRow=%d", footerY, m.cursorRow)
	}

	m.mode = modeSearch
	m.searchQuery = "item"
	next, _ = m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 5, Y: 3})
	m = next.(Model)
	if m.mode == modeSearch || len(m.searchMatches) != 20 {
		t.Fatalf("expected click to exit searchMode and compute 20 matches, mode=%v matches=%d", m.mode, len(m.searchMatches))
	}

	mc := newSizedTestModel(t, 90, 18, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	mc.splitMode = true
	mc.selectedIdx = 0
	if !mc.isSplitActive() {
		t.Fatalf("expected split active in compact mode with width 90")
	}
	colW := max(10, (mc.diffInnerWidth()-3)/2)
	if mc.isPointInSplitLeft(1 + colW) {
		t.Fatalf("expected divider column at x=%d not to belong to left split pane", 1+colW)
	}
}

func TestRuntimeWatcherDegradationSyncsToModel(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := watch.New(t.Context(), watch.Config{
		RepoDir:  repo,
		GitDir:   gitDir,
		MaxDirs:  2,
		Debounce: 20 * time.Millisecond,
		MaxWait:  60 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	m := newModelWithWatcher(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted}, w)
	if m.watchDegraded {
		t.Fatalf("expected initial watchDegraded=false")
	}

	for _, dir := range []string{
		filepath.Join(repo, "a"),
		filepath.Join(repo, "a", "b"),
		filepath.Join(repo, "a", "b", "c"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		time.Sleep(35 * time.Millisecond)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !w.Degraded() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if !w.Degraded() {
		t.Fatalf("expected watcher degraded after exceeding MaxDirs")
	}

	next, _ := m.Update(watchTickMsg{})
	m = next.(Model)
	if !m.watchDegraded {
		t.Fatalf("expected Model.watchDegraded synced to true on watchTickMsg")
	}
}

func TestStableCommitAndTurnSelectionAcrossReloads(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeCommit}, snapshot.DiffSummary{})

	c1 := snapshot.CommitInfo{Hash: "hash-1", ShortHash: "hash-1", Subject: "older"}
	c2 := snapshot.CommitInfo{Hash: "hash-2", ShortHash: "hash-2", Subject: "newer"}
	next, _ := m.Update(diffLoadedMsg{
		summary: snapshot.DiffSummary{Scope: snapshot.ScopeCommit, HeadRef: "hash-2"},
		commits: []snapshot.CommitInfo{c2, c1},
	})
	m = next.(Model)
	if m.commitIdx != 0 || m.selectedCommitHash != "hash-2" {
		t.Fatalf("expected initial commitIdx=0 hash-2, got idx=%d hash=%q", m.commitIdx, m.selectedCommitHash)
	}

	m.commitExpanded["hash-2"] = true
	c3 := snapshot.CommitInfo{Hash: "hash-3", ShortHash: "hash-3", Subject: "newest"}
	next, _ = m.Update(diffLoadedMsg{
		summary:     snapshot.DiffSummary{Scope: snapshot.ScopeCommit, HeadRef: "hash-2"},
		commits:     []snapshot.CommitInfo{c3, c2, c1},
		fingerprint: "fp-c3",
	})
	m = next.(Model)
	if m.commitIdx != 1 || m.selectedCommitHash != "hash-2" || !m.commitExpanded["hash-2"] {
		t.Fatalf("expected commit selection & expansion pinned on hash-2 at idx 1, got idx=%d hash=%q", m.commitIdx, m.selectedCommitHash)
	}

	m.scope = snapshot.ScopeLastTurn
	t10 := snapshot.TurnRecord{Index: 10, StartTree: "t10", StartedAt: time.Now()}
	t11 := snapshot.TurnRecord{Index: 11, StartTree: "t11", StartedAt: time.Now()}
	next, _ = m.Update(diffLoadedMsg{
		summary:     snapshot.DiffSummary{Scope: snapshot.ScopeLastTurn, HeadRef: "t11"},
		turns:       []snapshot.TurnRecord{t10, t11},
		fingerprint: "fp-t1",
	})
	m = next.(Model)
	m.selectedTurnNumber = 10
	m.turnExpanded[10] = true

	t12 := snapshot.TurnRecord{Index: 12, StartTree: "t12", StartedAt: time.Now()}
	next, _ = m.Update(diffLoadedMsg{
		summary:     snapshot.DiffSummary{Scope: snapshot.ScopeLastTurn, HeadRef: "t10"},
		turns:       []snapshot.TurnRecord{t10, t11, t12},
		fingerprint: "fp-t2",
	})
	m = next.(Model)
	if m.turnIdx != 0 || m.selectedTurnNumber != 10 {
		t.Fatalf("expected turn selection pinned on Turn 10 at idx 0, got idx=%d num=%d", m.turnIdx, m.selectedTurnNumber)
	}
}

func TestAsyncWorktreePreviewAndLockfileAndTruncatedHeader(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "alpha.go"), []byte("package main\nfunc alpha() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "go.sum"), []byte("mod v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		HeadRef:    "WORKTREE",
		Truncated:  true,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{Path: "go.sum", Status: "M", Kind: snapshot.KindFile, Additions: 90, Hunks: []snapshot.Hunk{{Header: "@@ -1 +1 @@"}}},
			{
				Path: "alpha.go", Status: "M", Kind: snapshot.KindFile,
				Hunks: []snapshot.Hunk{{
					Header: "@@ -1,2 +1,2 @@", OldStart: 1, OldCount: 2, NewStart: 1, NewCount: 2,
					Lines: []snapshot.DiffLine{
						{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package main"},
						{Kind: snapshot.LineAdd, NewLine: 2, Text: "func alpha() {}"},
					},
				}},
			},
		},
	}

	next, cmd := m.Update(diffLoadedMsg{summary: summary, fingerprint: "fp-1"})
	m = next.(Model)
	if cmd != nil {
		t.Fatalf("expected no preview cmd while collapsed lockfile is selected")
	}
	if hdr := ansi.Strip(m.renderHeader()); !strings.Contains(hdr, "truncated") {
		t.Fatalf("expected truncated badge in header, got %q", hdr)
	}

	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.expandedGenerated["go.sum"] || cmd == nil {
		t.Fatalf("expected Enter to expand go.sum and dispatch async preview cmd, expanded=%v cmd=%v", m.expandedGenerated["go.sum"], cmd)
	}

	next, cmd = m.Update(tea.KeyPressMsg{Text: "]"})
	m = next.(Model)
	if m.selectedPath != "alpha.go" || cmd == nil {
		t.Fatalf("expected switching to alpha.go to return async preview cmd, path=%q cmd=%v", m.selectedPath, cmd)
	}
	msg := cmd()
	pv, ok := msg.(filePreviewLoadedMsg)
	if !ok || pv.err != nil || len(pv.lines) != 2 {
		t.Fatalf("expected filePreviewLoadedMsg with 2 lines, got %+v", msg)
	}
	next, _ = m.Update(pv)
	m = next.(Model)
	if len(m.rows) != 2 {
		t.Fatalf("expected 2 stitched rows after async preview loaded, got %d", len(m.rows))
	}
}

func TestStdinDiffModeAndGuards(t *testing.T) {
	t.Parallel()

	sum, err := snapshot.ParseDiffStream(strings.NewReader(`diff --git a/auth/token.go b/auth/token.go
--- a/auth/token.go
+++ b/auth/token.go
@@ -1 +1 @@
-const tok = ""
+const tok = "ghp_1234567890abcdef1234"
diff --git a/README.md b/README.md
--- a/README.md
+++ b/README.md
@@ -1 +1 @@
-a
+b
`), "gh pr diff #7")
	if err != nil {
		t.Fatalf("ParseDiffStream: %v", err)
	}

	m := newModel(Options{StdinSummary: &sum, ExportCommentsFormat: "markdown"})
	m.width = 120
	m.height = 36

	if m.scope != snapshot.ScopeStdin || m.loading || m.riskFileCount != 1 {
		t.Fatalf("expected loaded ScopeStdin with riskFileCount=1, got scope=%s loading=%v risk=%d", m.scope, m.loading, m.riskFileCount)
	}

	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "rexlens · stdin") || !strings.Contains(plain, "gh pr diff #7") || !strings.Contains(plain, "export:markdown") {
		t.Fatalf("expected stdin header & export badge in view, got:\n%s", plain)
	}

	next, _ := m.Update(tea.KeyPressMsg{Text: "2"})
	nm := next.(Model)
	if nm.scope != snapshot.ScopeStdin {
		t.Fatalf("expected ScopeStdin locked on '2', got %s", nm.scope)
	}
	next, _ = nm.Update(tea.KeyPressMsg{Text: "x"})
	nm = next.(Model)
	if !strings.Contains(nm.statusMsg, "unavailable") {
		t.Fatalf("expected revert guard message, got %q", nm.statusMsg)
	}

	next, _ = nm.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	nm = next.(Model)
	if nm.reviewedCount() != 1 || nm.selectedPath != "auth/token.go" {
		t.Fatalf("expected README.md reviewed and jump to auth/token.go, got rev=%d path=%q", nm.reviewedCount(), nm.selectedPath)
	}
	next, cmd := nm.Update(tea.KeyPressMsg{Text: "q"})
	nm = next.(Model)
	if nm.quitConfirm || cmd == nil {
		t.Fatalf("expected immediate tea.Quit on 'q' in export mode, quitConfirm=%v cmd=%v", nm.quitConfirm, cmd)
	}
}

func TestBatch1UXAndLazyWrapFixes(t *testing.T) {
	t.Parallel()

	errM := newSizedTestModel(t, 100, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	next, _ := errM.Update(diffLoadedMsg{err: errors.New("not a git repository")})
	errM = next.(Model)

	for _, key := range []string{"m", "ctrl+p", "ctrl+g"} {
		next, _ = errM.Update(tea.KeyPressMsg{Text: key})
		after := next.(Model)
		if after.mode == modeCommentsList || after.mode == modeFilter || after.mode == modeGrep {
			t.Fatalf("expected %q blocked on loadErr, got state=%+v", key, after.overlayState)
		}
	}
	next, _ = errM.Update(tea.KeyPressMsg{Text: ":"})
	palErrM := next.(Model)
	if palErrM.mode != modePalette || !strings.Contains(ansi.Strip(palErrM.View().Content), "Command Palette") {
		t.Fatal("expected Command Palette to render visibly over loadErr view")
	}

	busyM := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, MemoryComments: true})
	busyM.mode = modeCommentsList
	next, _ = busyM.Update(actionDoneMsg{status: "busy", reload: true, fromSend: true, keepOverlay: true})
	busyM = next.(Model)
	if busyM.mode != modeCommentsList {
		t.Fatal("expected keepOverlay=true to keep commentsListMode open")
	}

	hdrM := newSizedTestModel(t, 84, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, MemoryComments: true}, snapshot.DiffSummary{})
	summary := snapshot.DiffSummary{
		Scope:          snapshot.ScopeUncommitted,
		TotalFiles:     3,
		TotalAdditions: 1200,
		TotalDeletions: 450,
		Files: []snapshot.FileChange{{
			Path: ".github/workflows/deploy.yml", Status: "M", Kind: snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header: "@@ -1,2 +1,2 @@",
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineDel, OldLine: 1, Text: "old"},
					{Kind: snapshot.LineAdd, NewLine: 1, Text: "new"},
				},
			}},
		}},
	}
	next, _ = hdrM.Update(diffLoadedMsg{
		summary: summary,
		comments: []comments.Comment{{
			ID: "c1", Path: ".github/workflows/deploy.yml", Side: comments.SideNew, StartLine: 1, EndLine: 1, Status: comments.StatusOpen,
		}},
	})
	hdrM = next.(Model)
	hdrM.pendingUpdate = true
	plainHdr := ansi.Strip(hdrM.renderHeader())
	for _, badge := range []string{"• 1 open", "• ! 1", "• updated (r)"} {
		if !strings.Contains(plainHdr, badge) {
			t.Fatalf("expected narrow header (width=84) to preserve %q, got %q", badge, plainHdr)
		}
	}
	c2Idx := strings.Index(plainHdr, " 2 ")
	if c2Idx < 0 {
		t.Fatalf("expected compact tab ' 2 ' in narrow header, got %q", plainHdr)
	}
	if sc, ok := hdrM.scopeTabAtX(c2Idx + 1); !ok || sc != snapshot.ScopeCommit {
		t.Fatalf("expected scopeTabAtX(%d) -> ScopeCommit, got (%q, %v)", c2Idx+1, sc, ok)
	}

	next, _ = hdrM.Update(tea.KeyPressMsg{Text: "ctrl+p"})
	fm := next.(Model)
	fm.filterQuery = "deploy"
	fm.rebuildTree()
	next, _ = fm.Update(tea.MouseClickMsg{X: 30, Y: 5, Button: tea.MouseLeft})
	fm = next.(Model)
	if fm.mode == modeFilter || fm.filterQuery != "" || fm.activePane != focusDiff {
		t.Fatalf("expected mouse click to clear filterMode & filterQuery, got mode=%v query=%q pane=%v", fm.mode, fm.filterQuery, fm.activePane)
	}

	hdrM.pendingUpdate = false
	hdrM.cursorRow = 1
	next, cmd := hdrM.Update(tea.KeyPressMsg{Text: "x"})
	xm := next.(Model)
	if cmd != nil || xm.revertConfirmHunk != ".github/workflows/deploy.yml#0" {
		t.Fatalf("expected first x to arm revertConfirmHunk without cmd, got cmd=%v confirm=%q", cmd, xm.revertConfirmHunk)
	}
	next, _ = xm.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	xm = next.(Model)
	if xm.revertConfirmHunk != "" {
		t.Fatalf("expected Esc to clear revertConfirmHunk, got %q", xm.revertConfirmHunk)
	}
	next, _ = xm.Update(tea.KeyPressMsg{Text: "x"})
	xm = next.(Model)
	next, cmd = xm.Update(tea.KeyPressMsg{Text: "x"})
	xm = next.(Model)
	if cmd == nil || xm.revertConfirmHunk != "" {
		t.Fatalf("expected second x to dispatch revert cmd and clear confirm, got cmd=%v confirm=%q", cmd, xm.revertConfirmHunk)
	}

	wrapM := newSizedTestModel(t, 60, 20, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	wrapM.wrapLines = true
	wrapM.summary = snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted, AllFiles: []string{"long.txt"}}
	wrapM.selectedIdx = -1
	wrapM.selectedPath = "long.txt"
	*wrapM.previewCache = filePreviewCache{
		key:   wrapM.previewCacheKey("long.txt"),
		lines: []string{strings.Repeat("word ", 25)},
	}
	wrapM.rebuildDiffRows()
	if len(wrapM.rows) < 2 {
		t.Fatalf("expected wrapped line to expand into >=2 lazy rows, got %d", len(wrapM.rows))
	}
	for i, r := range wrapM.rows {
		if r.text != "" || r.lazy == nil {
			t.Fatalf("expected row %d to remain lazy (text=%q, lazy=%v)", i, r.text, r.lazy)
		}
		if ansi.Strip(wrapM.renderRowText(r, false)) == "" {
			t.Fatalf("expected renderRowText for wrapped chunk %d to produce non-empty output", i)
		}
	}
}

func TestAgentScopeAnnotationsAndMixedDeletedFencing(t *testing.T) {
	t.Parallel()

	lCtx := snapshot.DiffLine{Kind: snapshot.LineContext, OldLine: 10, NewLine: 10, Text: "keepLine()"}
	lDel := snapshot.DiffLine{Kind: snapshot.LineDel, OldLine: 11, Text: "removedCall()"}

	cases := []struct {
		name      string
		setup     func(m *Model)
		wantEmpty bool
		contains  []string
	}{
		{
			name: "uncommitted-has-no-annotation",
			setup: func(m *Model) {
				m.scope = snapshot.ScopeUncommitted
			},
			wantEmpty: true,
		},
		{
			name: "commit-includes-hash-and-unicode-subject",
			setup: func(m *Model) {
				m.scope = snapshot.ScopeCommit
				m.commits = []snapshot.CommitInfo{{
					Hash:      "1234567890abcdef",
					ShortHash: "1234567",
					Subject:   "fix: 修复 `token` 与 \"quote\" 边界",
				}}
				m.commitIdx = 0
			},
			contains: []string{
				"Review Context: historical commit `1234567`",
				`修复 'token' 与 'quote' 边界`,
				"not current working tree",
			},
		},
		{
			name: "branch-includes-base-label",
			setup: func(m *Model) {
				m.scope = snapshot.ScopeBranch
				m.summary.Label = "vs main"
			},
			contains: []string{
				"Review Context: `branch-diff` (vs `main`)",
				"Target: Edit files directly in the current working tree",
				"reviewed lines may come from earlier commits on this branch",
			},
		},
		{
			name: "branch-structured-metadata-includes-branch-base-and-merge-base",
			setup: func(m *Model) {
				m.scope = snapshot.ScopeBranch
				m.summary.Branch = "feat/login"
				m.summary.BaseName = "main"
				m.summary.BaseRef = "a1b2c3d4e5f67890"
				m.summary.Label = "feat/login → main (3 commits)"
			},
			contains: []string{
				"Review Context: `branch-diff` (`feat/login` vs `main`, merge-base `a1b2c3d`)",
				"Target: Edit files directly in the current working tree on branch `feat/login`",
			},
		},
		{
			name: "turns-historical-vs-latest",
			setup: func(m *Model) {
				m.scope = snapshot.ScopeLastTurn
				m.turns = []snapshot.TurnRecord{
					{Index: 1, Agent: "agy"},
					{Index: 2, Agent: "agy"},
				}
				m.turnIdx = 0
			},
			contains: []string{"Review Context: historical `agy turn #1`", "not current working tree"},
		},
		{
			name: "turns-latest",
			setup: func(m *Model) {
				m.scope = snapshot.ScopeLastTurn
				m.turns = []snapshot.TurnRecord{
					{Index: 1, Agent: "agy"},
					{Index: 2, Agent: "claude"},
				}
				m.turnIdx = 1
			},
			contains: []string{
				"Review Context: `claude turn #2` (turn start to current working tree)",
				"Target: Edit files directly in the current working tree.",
			},
		},
		{
			name: "range-diff",
			setup: func(m *Model) {
				m.scope = snapshot.ScopeRange
				m.summary.Label = "main..feat"
			},
			contains: []string{"Review Context: `git-diff` (`main..feat`)", "not necessarily the current working tree"},
		},
		{
			name: "stdin-diff",
			setup: func(m *Model) {
				m.scope = snapshot.ScopeStdin
				m.summary.Label = "gh pr diff #42"
			},
			contains: []string{"Review Context: `piped-diff` (`gh pr diff #42`)", "external patch"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := newModel(Options{RepoDir: t.TempDir()})
			m.selectedPath = "app.go"
			m.rows = []renderedRow{{line: &lCtx}, {line: &lDel}}
			m.visualMode = true
			m.visualAnchor = 0
			m.cursorRow = 1
			tc.setup(&m)

			note := m.agentReviewContextBlock()
			if tc.wantEmpty && note != "" {
				t.Fatalf("expected empty context block, got %q", note)
			}
			for _, sub := range tc.contains {
				if !strings.Contains(note, sub) {
					t.Fatalf("expected context block %q to contain %q", note, sub)
				}
			}

			payload, cnt := m.formatSelectedCodeForAgent()
			if cnt != 2 {
				t.Fatalf("expected 2 lines in payload, got %d", cnt)
			}
			// Context + deleted lines (with no added lines) must still emit a diff fence with '-' and ' ' prefixes.
			if !strings.Contains(payload, "```diff\n keepLine()\n-removedCall()\n```") {
				t.Fatalf("expected diff fence with context+deleted prefixes, got:\n%s", payload)
			}
			if !tc.wantEmpty {
				wantQuote := comments.FormatBlockquote(note)
				if !strings.Contains(payload, wantQuote) {
					t.Fatalf("expected payload header to include blockquote %q, got:\n%s", wantQuote, payload)
				}
			} else if strings.Contains(payload, "Review Context:") {
				t.Fatalf("expected ScopeUncommitted payload without Review Context blockquote, got:\n%s", payload)
			}
		})
	}
}

func TestBranchCommentPersistsReviewContextAcrossScopes(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	m := newSizedTestModel(t, 120, 24, Options{RepoDir: repo, Scope: snapshot.ScopeBranch}, snapshot.DiffSummary{
		Scope:    snapshot.ScopeBranch,
		Branch:   "feat/orders",
		BaseName: "main",
		BaseRef:  "deadbeefcafebabe",
		Label:    "feat/orders → main (2 commits)",
		Files: []snapshot.FileChange{{
			Path:   "orders.go",
			Status: "M",
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,1 +1,1 @@",
				OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 1,
				Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "processOrder()"}},
			}},
		}},
	})
	m.commentStore = comments.NewMemoryStore()

	target := &snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 1, Text: "processOrder()"}
	cmd := m.saveCommentCmd(target, 1, comments.KindIssue, "processOrder()", "handle zero quantity")
	if cmd == nil {
		t.Fatalf("expected saveCommentCmd non-nil")
	}
	msg := cmd()
	done, ok := msg.(actionDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("expected actionDoneMsg without error, got %#v", msg)
	}

	saved, err := m.commentStore.Load()
	if err != nil || len(saved) != 1 {
		t.Fatalf("expected 1 saved comment, got %+v (err=%v)", saved, err)
	}
	if !strings.Contains(saved[0].ReviewContext, "`branch-diff` (`feat/orders` vs `main`, merge-base `deadbee`)") {
		t.Fatalf("expected persisted ReviewContext on branch comment, got %q", saved[0].ReviewContext)
	}

	// Even if switched back to 1:Changes before sending, FormatSelectedMarkdownWithContext preserves the branch context.
	m.scope = snapshot.ScopeUncommitted
	m.summary.Branch = ""
	m.summary.BaseName = ""
	m.summary.BaseRef = ""
	m.summary.Label = ""
	md := comments.FormatSelectedMarkdownWithContext(saved, m.agentReviewContextBlock())
	if !strings.Contains(md, "> Review Context: `branch-diff` (`feat/orders` vs `main`, merge-base `deadbee`)") ||
		!strings.Contains(md, "> Target: Edit files directly in the current working tree on branch `feat/orders`") {
		t.Fatalf("expected branch ReviewContext preserved when formatting from Changes scope, got:\n%s", md)
	}
}

func TestSidebarRevertFileTargetsHighlightedTreeRow(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 30, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 2,
		Files: []snapshot.FileChange{
			{Path: "alpha.go", Status: "M", Kind: snapshot.KindFile},
			{Path: "beta.go", Status: "M", Kind: snapshot.KindFile},
		},
		AllFiles: []string{"alpha.go", "beta.go", "plain.go"},
	})
	m.showAllFiles = true
	m.rebuildTree()
	m.selectedIdx = 0
	m.selectedPath = "alpha.go"
	m.activePane = focusFiles

	betaRow := -1
	plainRow := -1
	for i, r := range m.treeRows {
		if !r.isDir && r.path == "beta.go" {
			betaRow = i
		}
		if !r.isDir && r.path == "plain.go" {
			plainRow = i
		}
	}
	if betaRow < 0 || plainRow < 0 {
		t.Fatalf("expected beta.go and plain.go rows in sidebar tree")
	}

	// Highlight unchanged file in sidebar: must refuse without reverting alpha.go.
	m.treeCursor = plainRow
	next, cmd := m.Update(tea.KeyPressMsg{Text: "X"})
	m = next.(Model)
	if cmd != nil || m.revertConfirmPath != "" || m.statusMsg != "Select a changed file to revert" {
		t.Fatalf("expected unchanged sidebar row X to refuse revert, cmd=%v confirm=%q status=%q", cmd, m.revertConfirmPath, m.statusMsg)
	}

	// Highlight beta.go in sidebar while diff pane still shows alpha.go: X must arm beta.go!
	m.treeCursor = betaRow
	next, cmd = m.Update(tea.KeyPressMsg{Text: "X"})
	m = next.(Model)
	if cmd != nil || m.revertConfirmPath != "beta.go" || !strings.Contains(m.statusMsg, "beta.go") {
		t.Fatalf("expected sidebar X to target highlighted beta.go, confirm=%q status=%q", m.revertConfirmPath, m.statusMsg)
	}
}

func TestGrepJumpFromReadOnlyHistorySwitchesToChanges(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	m := newSizedTestModel(t, 120, 30, Options{RepoDir: repo, Scope: snapshot.ScopeCommit}, snapshot.DiffSummary{
		Scope:   snapshot.ScopeCommit,
		HeadRef: "deadbeef",
		Files:   []snapshot.FileChange{{Path: "old.go", Status: "M", Kind: snapshot.KindFile}},
	})
	m.mode = modeGrep
	m.grepInputFocused = false
	m.grepHits = []SearchHit{{Path: "live.go", Line: 4, Text: "target()"}}
	m.grepCursor = 0

	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if cmd == nil || m.mode == modeGrep || m.scope != snapshot.ScopeUncommitted || m.pendingJumpPath != "live.go" || m.pendingJumpLine != 4 {
		t.Fatalf("expected grep Enter in ScopeCommit to switch to ScopeUncommitted with pending jump, scope=%s path=%q line=%d mode=%v cmd=%v",
			m.scope, m.pendingJumpPath, m.pendingJumpLine, m.mode, cmd)
	}

	next, _ = m.Update(diffLoadedMsg{
		summary: snapshot.DiffSummary{
			Scope:      snapshot.ScopeUncommitted,
			TotalFiles: 1,
			Files: []snapshot.FileChange{{
				Path:   "live.go",
				Status: "M",
				Kind:   snapshot.KindFile,
				Hunks: []snapshot.Hunk{{
					Header:   "@@ -1,4 +1,4 @@",
					NewStart: 1,
					NewCount: 4,
					Lines: []snapshot.DiffLine{
						{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package live"},
						{Kind: snapshot.LineContext, OldLine: 2, NewLine: 2, Text: ""},
						{Kind: snapshot.LineContext, OldLine: 3, NewLine: 3, Text: "func run() {"},
						{Kind: snapshot.LineAdd, NewLine: 4, Text: "target()"},
					},
				}},
			}},
		},
	})
	m = next.(Model)
	if m.pendingJumpPath != "" || m.selectedPath != "live.go" {
		t.Fatalf("expected diffLoadedMsg to resolve pending jump to live.go, pending=%q selected=%q", m.pendingJumpPath, m.selectedPath)
	}
	if l := m.rowLineForAction(m.rows[m.cursorRow]); l == nil || l.NewLine != 4 {
		t.Fatalf("expected cursor to land on line 4 of live.go, got row %d (%+v)", m.cursorRow, l)
	}
}

func TestVisualCodeLineCountNearestEditorLineAndStaticEditMessage(t *testing.T) {
	t.Parallel()

	l1 := snapshot.DiffLine{Kind: snapshot.LineContext, OldLine: 5, NewLine: 5, Text: "keep()"}
	lDel := snapshot.DiffLine{Kind: snapshot.LineDel, OldLine: 6, Text: "oldRemoved()"}
	lAdd := snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: 6, Text: "newAdded()"}

	m := newSizedTestModel(t, 120, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{})
	m.selectedPath = "app.go"
	m.rows = []renderedRow{
		{text: "@@ -5,2 +5,2 @@", isHunk: true, hunkIdx: 0},
		{line: &l1},
		{line: &l1}, // wrapped duplicate of l1
		{line: &lDel},
		{line: &lAdd},
	}

	// Visual selection covering hunk header + duplicate wrapped rows (3 display rows, 1 unique code line).
	m.visualMode = true
	m.visualAnchor = 0
	m.cursorRow = 2
	if foot := ansi.Strip(m.renderFooter()); !strings.Contains(foot, "VISUAL · 1 line ") {
		t.Fatalf("expected singular 'VISUAL · 1 line ' ignoring hunk/wrap duplicates, got %q", foot)
	}

	// Cursor on deleted row should jump editor to nearest adjacent new line (6), not line 1.
	m.visualMode = false
	m.cursorRow = 3
	if got := m.nearestEditorLine(); got != 6 {
		t.Fatalf("expected nearestEditorLine on deleted row to return 6, got %d", got)
	}
	// Cursor on hunk header row 0 should also find nearest new line (5).
	m.cursorRow = 0
	if got := m.nearestEditorLine(); got != 5 {
		t.Fatalf("expected nearestEditorLine on hunk header to return 5, got %d", got)
	}

	// Static stdin/range mode pressing 'e' must report static view message rather than suggesting 1:Changes.
	staticM := newModel(Options{RepoDir: t.TempDir(), StdinSummary: &snapshot.DiffSummary{Scope: snapshot.ScopeStdin}})
	next, cmd := staticM.Update(tea.KeyPressMsg{Text: "e"})
	staticM = next.(Model)
	if cmd != nil || staticM.statusMsg != "Static diff/stdin view is read-only" {
		t.Fatalf("expected static-mode edit guard message, got cmd=%v status=%q", cmd, staticM.statusMsg)
	}
}

func TestVisualSelectAndCursorClampAfterShrinkTransitions(t *testing.T) {
	t.Parallel()

	// Build a file with 10 del + 10 add lines so switching unified -> split halves len(m.rows).
	hunkLines := make([]snapshot.DiffLine, 0, 20)
	for i := 1; i <= 10; i++ {
		hunkLines = append(hunkLines, snapshot.DiffLine{Kind: snapshot.LineDel, OldLine: i, Text: fmt.Sprintf("oldLine%d := %s", i, strings.Repeat("x", 60))})
	}
	for i := 1; i <= 10; i++ {
		hunkLines = append(hunkLines, snapshot.DiffLine{Kind: snapshot.LineAdd, NewLine: i, Text: fmt.Sprintf("newLine%d := %s", i, strings.Repeat("y", 60))})
	}
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:      "main.go",
			Status:    "M",
			Kind:      snapshot.KindFile,
			Additions: 10,
			Deletions: 10,
			Hunks:     []snapshot.Hunk{{Header: "@@ -1,10 +1,10 @@", OldStart: 1, OldCount: 10, NewStart: 1, NewCount: 10, Lines: hunkLines}},
		}},
		AllFiles: []string{"main.go", "long_unchanged.go"},
	}

	m := newSizedTestModel(t, 140, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "all"}, summary)
	m.fullContext = false
	m.rebuildDiffRows()

	// Move cursor to very last unified row, then toggle split ('s') and enter visual mode ('v').
	m.cursorRow = len(m.rows) - 1
	next, _ := m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if m.cursorRow >= len(m.rows) {
		t.Fatalf("expected cursorRow clamped after split toggle, cursor=%d len=%d", m.cursorRow, len(m.rows))
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	if !m.visualMode {
		t.Fatalf("expected 'v' after split shrink to enter visualMode without panicking")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// Wrapped narrow window -> widen window via WindowSizeMsg -> 'v' must not panic.
	m.splitMode = false
	m.wrapLines = true
	next, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	m = next.(Model)
	m.cursorRow = len(m.rows) - 1
	m.diffScroll = m.maxDiffScroll()
	next, _ = m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	m = next.(Model)
	if m.cursorRow >= len(m.rows) || m.diffScroll > m.maxDiffScroll() {
		t.Fatalf("expected cursor/scroll clamped on resize shrink, cursor=%d scroll=%d len=%d", m.cursorRow, m.diffScroll, len(m.rows))
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	if !m.visualMode {
		t.Fatalf("expected 'v' after resize shrink to enter visualMode cleanly")
	}

	// Switching from a long unchanged file (all mode) to shorter changed file via 'a' must reset cursor & avoid panic.
	m.clearVisualSelection()
	m.selectedIdx = -1
	m.selectedPath = "long_unchanged.go"
	longPreview := make([]string, 80)
	for i := range longPreview {
		longPreview[i] = fmt.Sprintf("line %d", i+1)
	}
	*m.previewCache = filePreviewCache{key: m.previewCacheKey("long_unchanged.go"), lines: longPreview}
	m.rebuildDiffRows()
	m.cursorRow = 75
	m.diffScroll = 60

	next, _ = m.Update(tea.KeyPressMsg{Text: "a"})
	m = next.(Model)
	if m.selectedPath != "main.go" || m.cursorRow >= len(m.rows) || m.diffScroll > m.maxDiffScroll() {
		t.Fatalf("expected 'a' switching from unchanged to changed file to clamp/reset cursor, path=%q cursor=%d scroll=%d len=%d",
			m.selectedPath, m.cursorRow, m.diffScroll, len(m.rows))
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	if !m.visualMode {
		t.Fatalf("expected 'v' after 'a' file switch to succeed without panicking")
	}
}

func TestStartupFocusAndWatchEventDoNotClobberInitialLoad(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)

	// Simulate immediate FocusMsg & watchEventMsg arriving before initial seq=0 diffLoadedMsg returns.
	next, focusCmd := m.Update(tea.FocusMsg{})
	m = next.(Model)
	if m.loadSeq != 0 || !m.reloadQueued {
		t.Fatalf("expected FocusMsg during initial loading to queue without bumping loadSeq, seq=%d queued=%v cmd=%v", m.loadSeq, m.reloadQueued, focusCmd)
	}
	next, _ = m.Update(watchEventMsg{event: watch.Event{Kind: watch.EventWorktree}, ok: true})
	m = next.(Model)
	if m.loadSeq != 0 || !m.reloadQueued {
		t.Fatalf("expected watchEventMsg during initial loading to stay queued at seq=0, seq=%d queued=%v", m.loadSeq, m.reloadQueued)
	}

	// Initial seq=0 load completes with a real hunk: must NOT be dropped and must jump to first hunk.
	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "pkg/app.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,3 +1,3 @@",
				OldStart: 1, OldCount: 3, NewStart: 1, NewCount: 3,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package pkg"},
					{Kind: snapshot.LineAdd, NewLine: 2, Text: "var added = 1"},
				},
			}},
		}},
	}
	next, followCmd := m.Update(diffLoadedMsg{seq: 0, hasSeq: true, summary: summary, fingerprint: "fp-init", silent: false})
	m = next.(Model)
	if m.loading || len(m.summary.Files) != 1 || m.selectedPath != "pkg/app.go" {
		t.Fatalf("expected initial seq=0 diffLoadedMsg to apply cleanly, loading=%v files=%d path=%q", m.loading, len(m.summary.Files), m.selectedPath)
	}
	if followCmd == nil {
		t.Fatalf("expected queued reload to flush after initial load completed")
	}
	if m.treeCursor < 0 || m.treeCursor >= len(m.treeRows) || m.treeRows[m.treeCursor].path != "pkg/app.go" {
		t.Fatalf("expected initial non-silent load to sync treeCursor to selected file pkg/app.go, cursor=%d rows=%+v", m.treeCursor, m.treeRows)
	}
}

func TestInlineCommentFooterAndTwoStepDeleteConfirm(t *testing.T) {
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
				Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "return ok"}},
			}},
		}},
	}
	m := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	m.fullContext = false
	m.comments = []comments.Comment{
		{ID: "c-inline", Path: "app.go", Side: comments.SideNew, StartLine: 1, Status: comments.StatusOpen, Body: "inline note"},
	}
	m.recomputeDerivedCaches()
	m.rebuildDiffRows()

	commentRow := -1
	for i, r := range m.rows {
		if r.isComment && r.commentID == "c-inline" {
			commentRow = i
			break
		}
	}
	if commentRow < 0 {
		t.Fatalf("expected inline comment row in diff rows")
	}
	m.activePane = focusDiff
	m.cursorRow = commentRow
	m.statusMsg = ""

	footer := ansi.Strip(m.renderFooter())
	for _, want := range []string{"e edit", "t toggle", "D del", "m comments"} {
		if !strings.Contains(footer, want) {
			t.Fatalf("expected inline comment footer to contain %q, got %q", want, footer)
		}
	}

	// First D arms confirmation, Esc cancels, second D dispatches delete.
	next, cmd := m.Update(tea.KeyPressMsg{Text: "D"})
	m = next.(Model)
	if cmd != nil || m.inlineDeleteConfirmID != "c-inline" || !strings.Contains(m.statusMsg, "Press D again to delete comment") {
		t.Fatalf("expected first D to arm inlineDeleteConfirmID without cmd, cmd=%v id=%q status=%q", cmd, m.inlineDeleteConfirmID, m.statusMsg)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.inlineDeleteConfirmID != "" || m.statusMsg != "" {
		t.Fatalf("expected Esc to cancel inlineDeleteConfirmID, id=%q status=%q", m.inlineDeleteConfirmID, m.statusMsg)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "D"})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyPressMsg{Text: "D"})
	m = next.(Model)
	if cmd == nil || m.inlineDeleteConfirmID != "" {
		t.Fatalf("expected second D to dispatch delete cmd and clear confirm, cmd=%v id=%q", cmd, m.inlineDeleteConfirmID)
	}
}

func TestCollapsedLockfileClickToExpand(t *testing.T) {
	t.Parallel()

	hunkLines := make([]snapshot.DiffLine, 0, 90)
	for i := range 90 {
		hunkLines = append(hunkLines, snapshot.DiffLine{
			Kind:    snapshot.LineAdd,
			NewLine: i + 1,
			Text:    fmt.Sprintf("pkg%d v1.0.0", i),
		})
	}
	m := newSizedTestModel(t, 120, 30, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:      "go.sum",
			Status:    "M",
			Kind:      snapshot.KindFile,
			Additions: 90,
			Hunks:     []snapshot.Hunk{{Header: "@@ -1,0 +1,90 @@", Lines: hunkLines}},
		}},
	})
	m.fullContext = false
	m.rebuildDiffRows()

	if len(m.rows) != 1 || !m.isCollapsedGeneratedNotice() {
		t.Fatalf("expected collapsed go.sum placeholder row")
	}
	clickX := m.sidebarWidth() + 6
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: clickX, Y: 3})
	m = next.(Model)
	if !m.expandedGenerated["go.sum"] || len(m.rows) < 90 || m.mouseDragging {
		t.Fatalf("expected clicking collapsed notice to expand go.sum diff without dragging, expanded=%v rows=%d drag=%v",
			m.expandedGenerated["go.sum"], len(m.rows), m.mouseDragging)
	}
}

func TestHeaderOpenBadgeClickOpensCommentsModal(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files:      []snapshot.FileChange{{Path: "a.go", Status: "M", Kind: snapshot.KindFile}},
	}
	m := newSizedTestModel(t, 120, 28, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)
	m.comments = []comments.Comment{
		{ID: "c1", Path: "a.go", StartLine: 1, Status: comments.StatusOpen, Body: "check"},
	}
	m.recomputeDerivedCaches()

	hdrLine := ansi.Strip(m.renderHeader())
	if nl := strings.IndexByte(hdrLine, '\n'); nl >= 0 {
		hdrLine = hdrLine[:nl]
	}
	idx := strings.Index(hdrLine, "• 1 open")
	if idx < 0 {
		t.Fatalf("expected '• 1 open' badge in header, got %q", hdrLine)
	}
	badgeX := ansi.StringWidth(hdrLine[:idx]) + 2
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: badgeX, Y: 0})
	m = next.(Model)
	if m.mode != modeCommentsList {
		t.Fatalf("expected clicking '• 1 open' header badge at x=%d to open modeCommentsList, got mode=%v", badgeX, m.mode)
	}
}
