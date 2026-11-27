package tui

import (
	"testing"

	"github.com/lang/rexeditor/internal/snapshot"
)

func TestStitchFullFileDiffPreservesAllLinesAndChanges(t *testing.T) {
	t.Parallel()

	fullLines := []string{
		"line 1",
		"line 2",
		"line 3 NEW",
		"line 4",
		"line 5",
		"line 6",
	}

	file := snapshot.FileChange{
		Path:      "demo.go",
		Status:    "M",
		Additions: 1,
		Deletions: 1,
		Hunks: []snapshot.Hunk{
			{
				Header:   "@@ -2,3 +2,3 @@",
				OldStart: 2,
				OldCount: 3,
				NewStart: 2,
				NewCount: 3,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineContext, OldLine: 2, NewLine: 2, Text: "line 2"},
					{Kind: snapshot.LineDel, OldLine: 3, Text: "line 3 OLD"},
					{Kind: snapshot.LineAdd, NewLine: 3, Text: "line 3 NEW"},
					{Kind: snapshot.LineContext, OldLine: 4, NewLine: 4, Text: "line 4"},
				},
			},
		},
	}

	stitched := stitchFullFileDiff(file, fullLines)
	// Expected: line 1, line 2, -line 3 OLD, +line 3 NEW, line 4, line 5, line 6 = 7 rows.
	if len(stitched) != 7 {
		t.Fatalf("expected 7 stitched rows, got %d: %+v", len(stitched), stitched)
	}
	if stitched[0].line.Text != "line 1" || stitched[0].line.NewLine != 1 {
		t.Fatalf("expected leading unchanged line 1, got %+v", stitched[0])
	}
	if stitched[2].line.Kind != snapshot.LineDel || !stitched[2].isFirstInHnk || stitched[2].hunkIdx != 0 {
		t.Fatalf("expected deletion marked as first in hunk 0, got %+v", stitched[2])
	}
	if stitched[3].line.Kind != snapshot.LineAdd || stitched[3].hunkIdx != 0 {
		t.Fatalf("expected addition in hunk 0, got %+v", stitched[3])
	}
	if stitched[6].line.Text != "line 6" || stitched[6].line.NewLine != 6 || stitched[6].line.OldLine != 6 {
		t.Fatalf("expected trailing unchanged line 6 with OldLine=6 NewLine=6, got %+v", stitched[6])
	}
}

func TestStitchFullFileDiffMarksSubBlocksWithinSingleHunk(t *testing.T) {
	t.Parallel()

	fullLines := []string{"1", "2 NEW", "3", "4", "5 NEW", "6"}
	file := snapshot.FileChange{
		Path:      "sub.go",
		Status:    "M",
		Additions: 2,
		Deletions: 2,
		Hunks: []snapshot.Hunk{{
			Header:   "@@ -1,6 +1,6 @@",
			OldStart: 1, OldCount: 6, NewStart: 1, NewCount: 6,
			Lines: []snapshot.DiffLine{
				{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "1"},
				{Kind: snapshot.LineDel, OldLine: 2, Text: "2 OLD"},
				{Kind: snapshot.LineAdd, NewLine: 2, Text: "2 NEW"},
				{Kind: snapshot.LineContext, OldLine: 3, NewLine: 3, Text: "3"},
				{Kind: snapshot.LineContext, OldLine: 4, NewLine: 4, Text: "4"},
				{Kind: snapshot.LineDel, OldLine: 5, Text: "5 OLD"},
				{Kind: snapshot.LineAdd, NewLine: 5, Text: "5 NEW"},
				{Kind: snapshot.LineContext, OldLine: 6, NewLine: 6, Text: "6"},
			},
		}},
	}

	stitched := stitchFullFileDiff(file, fullLines)
	var stopLines []int
	for i, s := range stitched {
		if s.isFirstInHnk {
			stopLines = append(stopLines, i)
		}
	}
	if len(stopLines) != 2 || stopLines[0] != 1 || stopLines[1] != 5 {
		t.Fatalf("expected 2 change-block stops at indices [1, 5], got %v", stopLines)
	}
}
