package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchRepoFindsMatches(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.go"), []byte("package main\n\nfunc UniqueMarkerXYZ() {}\n"), 0o644); err != nil {
		t.Fatalf("writing hello.go: %v", err)
	}

	hits, truncated, err := searchRepo(context.Background(), dir, "UniqueMarkerXYZ")
	if err != nil {
		t.Fatalf("searchRepo failed: %v", err)
	}
	if truncated {
		t.Fatalf("expected truncated=false for single match")
	}
	if len(hits) != 1 || hits[0].Path != "hello.go" || hits[0].Line != 3 {
		t.Fatalf("unexpected search hits: %+v", hits)
	}
}

func TestParseSearchHitLineNULAndColonPaths(t *testing.T) {
	t.Parallel()

	// rg --null format: path\0line:text (with colon inside path).
	h1, ok1 := parseSearchHitLine("./dir:v1/foo:bar.go\x0042:  return ok")
	if !ok1 || h1.Path != "dir:v1/foo:bar.go" || h1.Line != 42 || h1.Text != "return ok" {
		t.Fatalf("unexpected rg --null hit: ok=%v hit=%+v", ok1, h1)
	}

	// git grep -z format: path\0line\0text (with colon inside path).
	h2, ok2 := parseSearchHitLine("dir/a:b.go\x0017\x00const x = 1:2")
	if !ok2 || h2.Path != "dir/a:b.go" || h2.Line != 17 || h2.Text != "const x = 1:2" {
		t.Fatalf("unexpected git grep -z hit: ok=%v hit=%+v", ok2, h2)
	}
}

func TestStreamSearchCmdPerFileCapAndTruncated(t *testing.T) {
	t.Parallel()

	// Create 17 files, each with 12 matching lines.
	// With perFileMax=10 and maxHits=150, result caps at 150 and truncated=true.
	dir := t.TempDir()
	var body strings.Builder
	for range 12 {
		body.WriteString("MatchTokenXYZ line\n")
	}
	for i := range 17 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(body.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	hits, truncated, err := searchRepo(context.Background(), dir, "MatchTokenXYZ")
	if err != nil {
		t.Fatalf("searchRepo failed: %v", err)
	}
	if len(hits) != 150 || !truncated {
		t.Fatalf("expected 150 hits with truncated=true, got len=%d truncated=%v", len(hits), truncated)
	}

	// Verify per-file cap when only 1 file has 12 matches: max 10 returned and truncated=false.
	singleDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(singleDir, "single.txt"), []byte(body.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	singleHits, singleTrunc, err := searchRepo(context.Background(), singleDir, "MatchTokenXYZ")
	if err != nil {
		t.Fatalf("single-file searchRepo failed: %v", err)
	}
	if len(singleHits) > 10 || singleTrunc {
		t.Fatalf("expected <=10 per-file hits with truncated=false, got len=%d truncated=%v", len(singleHits), singleTrunc)
	}
}

func TestSearchRepoCapsLongMinifiedLine(t *testing.T) {
	t.Parallel()

	// Verify parseSearchHitLine caps hit.Text to maxSearchHitTextRunes.
	huge := "minified.js\x001:" + strings.Repeat("a中", 1000)
	hit, ok := parseSearchHitLine(huge)
	if !ok {
		t.Fatalf("expected parseSearchHitLine to succeed on long line")
	}
	if gotRunes := len([]rune(hit.Text)); gotRunes > maxSearchHitTextRunes {
		t.Fatalf("expected hit.Text capped to <= %d runes, got %d", maxSearchHitTextRunes, gotRunes)
	}

	// Verify searchRepo handles a >16KB single-line minified file without error or unbounded hit.Text.
	dir := t.TempDir()
	longPayload := "UniqueNeedle999 " + strings.Repeat("x", 20000) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "bundle.min.js"), []byte(longPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, _, err := searchRepo(context.Background(), dir, "UniqueNeedle999")
	if err != nil {
		t.Fatalf("searchRepo failed on minified file: %v", err)
	}
	if len(hits) != 1 || len([]rune(hits[0].Text)) > maxSearchHitTextRunes {
		t.Fatalf("expected 1 bounded hit from minified file, got %+v", hits)
	}
}
