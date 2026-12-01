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

func TestBuildGroupedChangedRowsTwoLevelAndRootFiles(t *testing.T) {
	t.Parallel()

	files := []snapshot.FileChange{
		{Path: "src/main/java/com/acme/orders/validator.go", Status: "A"},
		{Path: "src/main/java/com/acme/orders/handler.go", Status: "M"},
		{Path: "internal/snapshot/risk.go", Status: "D"},
		{Path: "README.md", Status: "M"},
	}

	rows := buildTreeRowsFiltered(files, []string{"unused/other.go"}, false, map[string]bool{}, "", nil)
	if len(rows) != 6 {
		t.Fatalf("expected 6 rows (2 dir groups + 3 grouped files + 1 root file), got %d: %+v", len(rows), rows)
	}

	// Sorted dir groups first, root files at depth 0 without "." header.
	if !rows[0].isDir || rows[0].path != "internal/snapshot" || rows[0].depth != 0 || !rows[0].expanded || rows[0].status != "D" {
		t.Fatalf("unexpected first dir group: %+v", rows[0])
	}
	if rows[1].isDir || rows[1].path != "internal/snapshot/risk.go" || rows[1].label != "risk.go" || rows[1].depth != 1 {
		t.Fatalf("unexpected file under first dir group: %+v", rows[1])
	}
	if !rows[2].isDir || rows[2].path != "src/main/java/com/acme/orders" || rows[2].depth != 0 || !rows[2].expanded || rows[2].status != "M" {
		t.Fatalf("unexpected second dir group: %+v", rows[2])
	}
	if rows[3].label != "handler.go" || rows[3].depth != 1 || rows[4].label != "validator.go" || rows[4].depth != 1 {
		t.Fatalf("expected files sorted within second dir group at depth 1, got %+v %+v", rows[3], rows[4])
	}
	if rows[5].isDir || rows[5].path != "README.md" || rows[5].label != "README.md" || rows[5].depth != 0 {
		t.Fatalf("expected root file directly at depth 0 without '.' header, got %+v", rows[5])
	}

	// Collapsing a group hides its files; filter query force-expands matching groups.
	overrides := map[string]bool{"src/main/java/com/acme/orders": false}
	collapsed := buildTreeRowsFiltered(files, nil, false, overrides, "", nil)
	if len(collapsed) != 4 {
		t.Fatalf("expected 4 rows when deep group collapsed, got %d: %+v", len(collapsed), collapsed)
	}
	filtered := buildTreeRowsFiltered(files, nil, false, overrides, "handler", nil)
	if len(filtered) != 2 || !filtered[0].expanded || filtered[1].label != "handler.go" {
		t.Fatalf("expected filter to force-expand matching group, got %+v", filtered)
	}
}

func TestFlattenNodeDeterministicCaseOnlySiblings(t *testing.T) {
	t.Parallel()

	allFiles := []string{"Makefile", "makefile", "README.md", "readme.md", "Dir/a.go", "dir/b.go"}
	first := buildTreeRowsFiltered(nil, allFiles, true, map[string]bool{}, "", nil)
	for run := range 30 {
		got := buildTreeRowsFiltered(nil, allFiles, true, map[string]bool{}, "", nil)
		if len(got) != len(first) {
			t.Fatalf("run %d: row count mismatch %d vs %d", run, len(got), len(first))
		}
		for i := range first {
			if got[i].path != first[i].path || got[i].label != first[i].label {
				t.Fatalf("run %d idx %d: non-deterministic sibling order: got %q want %q", run, i, got[i].path, first[i].path)
			}
		}
	}
	// Uppercase ASCII precedes lowercase ASCII on case-insensitive tie.
	if first[0].path != "Dir" || first[1].path != "dir" {
		t.Fatalf("expected deterministic dir tie-break Dir before dir, got %+v %+v", first[0], first[1])
	}
}
