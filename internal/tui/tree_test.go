package tui

import (
	"testing"

	"github.com/lang/rexeditor/internal/snapshot"
)

func TestBuildTreeRowsCompressionCollapseAndFilter(t *testing.T) {
	t.Parallel()

	files := []snapshot.FileChange{
		{Path: "internal/snapshot/parser.go", Status: "M", Additions: 10, Deletions: 2},
		{Path: "internal/snapshot/revert.go", Status: "A", Additions: 20, Deletions: 0},
		{Path: "README.md", Status: "M", Additions: 1, Deletions: 1},
	}

	// Single-child chain "internal" -> "snapshot" compresses into "internal/snapshot".
	rows := buildTreeRows(files, map[string]bool{}, "")
	if len(rows) != 4 {
		t.Fatalf("expected 4 rows (1 compressed dir + 2 files + README.md), got %d: %+v", len(rows), rows)
	}
	if !rows[0].isDir || rows[0].label != "internal/snapshot" || rows[0].additions != 30 {
		t.Fatalf("expected compressed dir 'internal/snapshot' with rollup +30, got %+v", rows[0])
	}

	// Collapsing "internal/snapshot" hides its 2 children.
	collapsed := map[string]bool{"internal/snapshot": true}
	rows = buildTreeRows(files, collapsed, "")
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows when collapsed, got %d: %+v", len(rows), rows)
	}

	// Filter query forces expansion of matching ancestors and filters non-matches.
	rows = buildTreeRows(files, collapsed, "rev")
	if len(rows) != 2 || rows[1].label != "revert.go" {
		t.Fatalf("expected filtered dir + revert.go, got %+v", rows)
	}
}
