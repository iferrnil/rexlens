package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestEditTextCursorWordNavigationAndSanitization(t *testing.T) {
	t.Parallel()

	text := "hello world_two three"
	cursor := len([]rune(text))

	if !editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: 'b', Mod: tea.ModAlt}) || cursor != 16 {
		t.Fatalf("expected alt+b to move to 'three' (16), got cursor=%d", cursor)
	}
	if !editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModCtrl}) || cursor != 6 {
		t.Fatalf("expected ctrl+left to move to 'world_two' (6), got cursor=%d", cursor)
	}
	if !editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModAlt}) || cursor != 15 {
		t.Fatalf("expected alt+right to end of 'world_two' (15), got cursor=%d", cursor)
	}
	if !editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}) || text != "hello  three" || cursor != 6 {
		t.Fatalf("expected ctrl+w to delete 'world_two', got text=%q cursor=%d", text, cursor)
	}
	if !editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: 'd', Mod: tea.ModAlt}) || text != "hello " || cursor != 6 {
		t.Fatalf("expected alt+d to delete ' three', got text=%q cursor=%d", text, cursor)
	}
	// ANSI / control-only input must be rejected after sanitization.
	if editTextCursor(&text, &cursor, tea.KeyPressMsg{Text: "\x1b[31m\x07"}) {
		t.Fatalf("expected ANSI-only msg.Text to be ignored")
	}
}

func TestInputSliceWindowAndFuzzyMatch(t *testing.T) {
	t.Parallel()

	longText := strings.Repeat("abcde", 20)
	win, cursorCol := sliceTextWindow(longText, len([]rune(longText)), 24)
	if ansi.StringWidth(win) > 24 || cursorCol >= 24 || cursorCol <= 0 || !strings.HasPrefix(win, "…") {
		t.Fatalf("unexpected sliding cursor window: width=%d cursorCol=%d text=%q", ansi.StringWidth(win), cursorCol, win)
	}

	if fuzzyMatch("a中b文c", "\xe4\x96") {
		t.Fatalf("expected cross-rune byte fragment not to fuzzy match")
	}
	if !fuzzyMatch("测试文件.go", "测文") {
		t.Fatalf("expected valid CJK rune subsequence to match")
	}
}
