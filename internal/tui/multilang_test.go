package tui

import (
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"

	"github.com/lang/rexlens/internal/snapshot"
)

func TestLexerCacheIsolationAndCompoundAndShebang(t *testing.T) {
	t.Parallel()

	hl := newSyntaxHighlighter()

	// Opening notes.txt first must NOT poison CMakeLists.txt via shared ".txt" cache key.
	txtLex := hl.lexerFor("docs/notes.txt", "hello")
	cmakeLex := hl.lexerFor("CMakeLists.txt", "cmake_minimum_required(VERSION 3.20)")
	if cmakeLex.Config().Name == lexers.Fallback.Config().Name {
		t.Fatalf("expected CMakeLists.txt not to fall back to %q (notes.txt resolved to %q)", cmakeLex.Config().Name, txtLex.Config().Name)
	}
	if strings.EqualFold(cmakeLex.Config().Name, txtLex.Config().Name) {
		t.Fatalf("expected CMakeLists.txt lexer (%q) distinct from notes.txt (%q)", cmakeLex.Config().Name, txtLex.Config().Name)
	}

	// Compound filenames & dotfiles without native extension match.
	for _, tc := range []struct {
		path string
		line string
	}{
		{"deploy/Dockerfile.prod", "FROM golang:1.26"},
		{"build/Makefile.inc", "all: build"},
		{".env.local", "API_KEY=secret"},
		{".zshrc", "export PATH=$HOME/bin:$PATH"},
		{"ios/Podfile", "platform :ios, '16.0'"},
	} {
		lex := hl.lexerFor(tc.path, tc.line)
		if lex.Config().Name == lexers.Fallback.Config().Name {
			t.Fatalf("expected compound/dotfile %q to resolve to non-fallback lexer, got %q", tc.path, lex.Config().Name)
		}
	}

	// Extensionless shebang scripts resolve to Python / Bash.
	pyLex := hl.lexerFor("bin/deploy", "#!/usr/bin/env python3")
	if !strings.Contains(strings.ToLower(pyLex.Config().Name), "python") {
		t.Fatalf("expected python lexer for shebang script, got %q", pyLex.Config().Name)
	}
	shLex := hl.lexerFor("scripts/run", "#!/bin/bash")
	if !strings.Contains(strings.ToLower(shLex.Config().Name), "bash") {
		t.Fatalf("expected bash lexer for shebang script, got %q", shLex.Config().Name)
	}

	// Unknown extension rendered without firstLine must NOT poison subsequent shebang detection.
	fallbackLex := hl.lexerFor("bin/deploy.tool", "")
	if fallbackLex.Config().Name != lexers.Fallback.Config().Name {
		t.Fatalf("expected fallback lexer when deploy.tool has no firstLine, got %q", fallbackLex.Config().Name)
	}
	shebangLex := hl.lexerFor("bin/deploy.tool", "#!/usr/bin/env python3")
	if !strings.Contains(strings.ToLower(shebangLex.Config().Name), "python") {
		t.Fatalf("expected python lexer for deploy.tool after shebang appears, got %q", shebangLex.Config().Name)
	}
}

func TestWholeFileMultiLineHighlighting(t *testing.T) {
	t.Parallel()

	hl := newSyntaxHighlighter()

	// 1. Go/C /* ... */ block comment keeps comment tokens on interior line.
	goLines := []string{
		"package main",
		"/*",
		"interior comment line",
		"*/",
		"func main() {}",
	}
	hl.prepareFileTokensWithKey("main.go", "", goLines)
	toks := hl.tokensForLine("main.go", 3, "interior comment line")
	if len(toks) == 0 || toks[0].tok.Category() != chroma.Comment {
		t.Fatalf("expected interior /* ... */ line to have Comment token, got %+v", toks)
	}

	// 2. Python """...""" docstring keeps LiteralString/LiteralStringDoc token on interior line.
	pyLines := []string{
		"def greet():",
		`    """`,
		"    docstring interior line",
		`    """`,
		"    return 1",
	}
	hl.prepareFileTokensWithKey("app.py", "", pyLines)
	pyToks := hl.tokensForLine("app.py", 3, "    docstring interior line")
	hasString := false
	for _, tok := range pyToks {
		if tok.tok == chroma.LiteralStringDoc || tok.tok.SubCategory() == chroma.LiteralString {
			hasString = true
			break
		}
	}
	if !hasString {
		t.Fatalf("expected interior Python docstring line to have LiteralStringDoc/LiteralString token, got %+v", pyToks)
	}

	// 3. Vue SFC highlights keywords inside <script> block.
	vueLines := []string{
		"<template><div>{{ count }}</div></template>",
		"<script>",
		"const count = 42",
		"return { count }",
		"</script>",
	}
	hl.prepareFileTokensWithKey("App.vue", "", vueLines)
	vueToks := hl.tokensForLine("App.vue", 3, "const count = 42")
	hasKeyword := false
	for _, tok := range vueToks {
		if tok.tok != chroma.Text {
			hasKeyword = true
			break
		}
	}
	if !hasKeyword {
		t.Fatalf("expected <script> interior line in .vue to receive non-Text tokens, got %+v", vueToks)
	}

	// 4. Middle-of-file edit with unchanged lineCount/firstLine/lastLine invalidates cached tokens.
	midBefore := []string{
		"package main",
		"// normal line",
		"var x = 1",
		"// trailing",
		"func end() {}",
	}
	hl.prepareFileTokensWithKey("mid.go", "", midBefore)
	beforeToks := hl.tokensForLine("mid.go", 3, "var x = 1")
	if len(beforeToks) == 0 || beforeToks[0].tok.Category() == chroma.Comment {
		t.Fatalf("expected var x = 1 not to be comment initially, got %+v", beforeToks)
	}

	midAfter := []string{
		"package main",
		"/*",
		"var x = 1",
		"*/",
		"func end() {}",
	}
	hl.prepareFileTokensWithKey("mid.go", "", midAfter)
	afterToks := hl.tokensForLine("mid.go", 3, "var x = 1")
	if len(afterToks) == 0 || afterToks[0].tok.Category() != chroma.Comment {
		t.Fatalf("expected middle-of-file comment edit with same lineCount/first/last to re-tokenize as Comment, got %+v", afterToks)
	}
}

func TestCodeFenceLangForFileMultiLanguage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		path      string
		firstLine string
		want      string
	}{
		{"Main.java", "", "java"},
		{"App.kt", "", "kotlin"},
		{"View.swift", "", "swift"},
		{"engine.cpp", "", "cpp"},
		{"Program.cs", "", "csharp"},
		{"api.proto", "", "protobuf"},
		{"deploy/Dockerfile.prod", "", "dockerfile"},
		{"Makefile", "", "makefile"},
		{"CMakeLists.txt", "", "cmake"},
		{"bin/deploy", "#!/usr/bin/env python3", "python"},
	}
	for _, tc := range cases {
		got := codeFenceLangForFile(tc.path, tc.firstLine)
		if got != tc.want {
			t.Fatalf("codeFenceLangForFile(%q, %q) = %q, want %q", tc.path, tc.firstLine, got, tc.want)
		}
	}
}

func TestIsGeneratedOrLockfileMultiLanguage(t *testing.T) {
	t.Parallel()

	positives := []string{
		"uv.lock", "bun.lock", "ios/Podfile.lock", "Package.resolved",
		"pubspec.lock", "gradle.lockfile", "flake.lock",
		"gen/api_pb2.py", "lib/model.g.dart", "dist/bundle.js.map", "tests/ui.snap",
	}
	for _, p := range positives {
		if !snapshot.IsGeneratedOrLockfile(p) {
			t.Fatalf("expected %q to be treated as generated/lockfile", p)
		}
	}

	negatives := []string{"main.go", "src/app.ts", "app/main.py"}
	for _, p := range negatives {
		if snapshot.IsGeneratedOrLockfile(p) {
			t.Fatalf("expected %q not to be treated as generated/lockfile", p)
		}
	}
}

func TestSanitizeSingleLineStripsBOM(t *testing.T) {
	t.Parallel()

	got := sanitizeSingleLine("\uFEFFa\tb")
	if got != "a    b" {
		t.Fatalf("expected BOM stripped and tab expanded to 'a    b', got %q", got)
	}
}
