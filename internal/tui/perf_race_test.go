package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func TestAsyncLoadSeqDiscardsStaleAndHandlesTrimmedGrep(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	m = next.(Model)

	m.loadSeq = 5
	// Stale seq=4 must be ignored.
	next, _ = m.Update(diffLoadedMsg{
		seq:    4,
		hasSeq: true,
		summary: snapshot.DiffSummary{
			Scope:      snapshot.ScopeCommit,
			TotalFiles: 1,
			Files:      []snapshot.FileChange{{Path: "stale.go"}},
		},
	})
	m = next.(Model)
	if len(m.summary.Files) != 0 || m.selectedPath == "stale.go" {
		t.Fatalf("expected stale diffLoadedMsg discarded, files=%+v", m.summary.Files)
	}

	// Whitespace-padded grepQuery with matching seq updates grepHits.
	m.mode = modeGrep
	m.grepInputFocused = true
	m.grepQuery = "  target  "
	m.grepSeq = 3
	next, _ = m.Update(globalSearchMsg{
		seq:    3,
		hasSeq: true,
		query:  "target",
		hits:   []SearchHit{{Path: "main.go", Line: 10, Text: "target()"}},
	})
	m = next.(Model)
	if len(m.grepHits) != 1 || m.grepInputFocused {
		t.Fatalf("expected trimmed globalSearchMsg accepted, hits=%d focused=%v", len(m.grepHits), m.grepInputFocused)
	}
}

func TestMultiLineCommentSpanningDeletedLinesNotStale(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	diskContent := "line1\nnewLine\nline3\n"
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte(diskContent), 0o644); err != nil {
		t.Fatal(err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	m = next.(Model)

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "app.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,3 +1,3 @@",
				OldStart: 1,
				OldCount: 3,
				NewStart: 1,
				NewCount: 3,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "line1"},
					{Kind: snapshot.LineDel, OldLine: 2, Text: "oldLine"},
					{Kind: snapshot.LineAdd, NewLine: 2, Text: "newLine"},
					{Kind: snapshot.LineContext, OldLine: 3, NewLine: 3, Text: "line3"},
				},
			}},
		}},
	}
	next, _ = m.Update(diffLoadedMsg{summary: summary})
	m = next.(Model)

	// Select across context + del + add + context rows.
	first, last := -1, -1
	for i, r := range m.rows {
		if r.line != nil {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	m.visualMode = true
	m.visualAnchor = first
	m.cursorRow = last

	next, _ = m.Update(tea.KeyPressMsg{Text: "c"})
	m = next.(Model)
	if m.mode != modeComment {
		t.Fatalf("expected commentMode active")
	}
	wantSnippet := "line1\nnewLine\nline3"
	if m.commentRangeSnippet != wantSnippet {
		t.Fatalf("expected snippet without deleted line (%q), got %q", wantSnippet, m.commentRangeSnippet)
	}

	// ReconcileStale against disk must keep this comment open (not stale).
	cmt := comments.Comment{
		ID:          "c1",
		Path:        "app.go",
		Side:        comments.SideNew,
		StartLine:   1,
		EndLine:     m.commentEndLine,
		Snippet:     m.commentRangeSnippet,
		ContextHash: comments.HashContext(m.commentRangeSnippet),
		Status:      comments.StatusOpen,
	}
	reconciled, changed := comments.ReconcileStale(repo, []comments.Comment{cmt})
	if changed || reconciled[0].Status != comments.StatusOpen {
		t.Fatalf("expected new-side multi-line comment to stay open on disk, got %+v", reconciled[0])
	}
}

func TestStitchFullFileDiffDeletionHunkPlacement(t *testing.T) {
	t.Parallel()

	fc := snapshot.FileChange{
		Path:   "f.go",
		Status: "M",
		Kind:   snapshot.KindFile,
		Hunks: []snapshot.Hunk{{
			Header:   "@@ -3,1 +2,0 @@",
			OldStart: 3,
			OldCount: 1,
			NewStart: 2,
			NewCount: 0,
			Lines: []snapshot.DiffLine{
				{Kind: snapshot.LineDel, OldLine: 3, Text: "removed"},
			},
		}},
	}
	stitched := stitchFullFileDiff(fc, []string{"one", "two", "three"})
	if len(stitched) != 4 {
		t.Fatalf("expected 4 stitched lines, got %d", len(stitched))
	}
	if stitched[0].line.Text != "one" || stitched[1].line.Text != "two" || stitched[2].line.Kind != snapshot.LineDel || stitched[2].line.Text != "removed" || stitched[3].line.Text != "three" {
		t.Fatalf("unexpected stitched order around NewCount=0 deletion hunk: %+v", stitched)
	}
}

func TestLoadSourcePaneGuardsOutsideRexAndSelfBlock(t *testing.T) {
	repo := t.TempDir()
	stateDir := filepath.Join(repo, ".git", "rexlens")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(sourcePaneInfo{SessionID: "sess1", BlockID: "blkSelf"})
	if err := os.WriteFile(filepath.Join(stateDir, "source-pane.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	// Outside Rex (REX_SESSION empty, no explicit fallback): must ignore source-pane.json so tmux fallback can run.
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "")
	s, b := loadSourcePane(context.Background(), repo, "", "")
	if s != "" || b != "" {
		t.Fatalf("expected empty Rex target when outside Rex, got (%q, %q)", s, b)
	}

	// Inside Rex when recorded block equals REX_BLOCK: must reject self-paste loop.
	t.Setenv("REX_SESSION", "sess1")
	t.Setenv("REX_BLOCK", "blkSelf")
	s, b = loadSourcePane(context.Background(), repo, "", "")
	if b == "blkSelf" {
		t.Fatalf("expected self-block rejected in loadSourcePane, got (%q, %q)", s, b)
	}
}
