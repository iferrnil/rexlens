package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func TestSidebarExactGeometryAndZeroWrapping(t *testing.T) {
	t.Parallel()

	files := []snapshot.FileChange{
		{Path: "internal/tui/侧边栏样式_测试.go", Status: "M", Kind: snapshot.KindFile, Additions: 42, Deletions: 7},
		{Path: "internal/deep/a/b/c/d/e/long_filename_component_here.ts", Status: "A", Kind: snapshot.KindFile, Additions: 1200, Deletions: 0},
		{Path: "README.md", Status: "D", Kind: snapshot.KindFile, Additions: 0, Deletions: 15},
	}

	for _, w := range []int{100, 120, 160} {
		m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeBranch, TreeSide: TreeLeft})
		next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: 26})
		m = next.(Model)
		next, _ = m.Update(diffLoadedMsg{
			summary: snapshot.DiffSummary{
				Scope:      snapshot.ScopeBranch,
				Label:      "feature/sidebar-redesign..main",
				TotalFiles: len(files),
				Files:      files,
			},
			comments: []comments.Comment{
				{ID: "c1", Path: "internal/tui/侧边栏样式_测试.go", Status: comments.StatusOpen, StartLine: 1, Body: "check width"},
				{ID: "c2", Path: "internal/tui/侧边栏样式_测试.go", Status: comments.StatusOpen, StartLine: 2, Body: "check align"},
			},
		})
		m = next.(Model)
		m.activePane = focusFiles

		out := m.renderSidebar(m.contentHeight())
		lines := strings.Split(ansi.Strip(out), "\n")
		wantLines := m.contentHeight() + 2
		if len(lines) != wantLines {
			t.Fatalf("width=%d: expected %d lines, got %d:\n%s", w, wantLines, len(lines), strings.Join(lines, "\n"))
		}
		wantW := m.sidebarWidth()
		for idx, line := range lines {
			if gw := ansi.StringWidth(line); gw != wantW {
				t.Fatalf("width=%d line %d: expected visual width %d, got %d (%q)", w, idx, wantW, gw, line)
			}
		}
	}
}

func TestSidebarSemanticStatusColorsAndDirRollup(t *testing.T) {
	t.Parallel()

	files := []snapshot.FileChange{
		{Path: "pkg/onlyadd/new.go", Status: "A", Additions: 10},
		{Path: "pkg/moddir/edit.go", Status: "M", Additions: 3, Deletions: 1},
		{Path: "pkg/deldir/gone.go", Status: "D", Deletions: 8},
		{Path: "pkg/deldir/added.go", Status: "A", Additions: 2},
		{Path: "pkg/renamed/move.go", Status: "R", Additions: 1, Deletions: 1},
	}

	rows := buildTreeRowsFiltered(files, nil, false, map[string]bool{}, "", nil)
	dirStatus := map[string]string{}
	for _, r := range rows {
		if r.isDir {
			dirStatus[r.path] = r.status
		}
	}
	if dirStatus["pkg"] != "D" {
		t.Fatalf("expected root dir 'pkg' highest-priority status D, got %q", dirStatus["pkg"])
	}
	if dirStatus["pkg/onlyadd"] != "A" || dirStatus["pkg/moddir"] != "M" || dirStatus["pkg/deldir"] != "D" || dirStatus["pkg/renamed"] != "R" {
		t.Fatalf("unexpected rolled-up dir statuses: %+v", dirStatus)
	}

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	if m.statusColor("A") == m.statusColor("D") || m.statusColor("M") == m.statusColor("D") || m.statusColor("R") == m.statusColor("M") {
		t.Fatalf("expected distinct semantic colors for A/M/D/R")
	}

	// Changed unreviewed filenames render with TextPrimary (status badges live on the right),
	// and dim back to TextMuted once marked reviewed or unchanged.
	unchangedLbl, _ := m.renderSidebarRowLabel(treeRow{path: "plain.go", label: "plain.go", hasChanges: false}, "", "plain.go", 30, nil, false)
	modLbl, _ := m.renderSidebarRowLabel(treeRow{path: "mod.go", label: "mod.go", hasChanges: true, status: "M"}, "", "mod.go", 30, nil, false)
	addLbl, _ := m.renderSidebarRowLabel(treeRow{path: "add.go", label: "add.go", hasChanges: true, status: "A"}, "", "add.go", 30, nil, false)
	delLbl, _ := m.renderSidebarRowLabel(treeRow{path: "del.go", label: "del.go", hasChanges: true, status: "D"}, "", "del.go", 30, nil, false)
	wantPrimary := func(name string) string {
		return renderStyledSeg(name, m.theme.TextPrimary, nil, false, false)
	}
	if modLbl != wantPrimary("mod.go") ||
		addLbl != wantPrimary("add.go") ||
		delLbl != wantPrimary("del.go") ||
		unchangedLbl != renderStyledSeg("plain.go", m.theme.TextMuted, nil, false, false) {
		t.Fatalf("expected changed filenames to use TextPrimary and unchanged to stay muted")
	}

	m.reviewedFiles["mod.go"] = fileChangeDigest(snapshot.FileChange{Path: "mod.go", Status: "M"})
	m.summary = snapshot.DiffSummary{Files: []snapshot.FileChange{{Path: "mod.go", Status: "M"}}}
	revLbl, _ := m.renderSidebarRowLabel(treeRow{path: "mod.go", label: "mod.go", hasChanges: true, status: "M"}, "", "mod.go", 30, nil, false)
	if revLbl != renderStyledSeg("mod.go", m.theme.TextMuted, nil, false, false) {
		t.Fatalf("expected reviewed changed filename to dim to TextMuted")
	}

	// Path-aware filter highlighting highlights basename segment from "dir/sub".
	hits := matchFilterPositions("sidebar.go", "tui/side")
	if len(hits) != 4 || !hits[0] || !hits[1] || !hits[2] || !hits[3] {
		t.Fatalf("expected path query 'tui/side' to highlight 'side' in sidebar.go, got %v", hits)
	}
}

func TestSidebarRightColumnOmitsDiffStatsAndKeepsBadges(t *testing.T) {
	t.Parallel()

	files := []snapshot.FileChange{
		{Path: "dir/model.go", Status: "M", Additions: 42, Deletions: 5},
		{Path: "very_long_nested_component_name_exceeding_width.go", Status: "M", Additions: 99, Deletions: 11},
	}

	// Wide terminal: collapsed dir shows dot •; expanded tree omits inner │ guides, omits • on dir,
	// omits · placeholder on unchanged files, and aligns (2) M on the right.
	mWide := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := mWide.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	mWide = next.(Model)
	next, _ = mWide.Update(diffLoadedMsg{
		summary: snapshot.DiffSummary{
			Scope:      snapshot.ScopeUncommitted,
			Files:      files,
			AllFiles:   []string{"dir/model.go", "dir/plain.go", "very_long_nested_component_name_exceeding_width.go"},
			TotalFiles: len(files),
		},
		comments: []comments.Comment{
			{ID: "c1", Path: "dir/model.go", Status: comments.StatusOpen, StartLine: 1, Body: "one"},
			{ID: "c2", Path: "dir/model.go", Status: comments.StatusOpen, StartLine: 2, Body: "two"},
		},
	})
	mWide = next.(Model)
	mWide.dirExpanded["dir"] = false
	mWide.rebuildTree()
	widePlain := ansi.Strip(mWide.renderSidebar(mWide.contentHeight()))
	if !strings.Contains(widePlain, "•") {
		t.Fatalf("expected collapsed changed dir to show status dot, got:\n%s", widePlain)
	}
	if strings.Contains(widePlain, "+42") || strings.Contains(widePlain, "-5") {
		t.Fatalf("expected wide sidebar to omit +42/-5 diff stats, got:\n%s", widePlain)
	}

	mWide.dirExpanded["dir"] = true
	mWide.rebuildTree()
	expandedPlain := ansi.Strip(mWide.renderSidebar(mWide.contentHeight()))
	if strings.Contains(expandedPlain, "•") {
		t.Fatalf("expected expanded changed dir to omit status dot, got:\n%s", expandedPlain)
	}
	for _, line := range strings.Split(expandedPlain, "\n") {
		if strings.HasPrefix(line, "│") && len(line) > 2 {
			inner := line[len("│") : len(line)-len("│")]
			if strings.Contains(inner, "│") {
				t.Fatalf("expected sidebar rows to omit vertical indent guides, got line %q in:\n%s", line, expandedPlain)
			}
		}
	}
	if strings.Contains(expandedPlain, "· plain.go") || !strings.Contains(expandedPlain, "plain.go") {
		t.Fatalf("expected unchanged file without leading dot '· ', got:\n%s", expandedPlain)
	}
	if !strings.Contains(expandedPlain, "model.go") || !strings.Contains(expandedPlain, "(2) M") {
		t.Fatalf("expected wide sidebar to show right-aligned '(2) M' for model.go, got:\n%s", expandedPlain)
	}
	if strings.Contains(expandedPlain, "+42") || strings.Contains(expandedPlain, "-5") ||
		strings.Contains(expandedPlain, "+99") || strings.Contains(expandedPlain, "-11") {
		t.Fatalf("expected wide sidebar to omit +N/-M diff stats, got:\n%s", expandedPlain)
	}

	// Reviewed file shows (2) ✓ on the right and updates top border counter to 1/2 ✓.
	mWide.reviewedFiles["dir/model.go"] = fileChangeDigest(files[0])
	mWide.recomputeDerivedCaches()
	reviewedPlain := ansi.Strip(mWide.renderSidebar(mWide.contentHeight()))
	if !strings.Contains(reviewedPlain, "(2) ✓") || !strings.Contains(reviewedPlain, "1/2 ✓") {
		t.Fatalf("expected reviewed file to show right-aligned '(2) ✓' and border '1/2 ✓', got:\n%s", reviewedPlain)
	}

	// Narrow terminal (sidebarWidth=22, innerW=20): long filename keeps right-aligned (1) M without diffstat.
	mNarrow := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ = mNarrow.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	mNarrow = next.(Model)
	next, _ = mNarrow.Update(diffLoadedMsg{
		summary: snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted, Files: files, TotalFiles: len(files)},
		comments: []comments.Comment{
			{ID: "c1", Path: "very_long_nested_component_name_exceeding_width.go", Status: comments.StatusOpen, StartLine: 1, Body: "one"},
		},
	})
	mNarrow = next.(Model)
	narrowPlain := ansi.Strip(mNarrow.renderSidebar(mNarrow.contentHeight()))
	if !strings.Contains(narrowPlain, "(1) M") || !strings.Contains(narrowPlain, "very_long") {
		t.Fatalf("expected narrow sidebar to preserve right-aligned '(1) M', got:\n%s", narrowPlain)
	}
	if strings.Contains(narrowPlain, "+99") || strings.Contains(narrowPlain, "-11") {
		t.Fatalf("expected narrow sidebar to omit +99/-11 diff stats, got:\n%s", narrowPlain)
	}
}

func TestSidebarCursorVsActiveFileAndIconModes(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	if m.iconMode != "unicode" {
		t.Fatalf("expected default iconMode unicode, got %q", m.iconMode)
	}
	if got := NormalizeIconMode("NERD"); got != "nerd" {
		t.Fatalf("expected NormalizeIconMode(NERD)=nerd, got %q", got)
	}
	if got := NormalizeIconMode("plain"); got != "none" {
		t.Fatalf("expected NormalizeIconMode(plain)=none, got %q", got)
	}

	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{
		summary: snapshot.DiffSummary{
			Scope:      snapshot.ScopeUncommitted,
			TotalFiles: 2,
			Files: []snapshot.FileChange{
				{Path: "alpha.go", Status: "M", Additions: 1},
				{Path: "beta.go", Status: "A", Additions: 2},
			},
		},
	})
	m = next.(Model)

	// Select alpha.go as active open file, move sidebar cursor to beta.go.
	m.activePane = focusFiles
	m.selectedPath = "alpha.go"
	for i, r := range m.treeRows {
		if r.path == "beta.go" {
			m.treeCursor = i
			break
		}
	}

	rendered := m.renderSidebar(m.contentHeight())
	plain := ansi.Strip(rendered)
	if !strings.Contains(plain, "▎") || !strings.Contains(plain, "▏") {
		t.Fatalf("expected distinct cursor (▎) and active-file (▏) indicators, got:\n%s", plain)
	}
	if !strings.Contains(plain, "2 files") || strings.Contains(plain, " all ") || strings.Contains(plain, " changed ") {
		t.Fatalf("expected concise border count '2 files' without default all/changed label, got:\n%s", plain)
	}
	for _, r := range plain {
		if r >= 0xE000 && r <= 0xF8FF {
			t.Fatalf("expected default unicode iconMode to emit zero Nerd Font PUA runes, found %U in:\n%s", r, plain)
		}
	}

	// Cycle iconMode through palette: unicode -> nerd -> none -> unicode.
	next, _ = m.executePaletteAction("cycle-icons")
	m = next.(Model)
	if m.iconMode != "nerd" {
		t.Fatalf("expected iconMode nerd after cycle, got %q", m.iconMode)
	}
	nerdPlain := ansi.Strip(m.renderSidebar(m.contentHeight()))
	hasPUA := false
	for _, r := range nerdPlain {
		if r >= 0xE000 && r <= 0xF8FF {
			hasPUA = true
			break
		}
	}
	if !hasPUA {
		t.Fatalf("expected nerd iconMode to emit PUA devicon glyph, got:\n%s", nerdPlain)
	}

	next, _ = m.executePaletteAction("cycle-icons")
	m = next.(Model)
	if m.iconMode != "none" {
		t.Fatalf("expected iconMode none after second cycle, got %q", m.iconMode)
	}
	nonePlain := ansi.Strip(m.renderSidebar(m.contentHeight()))
	if strings.Contains(nonePlain, "•") {
		t.Fatalf("expected none iconMode to omit changed dot icons when no dir dot present, got:\n%s", nonePlain)
	}
}

func TestSidebarScrollbarAndTurnsScopeTitle(t *testing.T) {
	t.Parallel()

	files := make([]snapshot.FileChange, 0, 30)
	for i := 0; i < 30; i++ {
		files = append(files, snapshot.FileChange{
			Path:      fmt.Sprintf("dir/file_%02d.go", i),
			Status:    "M",
			Additions: i + 1,
		})
	}

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{
		summary: snapshot.DiffSummary{Scope: snapshot.ScopeUncommitted, Files: files, TotalFiles: len(files)},
		turns:   []snapshot.TurnRecord{{Index: 1, Agent: "agy", StartedAt: time.Now()}},
	})
	m = next.(Model)

	m.fileScroll = 0
	topOut := ansi.Strip(m.renderSidebar(m.contentHeight()))
	if !strings.Contains(topOut, "┃") {
		t.Fatalf("expected scrollbar thumb '┃' when tree overflows height, got:\n%s", topOut)
	}

	m.fileScroll = 12
	scrolledOut := ansi.Strip(m.renderSidebar(m.contentHeight()))
	if topOut == scrolledOut {
		t.Fatalf("expected scrollbar thumb and visible rows to shift when fileScroll advances")
	}
}

func TestSidebarWidthRatioAndToggleShortcuts(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	for _, w := range []int{100, 120, 140, 160, 200} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		m = next.(Model)
		sw := m.sidebarWidth()
		dw := m.diffWidth()
		if sw < 22 || sw > 34 {
			t.Fatalf("width=%d: expected sidebarWidth in [22, 34], got %d", w, sw)
		}
		if dw*100/w < 78 {
			t.Fatalf("width=%d: expected code diff area >= 78%% (diffWidth=%d, sidebarWidth=%d)", w, dw, sw)
		}
	}

	// Hide sidebar with 'b'.
	m.activePane = focusFiles
	next, _ := m.Update(tea.KeyPressMsg{Text: "b"})
	m = next.(Model)
	if m.sidebarVisible() || m.sidebarWidth() != 0 || m.diffWidth() != 200 || m.activePane != focusDiff {
		t.Fatalf("expected 'b' to hide sidebar and focus diff, got visible=%v sw=%d dw=%d pane=%v", m.sidebarVisible(), m.sidebarWidth(), m.diffWidth(), m.activePane)
	}
	if !strings.Contains(m.statusMsg, "Sidebar hidden") || !strings.Contains(m.statusMsg, "Ctrl+B") {
		t.Fatalf("expected status message showing restore hint, got %q", m.statusMsg)
	}

	// Restore sidebar with Ctrl+B.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.sidebarVisible() || m.sidebarWidth() == 0 {
		t.Fatalf("expected Ctrl+B to restore sidebar, got visible=%v sw=%d", m.sidebarVisible(), m.sidebarWidth())
	}
}

func TestTruncatePathPrefixLeftRespectsWidthBudget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		prefix string
		maxW   int
		want   string
	}{
		{"a/b/c/d/", 0, ""},
		{"a/b/c/d/", 1, "…"},
		{"a/b/c/d/", 2, "…/"},
		{"a/b/c/d/", 3, "…/"},
		{"a/b/c/d/", 5, "…/d/"},
		{"a/b/c/d/", 6, "…/c/d/"},
		{"a/b/c/d/", 8, "a/b/c/d/"},
		{"internal/tui/", 8, "…/l/tui/"},
		{"中文目录/子目录/", 10, "…/子目录/"},
	}

	for _, tc := range cases {
		got := truncatePathPrefixLeft(tc.prefix, tc.maxW)
		if got != tc.want {
			t.Fatalf("truncatePathPrefixLeft(%q, %d) = %q, want %q", tc.prefix, tc.maxW, got, tc.want)
		}
		if w := ansi.StringWidth(got); w > tc.maxW {
			t.Fatalf("truncatePathPrefixLeft(%q, %d) = %q has width %d > %d", tc.prefix, tc.maxW, got, w, tc.maxW)
		}
	}
}
