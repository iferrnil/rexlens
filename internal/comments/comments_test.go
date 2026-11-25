package comments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreRoundTrip(t *testing.T) {
	t.Parallel()

	store := NewStore(t.TempDir())

	empty, err := store.Load()
	if err != nil {
		t.Fatalf("load missing file failed: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v", empty)
	}

	now := time.Now().UTC().Truncate(time.Second)
	snippet := "return fmt.Errorf(\"boom: %w\", err)"
	want := []Comment{
		{
			ID:          "c-1",
			Path:        "internal/snapshot/snapshot.go",
			Side:        SideNew,
			StartLine:   10,
			EndLine:     12,
			Snippet:     snippet,
			ContextHash: HashContext(snippet),
			Body:        "wrap with repo path context",
			Status:      StatusOpen,
			Author:      "human",
			CreatedAt:   now,
			UpdatedAt:   now,
		},
	}

	if err := store.Save(want); err != nil {
		t.Fatalf("save failed: %v", err)
	}

	got, err := store.Load()
	if err != nil {
		t.Fatalf("load after save failed: %v", err)
	}

	if len(got) != 1 || got[0].ID != want[0].ID || got[0].ContextHash != want[0].ContextHash {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got, want)
	}
}

func TestReconcileStaleAndFormatMarkdown(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	target := filepath.Join(repo, "app.go")
	if err := os.WriteFile(target, []byte("package app\n\nconst v = 2\n"), 0o644); err != nil {
		t.Fatalf("writing app.go: %v", err)
	}

	items := []Comment{
		{
			ID:          "c-fresh",
			Path:        "app.go",
			Side:        SideNew,
			StartLine:   3,
			EndLine:     3,
			Snippet:     "const v = 2",
			ContextHash: HashContext("const v = 2"),
			Body:        "rename v to version",
			Status:      StatusOpen,
		},
		{
			ID:          "c-drifted",
			Path:        "app.go",
			Side:        SideNew,
			StartLine:   3,
			EndLine:     3,
			Snippet:     "const v = 1",
			ContextHash: HashContext("const v = 1"),
			Body:        "old comment",
			Status:      StatusOpen,
		},
		{
			ID:          "c-sent",
			Path:        "app.go",
			Side:        SideNew,
			StartLine:   3,
			EndLine:     3,
			Snippet:     "const v = 1",
			ContextHash: HashContext("const v = 1"),
			Body:        "already sent comment",
			Status:      StatusSent,
		},
	}

	reconciled, changed := ReconcileStale(repo, items)
	if !changed {
		t.Fatalf("expected drifted comment to mark changed=true")
	}
	if reconciled[0].Status != StatusOpen {
		t.Fatalf("expected matching comment to remain open, got %s", reconciled[0].Status)
	}
	if reconciled[1].Status != StatusStale {
		t.Fatalf("expected drifted comment to become stale, got %s", reconciled[1].Status)
	}
	if reconciled[2].Status != StatusSent {
		t.Fatalf("expected sent comment to remain sent, got %s", reconciled[2].Status)
	}

	md := FormatMarkdown(reconciled)
	if !strings.Contains(md, "[issue] `app.go:3`") || !strings.Contains(md, "rename v to version") || strings.Contains(md, "old comment") || strings.Contains(md, "already sent comment") {
		t.Fatalf("unexpected markdown export:\n%s", md)
	}
}

func TestCommentKindCycleAndQuestionMarkdownGuidance(t *testing.T) {
	t.Parallel()

	if got := NormalizeKind(""); got != KindIssue {
		t.Fatalf("expected empty kind to normalize to issue, got %q", got)
	}
	k := KindIssue
	k = NextKind(k)
	if k != KindQuestion {
		t.Fatalf("expected question, got %q", k)
	}
	k = NextKind(k)
	if k != KindSuggestion {
		t.Fatalf("expected suggestion, got %q", k)
	}
	k = NextKind(k)
	if k != KindNit {
		t.Fatalf("expected nit, got %q", k)
	}
	k = NextKind(k)
	if k != KindIssue {
		t.Fatalf("expected wrap back to issue, got %q", k)
	}

	store := NewStore(t.TempDir())
	items := []Comment{
		{
			ID:        "c-q",
			Path:      "main.go",
			Side:      SideNew,
			StartLine: 12,
			EndLine:   12,
			Kind:      KindQuestion,
			Body:      "why use a mutex here?",
			Status:    StatusOpen,
		},
	}
	if err := store.Save(items); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	loaded, err := store.Load()
	if err != nil || len(loaded) != 1 || loaded[0].Kind != KindQuestion {
		t.Fatalf("expected KindQuestion round-trip, got %+v (err=%v)", loaded, err)
	}

	md := FormatMarkdown(loaded)
	if !strings.Contains(md, "without modifying code unless requested") || !strings.Contains(md, "[question] `main.go:12`") {
		t.Fatalf("expected question guidance in markdown:\n%s", md)
	}
}

func TestGeneralCommentAndCompactMarkdownExport(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n\n\n\nreturn nil\n"), 0o644); err != nil {
		t.Fatalf("write app.go: %v", err)
	}
	items := []Comment{
		{
			ID:     "c-gen",
			Path:   "",
			Kind:   KindSuggestion,
			Body:   "extract shared helper for validation",
			Status: StatusOpen,
		},
		{
			ID:          "c-line",
			Path:        "app.go",
			Side:        SideNew,
			StartLine:   5,
			EndLine:     5,
			Kind:        KindIssue,
			Snippet:     "return nil",
			ContextHash: HashContext("return nil"),
			Body:        "return wrapped error instead",
			Status:      StatusOpen,
		},
	}

	reconciled, changed := ReconcileStale(repo, items)
	if reconciled[0].Status != StatusOpen {
		t.Fatalf("expected general comment to stay open (never marked stale), got %s", reconciled[0].Status)
	}
	_ = changed

	full := FormatMarkdownWithOptions(items, FormatOptions{Compact: false})
	if !strings.Contains(full, "[suggestion] (general): extract shared helper") || !strings.Contains(full, "return nil") {
		t.Fatalf("unexpected full export:\n%s", full)
	}

	compact := FormatMarkdownWithOptions(items, FormatOptions{Compact: true})
	if !strings.Contains(compact, "[suggestion] (general): extract shared helper") || !strings.Contains(compact, "[issue] `app.go:5`: return wrapped error instead") {
		t.Fatalf("expected comment headers in compact export:\n%s", compact)
	}
	if strings.Contains(compact, "```") || strings.Contains(compact, "return nil") {
		t.Fatalf("expected snippets omitted in compact export:\n%s", compact)
	}
}
