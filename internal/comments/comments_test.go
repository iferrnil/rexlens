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

func TestGeneralCommentMemoryStoreAndSnippetTruncation(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n\n\n\nreturn nil\n"), 0o644); err != nil {
		t.Fatalf("write app.go: %v", err)
	}
	var longLines []string
	for i := 1; i <= 15; i++ {
		longLines = append(longLines, "line content")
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
			Snippet:     strings.Join(longLines, "\n"),
			ContextHash: HashContext(strings.Join(longLines, "\n")),
			Body:        "return wrapped error instead",
			Status:      StatusOpen,
		},
	}

	reconciled, changed := ReconcileStale(repo, []Comment{items[0]})
	if reconciled[0].Status != StatusOpen {
		t.Fatalf("expected general comment to stay open (never marked stale), got %s", reconciled[0].Status)
	}
	_ = changed

	// Memory store never creates files on disk.
	mem := NewMemoryStore(reconciled[0])
	if !mem.IsMemory() {
		t.Fatalf("expected IsMemory() to be true")
	}
	if err := mem.Update(func(cur []Comment) ([]Comment, bool, error) {
		return append(cur, items[1]), true, nil
	}); err != nil {
		t.Fatalf("memory store Update failed: %v", err)
	}
	loaded, err := mem.Load()
	if err != nil || len(loaded) != 2 {
		t.Fatalf("expected 2 in-memory comments, got %+v (err=%v)", loaded, err)
	}

	md := FormatMarkdown(loaded)
	if !strings.Contains(md, "[suggestion] (general): extract shared helper") || !strings.Contains(md, "[issue] `app.go:5`: return wrapped error instead") {
		t.Fatalf("unexpected markdown export:\n%s", md)
	}
	if !strings.Contains(md, "... (+3 more lines)") {
		t.Fatalf("expected snippets >12 lines to auto-truncate, got:\n%s", md)
	}

	// FormatSelectedMarkdown formats explicit items regardless of status while FormatMarkdown stays open-only.
	subset := []Comment{
		{ID: "s1", Path: "a.go", StartLine: 4, EndLine: 4, Kind: KindIssue, Body: "re-sent item", Status: StatusSent},
		{ID: "s2", Path: "b.go", StartLine: 8, EndLine: 8, Kind: KindQuestion, Body: "resolved item", Status: StatusResolved},
	}
	if gotOpen := FormatMarkdown(subset); gotOpen != "" {
		t.Fatalf("expected FormatMarkdown to ignore sent/resolved items, got %q", gotOpen)
	}
	selMD := FormatSelectedMarkdown(subset)
	if !strings.Contains(selMD, "1. [issue] `a.go:4`: re-sent item") ||
		!strings.Contains(selMD, "2. [question] `b.go:8`: resolved item") ||
		!strings.Contains(selMD, "without modifying code unless requested") {
		t.Fatalf("unexpected FormatSelectedMarkdown output:\n%s", selMD)
	}

	oldMD := FormatSelectedMarkdown([]Comment{
		{ID: "o1", Path: "del.go", Side: SideOld, StartLine: 10, EndLine: 10, Kind: KindIssue, Body: "why removed?"},
		{ID: "o2", Path: "del.go", Side: SideOld, StartLine: 12, EndLine: 15, Kind: KindQuestion, Body: "multi-line old"},
	})
	if !strings.Contains(oldMD, "1. [issue] `del.go:old L10 (deleted)`: why removed?") ||
		!strings.Contains(oldMD, "2. [question] `del.go:old L12-15 (deleted)`: multi-line old") {
		t.Fatalf("expected SideOld markdown to mark old deleted lines, got:\n%s", oldMD)
	}

	// Explicit reviewContext renders as a blockquote right below the header.
	branchCtx := "Review Context: `branch-diff` (`feat/auth` vs `main`, merge-base `1234567`)\nTarget: Edit files directly in the current working tree on branch `feat/auth`."
	ctxMD := FormatSelectedMarkdownWithContext([]Comment{
		{ID: "b1", Path: "auth.go", Side: SideNew, StartLine: 10, EndLine: 12, Kind: KindIssue, Body: "validate token expiry"},
	}, branchCtx)
	if !strings.Contains(ctxMD, "> Review Context: `branch-diff` (`feat/auth` vs `main`, merge-base `1234567`)") ||
		!strings.Contains(ctxMD, "> Target: Edit files directly in the current working tree on branch `feat/auth`.") ||
		!strings.Contains(ctxMD, "1. [issue] `auth.go:10-12`: validate token expiry") {
		t.Fatalf("unexpected FormatSelectedMarkdownWithContext output:\n%s", ctxMD)
	}

	// Inherited ReviewContext when all tagged items share the same context, and inline tags when mixed.
	inheritedMD := FormatSelectedMarkdown([]Comment{
		{ID: "i1", Path: "a.go", Side: SideNew, StartLine: 1, EndLine: 1, Kind: KindIssue, ReviewContext: branchCtx, Body: "first"},
		{ID: "i2", Path: "b.go", Side: SideNew, StartLine: 2, EndLine: 2, Kind: KindSuggestion, Body: "second"},
	})
	if !strings.Contains(inheritedMD, "> Review Context: `branch-diff` (`feat/auth` vs `main`, merge-base `1234567`)") {
		t.Fatalf("expected shared ReviewContext promoted to blockquote, got:\n%s", inheritedMD)
	}
	mixedMD := FormatSelectedMarkdown([]Comment{
		{ID: "m1", Path: "a.go", Side: SideNew, StartLine: 1, EndLine: 1, Kind: KindIssue, ReviewContext: "Review Context: `branch-diff` (`feat/a` vs `main`)", Body: "one"},
		{ID: "m2", Path: "b.go", Side: SideNew, StartLine: 2, EndLine: 2, Kind: KindIssue, ReviewContext: "Review Context: `branch-diff` (`feat/b` vs `develop`)", Body: "two"},
	})
	if strings.Contains(mixedMD, "\n> Review Context:") ||
		!strings.Contains(mixedMD, "1. [issue] (`branch-diff` (`feat/a` vs `main`)) `a.go:1`: one") ||
		!strings.Contains(mixedMD, "2. [issue] (`branch-diff` (`feat/b` vs `develop`)) `b.go:2`: two") {
		t.Fatalf("expected mixed ReviewContext annotated per item, got:\n%s", mixedMD)
	}
}

func TestReconcileStaleAutoRelocatesUniqueShiftAndMarksAmbiguousStale(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	// Verify multi-line .git file is parsed using its first line only.
	wtGit := filepath.Join(repo, "wt-git")
	if err := os.MkdirAll(wtGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: ./wt-git\nextra-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := NewStore(repo); st.Path() != filepath.Join(wtGit, "rexlens", "comments.json") {
		t.Fatalf("expected first-line gitdir resolved cleanly, got %q", st.Path())
	}

	// File shifted down by 3 lines above target block, plus duplicate lines elsewhere.
	content := strings.Join([]string{
		"// inserted header 1",
		"// inserted header 2",
		"// inserted header 3",
		"func uniqueA() {",
		"    return 1",
		"}",
		"func dup() {}",
		"func dup() {}",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(repo, "reloc.go"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	uniqueSnip := "func uniqueA() {\n    return 1\n}"
	dupSnip := "func dup() {}"
	items := []Comment{
		{
			ID:          "c-shift",
			Path:        "reloc.go",
			Side:        SideNew,
			StartLine:   1,
			EndLine:     3,
			Snippet:     uniqueSnip,
			ContextHash: HashContext(uniqueSnip),
			Body:        "shifted block",
			Status:      StatusOpen,
		},
		{
			ID:          "c-dup",
			Path:        "reloc.go",
			Side:        SideNew,
			StartLine:   4,
			EndLine:     4,
			Snippet:     dupSnip,
			ContextHash: HashContext(dupSnip),
			Body:        "ambiguous duplicate",
			Status:      StatusOpen,
		},
	}

	reconciled, changed := ReconcileStale(repo, items)
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if reconciled[0].Status != StatusOpen || reconciled[0].StartLine != 4 || reconciled[0].EndLine != 6 {
		t.Fatalf("expected unique shifted comment relocated to L4-6 and open, got %+v", reconciled[0])
	}
	if reconciled[1].Status != StatusStale {
		t.Fatalf("expected ambiguous duplicate snippet marked stale, got %+v", reconciled[1])
	}
}

func TestAuthorNormalizationAgentNoteAndMarkdownFiltering(t *testing.T) {
	t.Parallel()

	if got := NormalizeAuthor(""); got != AuthorHuman {
		t.Fatalf("empty author normalized to %q, want %q", got, AuthorHuman)
	}
	if got := NormalizeAuthor("  @Agy\nAgent \t"); got != "agyagent" {
		t.Fatalf("unexpected control-stripped normalized author: %q", got)
	}
	if got := NormalizeAuthor(" @Claude Code "); got != "claude-code" {
		t.Fatalf("unexpected space-collapsed author: %q", got)
	}
	if len([]rune(NormalizeAuthor(strings.Repeat("x", 50)))) != 32 {
		t.Fatalf("expected normalized author capped to 32 runes")
	}
	if IsAgentAuthor("human") || IsAgentAuthor(" @HUMAN ") || !IsAgentAuthor("agy") {
		t.Fatalf("IsAgentAuthor classification mismatch")
	}

	if k, ok := ParseKind(" NOTE "); !ok || k != KindNote {
		t.Fatalf("expected ParseKind(NOTE) = KindNote, got %q ok=%v", k, ok)
	}
	if NormalizeKind(KindNote) != KindNote {
		t.Fatalf("expected NormalizeKind(KindNote) = KindNote")
	}
	if _, ok := ParseKind("bogus"); ok {
		t.Fatalf("expected ParseKind(bogus) false")
	}
	if st, ok := ParseStatus("RESOLVED"); !ok || st != StatusResolved {
		t.Fatalf("expected ParseStatus(RESOLVED), got %q ok=%v", st, ok)
	}
	if side, ok := ParseSide("OLD"); !ok || side != SideOld {
		t.Fatalf("expected ParseSide(OLD), got %q ok=%v", side, ok)
	}

	items := []Comment{
		{ID: "h1", Path: "app.go", Side: SideNew, StartLine: 10, EndLine: 10, Kind: KindIssue, Author: "", Status: StatusOpen, Body: "human review"},
		{ID: "a1", Path: "app.go", Side: SideNew, StartLine: 12, EndLine: 12, Kind: KindNote, Author: "agy", Status: StatusOpen, Body: "agent explanation"},
	}

	openHuman := OpenHumanComments(items)
	if len(openHuman) != 1 || openHuman[0].ID != "h1" {
		t.Fatalf("expected OpenHumanComments to exclude agent note, got %+v", openHuman)
	}

	batchMD := FormatMarkdown(items)
	if !strings.Contains(batchMD, "1. [issue] `app.go:10`: human review") || strings.Contains(batchMD, "agent explanation") {
		t.Fatalf("expected FormatMarkdown to exclude open agent note, got:\n%s", batchMD)
	}

	selMD := FormatSelectedMarkdown([]Comment{items[1]})
	if !strings.Contains(selMD, "1. [@agy] [note] `app.go:12`: agent explanation") {
		t.Fatalf("expected FormatSelectedMarkdown to prefix agent author badge, got:\n%s", selMD)
	}

	// Multi-line comment body indents continuation lines cleanly in Markdown lists.
	multiMD := FormatSelectedMarkdown([]Comment{
		{ID: "ml", Path: "app.go", Side: SideNew, StartLine: 4, EndLine: 4, Kind: KindIssue, Body: "fix race\nadd regression test"},
	})
	if !strings.Contains(multiMD, "1. [issue] `app.go:4`: fix race\n   add regression test\n") {
		t.Fatalf("expected indented multi-line body in Markdown, got:\n%s", multiMD)
	}

	// Explicit topContext preserves a comment's own differing ReviewContext inline.
	crossMD := FormatSelectedMarkdownWithContext([]Comment{
		{ID: "br", Path: "a.go", Side: SideNew, StartLine: 1, EndLine: 1, Kind: KindIssue, ReviewContext: "Review Context: `branch-diff` (`feat/x` vs `main`)", Body: "from branch"},
	}, "Review Context: `staged` (HEAD vs Git index)")
	if !strings.Contains(crossMD, "> Review Context: `staged`") || !strings.Contains(crossMD, "(`branch-diff` (`feat/x` vs `main`))") {
		t.Fatalf("expected differing comment ReviewContext preserved inline under explicit topContext, got:\n%s", crossMD)
	}

	// File-level comment (StartLine == 0) with a snippet is never falsely marked stale.
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reconciled, changed := ReconcileStale(repo, []Comment{
		{ID: "f1", Path: "app.go", Side: SideNew, StartLine: 0, EndLine: 0, Snippet: "package app", ContextHash: HashContext("package app"), Status: StatusOpen},
	})
	if changed || reconciled[0].Status != StatusOpen {
		t.Fatalf("expected file-level comment to stay open, changed=%v status=%s", changed, reconciled[0].Status)
	}
}
