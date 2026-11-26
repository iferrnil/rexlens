package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexeditor/internal/snapshot"
)

func TestP2AMiscFixes(t *testing.T) {
	t.Parallel()

	// 1. WatchConfig{LiveWatch: false, Configured: true} (from NormalizeWatchConfig) stays false.
	cfg := NormalizeWatchConfig(WatchConfig{LiveWatch: false})
	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, Watch: cfg})
	if m.watchCfg.LiveWatch {
		t.Fatalf("expected explicit LiveWatch=false preserved")
	}

	// 2. fuzzyMatch matches CJK runes rather than cross-rune byte fragments.
	if fuzzyMatch("a中b文c", "\xe4\x96") {
		t.Fatalf("expected cross-rune byte fragment not to fuzzy match")
	}
	if !fuzzyMatch("测试文件.go", "测文") {
		t.Fatalf("expected valid CJK rune subsequence to match")
	}

	// 3. formatRecvType supports Go multi-type-param *ast.IndexListExpr.
	syms := extractGoSymbols(`package p
type Pair[K, V any] struct{}
func (p *Pair[K, V]) Get() {}
`)
	foundGeneric := false
	for _, s := range syms {
		if s.Name == "*Pair.Get" {
			foundGeneric = true
		}
	}
	if !foundGeneric {
		t.Fatalf("expected *Pair.Get from IndexListExpr receiver, got %+v", syms)
	}

	// 4. Ctrl+C returns tea.Quit across filter, outline, grep, search, and comment modes.
	for _, mode := range []string{"filter", "outline", "grep", "search", "comment"} {
		tm := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
		switch mode {
		case "filter":
			tm.filterMode = true
		case "outline":
			tm.outlineMode = true
		case "grep":
			tm.grepMode = true
		case "search":
			tm.searchMode = true
		case "comment":
			tm.commentMode = true
		}
		_, cmd := tm.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		if cmd == nil {
			t.Fatalf("expected Ctrl+C to return quit cmd in %s mode", mode)
		}
		if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
			t.Fatalf("expected tea.QuitMsg for Ctrl+C in %s mode", mode)
		}
	}

	// 5. h / l in focusFiles collapse/expand commit and turn group nodes.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 25})
	m = next.(Model)
	m.scope = snapshot.ScopeCommit
	m.commits = []snapshot.CommitInfo{{Hash: "abc1234", ShortHash: "abc1234", Subject: "init"}}
	m.commitIdx = 0
	m.commitExpanded[0] = true
	m.rebuildTree()
	m.activePane = focusFiles
	m.treeCursor = 0

	next, _ = m.Update(tea.KeyPressMsg{Text: "h"})
	m = next.(Model)
	if m.commitExpanded[0] {
		t.Fatalf("expected 'h' in focusFiles to collapse commit group node")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "l"})
	m = next.(Model)
	if !m.commitExpanded[0] {
		t.Fatalf("expected 'l' in focusFiles to expand commit group node")
	}
}
