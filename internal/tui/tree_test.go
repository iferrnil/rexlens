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
	}
	allFiles := []string{
		"internal/snapshot/parser.go",
		"internal/snapshot/revert.go",
		"internal/snapshot/snapshot.go",
		"README.md",
	}

	// Full tree mode includes unchanged files and marks changed dirs/files.
	rows := buildTreeRows(files, allFiles, true, map[string]bool{}, "")
	if len(rows) != 5 {
		t.Fatalf("expected 5 rows in full tree (1 dir + 3 files + README.md), got %d: %+v", len(rows), rows)
	}
	if !rows[0].isDir || rows[0].label != "internal/snapshot" || !rows[0].hasChanges || rows[0].additions != 30 {
		t.Fatalf("expected compressed dir 'internal/snapshot' with hasChanges & +30, got %+v", rows[0])
	}
	if rows[4].label != "README.md" || rows[4].hasChanges {
		t.Fatalf("expected unchanged README.md, got %+v", rows[4])
	}

	// Changed-only mode hides unchanged files.
	rows = buildTreeRows(files, allFiles, false, map[string]bool{}, "")
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows in changed-only mode, got %d: %+v", len(rows), rows)
	}

	// Collapsing "internal/snapshot" hides its children.
	collapsed := map[string]bool{"internal/snapshot": true}
	rows = buildTreeRows(files, allFiles, true, collapsed, "")
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows when collapsed, got %d: %+v", len(rows), rows)
	}

	// Filter query forces expansion of matching ancestors and filters non-matches.
	rows = buildTreeRows(files, allFiles, true, collapsed, "rev")
	if len(rows) != 2 || rows[1].label != "revert.go" {
		t.Fatalf("expected filtered dir + revert.go, got %+v", rows)
	}
}
