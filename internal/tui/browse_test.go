package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSearchRepoFindsMatches(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package main\n\nfunc UniqueMarkerXYZ() {}\n"), 0o644); err != nil {
		t.Fatalf("writing hello.go: %v", err)
	}

	hits, err := searchRepo(context.Background(), dir, "UniqueMarkerXYZ")
	if err != nil {
		t.Fatalf("searchRepo failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Path != "hello.go" || hits[0].Line != 3 {
		t.Fatalf("unexpected search hits: %+v", hits)
	}
}
