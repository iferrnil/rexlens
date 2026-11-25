package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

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
