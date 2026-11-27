package tui

import (
	"testing"

	"github.com/lang/rexlens/internal/snapshot"
)

func TestBuildTreeRowsDefaultExpansionAndOverrides(t *testing.T) {
	t.Parallel()

	files := []snapshot.FileChange{
		{Path: "internal/snapshot/parser.go", Status: "M", Additions: 10, Deletions: 2},
		{Path: "internal/snapshot/revert.go", Status: "A", Additions: 20, Deletions: 0},
	}
	allFiles := []string{
		"cmd/app/main.go",
		"internal/snapshot/parser.go",
		"internal/snapshot/revert.go",
		"internal/snapshot/snapshot.go",
		"README.md",
	}

	// Default full-tree mode: unchanged dirs start collapsed, changed dirs auto-expand.
	rows := buildTreeRowsFiltered(files, allFiles, true, map[string]bool{}, "", nil)
	if len(rows) != 6 {
		t.Fatalf("expected 6 rows (collapsed cmd/app + expanded internal/snapshot + 3 files + README.md), got %d: %+v", len(rows), rows)
	}
	if !rows[0].isDir || rows[0].label != "cmd/app" || rows[0].expanded || rows[0].hasChanges {
		t.Fatalf("expected unchanged dir 'cmd/app' collapsed by default, got %+v", rows[0])
	}
	if !rows[1].isDir || rows[1].label != "internal/snapshot" || !rows[1].expanded || !rows[1].hasChanges {
		t.Fatalf("expected changed dir 'internal/snapshot' expanded by default, got %+v", rows[1])
	}

	// Explicit user overrides can expand unchanged dirs and collapse changed dirs.
	overrides := map[string]bool{
		"cmd/app":           true,
		"internal/snapshot": false,
	}
	rows = buildTreeRowsFiltered(files, allFiles, true, overrides, "", nil)
	if len(rows) != 4 {
		t.Fatalf("expected 4 rows with explicit overrides, got %d: %+v", len(rows), rows)
	}

	// Filter query forces expansion of matching ancestors regardless of collapsed state.
	rows = buildTreeRowsFiltered(files, allFiles, true, overrides, "rev", nil)
	if len(rows) != 2 || rows[1].label != "revert.go" {
		t.Fatalf("expected filtered dir + revert.go, got %+v", rows)
	}
}

func TestBuildTurnAndCommitTreeRows(t *testing.T) {
	t.Parallel()

	files := []snapshot.FileChange{
		{Path: "internal/tui/model.go", Status: "M", Additions: 5, Deletions: 2},
	}

	turns := []snapshot.TurnRecord{
		{Index: 1, Agent: "agy"},
		{Index: 2, Agent: "codex"},
	}
	turnRows := buildTurnTreeRows(turns, 1, files, map[int]bool{}, "")
	// Newest first: Turn 2 (expanded) + model.go + Turn 1 (collapsed) = 3 rows.
	if len(turnRows) != 3 || turnRows[0].groupKind != "turn" || !turnRows[0].expanded || turnRows[1].path != "internal/tui/model.go" {
		t.Fatalf("unexpected turn tree rows: %+v", turnRows)
	}

	commits := []snapshot.CommitInfo{
		{Hash: "aaaa111", ShortHash: "aaaa111", Subject: "feat: latest"},
		{Hash: "bbbb222", ShortHash: "bbbb222", Subject: "chore: older"},
	}
	commitRows := buildCommitTreeRows(commits, 0, files, map[string]bool{}, "")
	if len(commitRows) != 3 || commitRows[0].groupKind != "commit" || commitRows[0].prefix != "aaaa111" || commitRows[1].path != "internal/tui/model.go" {
		t.Fatalf("unexpected commit tree rows: %+v", commitRows)
	}
}
