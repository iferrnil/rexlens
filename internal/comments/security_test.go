package comments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommentsNullJSONTraversalAndSafeFence(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.go")
	if err := os.WriteFile(outsideFile, []byte("line1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(repo, "sym.go")); err != nil {
		t.Fatal(err)
	}

	// Null JSON loads as empty non-nil slice.
	st := NewStore(repo)
	if err := os.MkdirAll(filepath.Dir(st.Path()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.Path(), []byte("null\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.Load()
	if err != nil || loaded == nil || len(loaded) != 0 {
		t.Fatalf("expected non-nil empty slice on JSON null, got %#v err=%v", loaded, err)
	}

	// ReconcileStale marks traversal & escaping-symlink paths stale instead of reading outside repo.
	items := []Comment{
		{ID: "1", Path: "../secret.go", Side: SideNew, StartLine: 1, EndLine: 1, ContextHash: HashContext("line1"), Status: StatusOpen},
		{ID: "2", Path: "sym.go", Side: SideNew, StartLine: 1, EndLine: 1, ContextHash: HashContext("line1"), Status: StatusOpen},
	}
	reconciled, changed := ReconcileStale(repo, items)
	if !changed || reconciled[0].Status != StatusStale || reconciled[1].Status != StatusStale {
		t.Fatalf("expected traversal and escaping symlink comments marked stale, got %+v", reconciled)
	}

	// FormatSelectedMarkdown scales fence longer than triple backticks inside snippet.
	md := FormatSelectedMarkdown([]Comment{{
		ID:        "3",
		Path:      "doc.md",
		StartLine: 1,
		Body:      "check fence",
		Snippet:   "```go\nhello\n```",
		Status:    StatusOpen,
	}})
	if !strings.Contains(md, "   ````\n") {
		t.Fatalf("expected 4-backtick fence in markdown output, got:\n%s", md)
	}

	// Oversized (>2MB) file is skipped rather than falsely marked stale.
	bigPath := filepath.Join(repo, "big.txt")
	if err := os.WriteFile(bigPath, []byte(strings.Repeat("a", 2*1024*1024+16)), 0o644); err != nil {
		t.Fatal(err)
	}
	bigItems := []Comment{{
		ID:          "big",
		Path:        "big.txt",
		Side:        SideNew,
		StartLine:   1,
		EndLine:     1,
		ContextHash: "anything",
		Status:      StatusOpen,
	}}
	bigOut, bigChanged := ReconcileStale(repo, bigItems)
	if bigChanged || bigOut[0].Status != StatusOpen {
		t.Fatalf("expected >2MB file skipped without marking stale, got changed=%v status=%s", bigChanged, bigOut[0].Status)
	}
}
