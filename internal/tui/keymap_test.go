package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func TestDefaultKeymapHasZeroWarningsAndDefaults(t *testing.T) {
	t.Parallel()

	km := NewKeymap(nil)
	if ws := km.Warnings(); len(ws) != 0 {
		t.Fatalf("expected 0 warnings on default keymap, got %v", ws)
	}
	if got := km.Primary(actQuickOpen); got != "Ctrl+P" {
		t.Fatalf("expected actQuickOpen primary Ctrl+P, got %q", got)
	}
	if got := km.Primary(actToggleReviewed); got != "Space" {
		t.Fatalf("expected actToggleReviewed primary Space, got %q", got)
	}
	if got := km.SeqLabel(actCommentsPanel, actCommentsSend); got != "m → s" {
		t.Fatalf("expected comments send sequence m → s, got %q", got)
	}
	if !km.Matches(actToggleReviewed, " ") || !km.Matches(actToggleReviewed, "space") {
		t.Fatalf("expected both space tokens to match actToggleReviewed")
	}
	if act, ok := km.ResolveMain("s", false); !ok || act != actToggleSplit {
		t.Fatalf("expected normal mode 's' -> actToggleSplit, got %v %v", act, ok)
	}
	if act, ok := km.ResolveMain("s", true); !ok || act != actVisualSend {
		t.Fatalf("expected visual mode 's' -> actVisualSend, got %v %v", act, ok)
	}
}

func TestParseKeyBindingsJSONAndAliasesAndSafetyRails(t *testing.T) {
	t.Parallel()

	raw := `{
		"quick_open": "Ctrl+F",
		"repo-search": ["f", "ctrl+g"],
		"toggle_split": "V",
		"revertHunk": [],
		"revertFile": false,
		"flipSidebar": null,
		"copyCode": "",
		"toggleWrap": "ctrl+c",
		"unknownAction": ["z"]
	}`
	cfg, err := ParseKeyBindingsJSON(raw)
	if err != nil {
		t.Fatalf("ParseKeyBindingsJSON failed: %v", err)
	}
	km := NewKeymap(cfg)

	if act, ok := km.ResolveMain("ctrl+f", false); !ok || act != actQuickOpen {
		t.Fatalf("expected ctrl+f -> actQuickOpen, got %v %v", act, ok)
	}
	if act, ok := km.ResolveMain("V", false); !ok || act != actToggleSplit {
		t.Fatalf("expected uppercase 'V' -> actToggleSplit, got %v %v", act, ok)
	}
	if act, ok := km.ResolveMain("v", false); !ok || act != actVisualSelect {
		t.Fatalf("expected lowercase 'v' preserved for actVisualSelect, got %v %v", act, ok)
	}
	for _, disabled := range []KeyAction{actRevertHunk, actRevertFile, actFlipSidebar, actCopyCode, actToggleWrap} {
		if km.Primary(disabled) != "—" {
			t.Fatalf("expected disabled action %v to show '—', got %q", disabled, km.Primary(disabled))
		}
	}
	if km.Matches(actToggleWrap, "ctrl+c") {
		t.Fatalf("reserved safety key ctrl+c must not bind to actToggleWrap")
	}

	ws := strings.Join(km.Warnings(), "\n")
	if !strings.Contains(ws, "unknown action") || !strings.Contains(ws, "reserved key") || !strings.Contains(ws, "reassigned") {
		t.Fatalf("expected warnings for unknown action, reserved key, and collision (repoSearch 'f' vs toggleFullContext); got:\n%s", ws)
	}

	// Explicit override repoSearch=["f"] must win over un-overridden default toggleFullContext=["f"].
	if act, ok := km.ResolveMain("f", false); !ok || act != actRepoSearch {
		t.Fatalf("expected explicit override 'f' -> actRepoSearch, got %v %v", act, ok)
	}

	// Arrow/navigation fallbacks keep working even when down/up are rebound.
	kmNav := NewKeymap(KeyBindingsConfig{"down": {"j"}, "up": {"k"}})
	if act, ok := kmNav.ResolveMain("down", false); !ok || act != actDown {
		t.Fatalf("expected down arrow fallback to resolve actDown, got %v %v", act, ok)
	}
	if act, ok := kmNav.ResolveMain("pgdown", false); !ok || act != actHalfPageDown {
		t.Fatalf("expected pgdown fallback to resolve actHalfPageDown, got %v %v", act, ok)
	}

	if _, err := ParseKeyBindingsJSON(`{"revertHunk": true}`); err == nil {
		t.Fatalf("expected boolean true keybinding to fail parsing")
	}

	// Post-pass detects visualSend overlap against actions declared after visualSend (e.g. copyCode)
	// and comments panel overlap against up/down navigation.
	kmOverlap := NewKeymap(KeyBindingsConfig{
		"visualSend":   {"y"},
		"commentsSend": {"j"},
	})
	overlapWS := strings.Join(kmOverlap.Warnings(), "\n")
	if !strings.Contains(overlapWS, "visual mode") || !strings.Contains(overlapWS, "comments panel") {
		t.Fatalf("expected post-pass overlap warnings for visualSend->copyCode and commentsSend->down, got:\n%s", overlapWS)
	}
}

func TestUserConfigLoadsKeyBindingsFromDisk(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	content := `{
		"diffTheme": "nord",
		"keybindings": {
			"quickOpen": ["ctrl+f"],
			"revertFile": false
		}
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	uc, ok := loadUserConfigFile(cfgPath)
	if !ok {
		t.Fatalf("expected loadUserConfigFile to succeed")
	}
	if uc.DiffTheme != "nord" {
		t.Fatalf("expected diffTheme nord, got %q", uc.DiffTheme)
	}
	if got := uc.KeyBindings["quickOpen"]; len(got) != 1 || got[0] != "ctrl+f" {
		t.Fatalf("expected quickOpen=[ctrl+f], got %#v", got)
	}
	if got, exists := uc.KeyBindings["revertFile"]; !exists || len(got) != 0 {
		t.Fatalf("expected revertFile explicitly empty, got %#v exists=%v", got, exists)
	}
}

func TestModelCustomKeybindingsEndToEnd(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	store := comments.NewMemoryStore()

	m := newModel(Options{
		RepoDir:        repo,
		Scope:          snapshot.ScopeUncommitted,
		TreeSide:       TreeRight,
		MemoryComments: true,
		KeyBindings: KeyBindingsConfig{
			"toggleSplit":  {"z"},
			"quickOpen":    {"ctrl+f"},
			"visualSend":   {"S"},
			"revertHunk":   {},
			"revertFile":   {},
			"commentsCopy": {"C"},
			"commentsSend": {"W"},
		},
	})
	m.commentStore = store

	diff := snapshot.DiffSummary{
		Scope:          snapshot.ScopeUncommitted,
		TotalFiles:     1,
		TotalAdditions: 1,
		Files: []snapshot.FileChange{
			{
				Path:      "main.go",
				Status:    "M",
				Kind:      snapshot.KindFile,
				Additions: 1,
				Hunks: []snapshot.Hunk{
					{
						Header:   "@@ -1,2 +1,3 @@",
						OldStart: 1,
						OldCount: 2,
						NewStart: 1,
						NewCount: 3,
						Lines: []snapshot.DiffLine{
							{Kind: snapshot.LineContext, OldLine: 1, NewLine: 1, Text: "package main"},
							{Kind: snapshot.LineAdd, NewLine: 2, Text: "func hello() {}"},
						},
					},
				},
			},
		},
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{seq: m.loadSeq, summary: diff, comments: []comments.Comment{{
		ID:        "c1",
		Path:      "main.go",
		StartLine: 2,
		EndLine:   2,
		Body:      "check this",
		Status:    comments.StatusOpen,
	}}})
	m = next.(Model)

	// 1. Old 's' key no longer toggles split; new 'z' does.
	next, _ = m.Update(tea.KeyPressMsg{Text: "s"})
	m = next.(Model)
	if m.splitMode {
		t.Fatalf("expected old key 's' not to toggle splitMode after rebind")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "z"})
	m = next.(Model)
	if !m.splitMode {
		t.Fatalf("expected custom key 'z' to toggle splitMode")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "z"})
	m = next.(Model)

	// 2. Rebound quickOpen ('ctrl+f') works; old 'ctrl+p' is ignored.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.mode == modeFilter {
		t.Fatalf("expected unbound ctrl+p not to enter filterMode")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.mode != modeFilter {
		t.Fatalf("expected rebound ctrl+f to enter filterMode")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// 3. Disabled revertFile/revertHunk do nothing on X/x.
	next, cmd := m.Update(tea.KeyPressMsg{Text: "X"})
	m = next.(Model)
	if cmd != nil || m.revertConfirmPath != "" {
		t.Fatalf("expected disabled revertFile key 'X' to do nothing")
	}
	next, cmd = m.Update(tea.KeyPressMsg{Text: "x"})
	m = next.(Model)
	if cmd != nil {
		t.Fatalf("expected disabled revertHunk key 'x' to do nothing")
	}

	// 4. Command palette still executes split toggle and reflects dynamic shortcut labels.
	var foundSplit, foundQuickOpen bool
	for _, a := range m.availablePaletteActions() {
		if a.id == "split" {
			foundSplit = true
			if a.shortcut != "z" {
				t.Fatalf("expected palette split shortcut 'z', got %q", a.shortcut)
			}
		}
		if a.id == "filter-tree" {
			foundQuickOpen = true
			if a.shortcut != "Ctrl+F" {
				t.Fatalf("expected palette quickOpen shortcut 'Ctrl+F', got %q", a.shortcut)
			}
		}
	}
	if !foundSplit || !foundQuickOpen {
		t.Fatalf("expected split and filter-tree actions in palette")
	}
	next, _ = m.executePaletteAction("split")
	m = next.(Model)
	if !m.splitMode {
		t.Fatalf("expected palette 'split' action to work even when custom-bound")
	}

	// 5. Visual mode shows dynamic visualSend shortcut ('S') in footer and help reflects custom bindings.
	m.activePane = focusDiff
	next, _ = m.Update(tea.KeyPressMsg{Text: "v"})
	m = next.(Model)
	if !m.visualMode {
		t.Fatalf("expected v to enter visual mode")
	}
	footer := m.renderFooter()
	if !strings.Contains(footer, "S send to agent") {
		t.Fatalf("expected footer in visual mode to display custom visualSend key 'S', got %q", footer)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	helpText := strings.Join(m.helpBodyLines(), "\n")
	if !strings.Contains(helpText, "Ctrl+F") || !strings.Contains(helpText, "— / —") {
		t.Fatalf("expected help text to reflect Ctrl+F and disabled revert keys, got:\n%s", helpText)
	}

	// 6. Rebound commentsCopy ('C') works inside comments panel.
	next, _ = m.Update(tea.KeyPressMsg{Text: "m"})
	m = next.(Model)
	if m.mode != modeCommentsList {
		t.Fatalf("expected comments panel to open")
	}
	next, copyCmd := m.Update(tea.KeyPressMsg{Text: "C"})
	m = next.(Model)
	if copyCmd == nil {
		t.Fatalf("expected custom commentsCopy key 'C' to trigger clipboard command")
	}
	overlay := m.renderCommentsOverlay(30)
	if !strings.Contains(overlay, "W send open") || !strings.Contains(overlay, "C copy") {
		t.Fatalf("expected comments overlay hint to reflect custom keys W and C, got:\n%s", overlay)
	}

	// 7. Disabled actions (e.g. quit=false, commentsDelete=false) are omitted cleanly from footer/overlay hints.
	mDisabled := newModel(Options{
		RepoDir:     repo,
		Scope:       snapshot.ScopeUncommitted,
		KeyBindings: KeyBindingsConfig{"quit": {}, "commentsDelete": {}},
	})
	next, _ = mDisabled.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	mDisabled = next.(Model)
	if f := mDisabled.renderFooter(); strings.Contains(f, "— quit") {
		t.Fatalf("expected disabled quit action omitted from footer, got %q", f)
	}
	if o := mDisabled.renderCommentsOverlay(30); strings.Contains(o, "— del") {
		t.Fatalf("expected disabled commentsDelete action omitted from comments overlay, got %q", o)
	}
}

func TestKeySpecSpaceAndSplitAliasAndStolenKeyPruning(t *testing.T) {
	t.Parallel()

	kmDefault := NewKeymap(nil)
	if !kmDefault.Matches(actToggleSplit, "s") || !kmDefault.Matches(actToggleSplit, "|") {
		t.Fatalf("expected default toggleSplit to match both 's' and '|'")
	}

	cfg, err := ParseKeyBindingsJSON(`{"toggleReviewed": " ", "quickOpen": "f"}`)
	if err != nil {
		t.Fatal(err)
	}
	km := NewKeymap(cfg)
	if !km.Matches(actToggleReviewed, "space") || km.Primary(actToggleReviewed) != "Space" {
		t.Fatalf("expected literal space string to bind Space, got %q", km.Primary(actToggleReviewed))
	}
	if km.Primary(actToggleFullContext) != "—" || km.Matches(actToggleFullContext, "f") {
		t.Fatalf("expected stolen key 'f' removed from toggleFullContext, got primary=%q", km.Primary(actToggleFullContext))
	}

	// Alias normalization in MergeKeyBindingsConfig ensures override beats base across snake_case vs camelCase.
	merged := MergeKeyBindingsConfig(
		KeyBindingsConfig{"quick_open": {"ctrl+k"}},
		KeyBindingsConfig{"quickOpen": {"ctrl+f"}},
	)
	kmMerged := NewKeymap(merged)
	if !kmMerged.Matches(actQuickOpen, "ctrl+f") || kmMerged.Matches(actQuickOpen, "ctrl+k") {
		t.Fatalf("expected camelCase override to beat snake_case base, primary=%q", kmMerged.Primary(actQuickOpen))
	}
}
