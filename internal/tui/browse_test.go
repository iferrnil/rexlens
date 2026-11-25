package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractSymbolsGoAndLua(t *testing.T) {
	t.Parallel()

	goLines := []string{
		"package demo",
		"type Service struct{}",
		"func NewService() *Service { return nil }",
		"func (s *Service) Run() error { return nil }",
	}
	syms := extractSymbols("service.go", goLines)
	if len(syms) != 3 {
		t.Fatalf("expected 3 Go symbols, got %+v", syms)
	}
	if syms[0].Name != "Service" || syms[1].Name != "NewService" || syms[2].Name != "*Service.Run" {
		t.Fatalf("unexpected Go symbols: %+v", syms)
	}

	luaLines := []string{
		"local function helper()",
		"end",
		"function M.setup(opts)",
		"end",
	}
	luaSyms := extractSymbols("plugin.lua", luaLines)
	if len(luaSyms) != 2 || luaSyms[0].Name != "helper" || luaSyms[1].Name != "M.setup" {
		t.Fatalf("unexpected Lua symbols: %+v", luaSyms)
	}
}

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

func TestExtractMarkdownHeadingsIgnoresCodeFences(t *testing.T) {
	t.Parallel()

	md := []string{
		"# Overview",
		"Intro text",
		"```bash",
		"# this is a shell comment inside fence",
		"```",
		"## Phase 1",
		"### Details ###",
	}
	syms := extractSymbols("PLAN.md", md)
	if len(syms) != 3 {
		t.Fatalf("expected 3 markdown headings, got %+v", syms)
	}
	if syms[0].Kind != "h1" || syms[0].Name != "Overview" || syms[0].Line != 1 ||
		syms[1].Kind != "h2" || syms[1].Name != "Phase 1" || syms[1].Line != 6 ||
		syms[2].Kind != "h3" || syms[2].Name != "Details" || syms[2].Line != 7 {
		t.Fatalf("unexpected markdown headings: %+v", syms)
	}
}
