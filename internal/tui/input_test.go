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

func TestWrapTextWithCursorMultiLineAndCJK(t *testing.T) {
	t.Parallel()

	// Explicit newline places cursor at start of second line.
	lines, row, col := wrapTextWithCursor("hello\nworld", 6, 20, 4)
	if len(lines) != 2 || lines[0] != "hello" || lines[1] != "world" || row != 1 || col != 0 {
		t.Fatalf("unexpected newline wrap: lines=%q row=%d col=%d", lines, row, col)
	}

	// Double-width CJK soft wraps before exceeding display width.
	cjk := "你好世界测试"
	cjkLines, cRow, cCol := wrapTextWithCursor(cjk, len([]rune(cjk)), 6, 4)
	if len(cjkLines) != 2 || cjkLines[0] != "你好世" || cjkLines[1] != "界测试" || cRow != 1 || cCol != 6 {
		t.Fatalf("unexpected CJK wrap: lines=%q row=%d col=%d", cjkLines, cRow, cCol)
	}

	// Viewport windowing scrolls when line count exceeds maxLines while tracking cursor.
	scrollText := "l1\nl2\nl3\nl4\nl5"
	vis, sRow, sCol := wrapTextWithCursor(scrollText, len([]rune(scrollText)), 10, 3)
	if len(vis) != 3 || vis[0] != "l3" || vis[2] != "l5" || sRow != 2 || sCol != 2 {
		t.Fatalf("unexpected scrolled window: vis=%q row=%d col=%d", vis, sRow, sCol)
	}

	// Vertical cursor movement across multi-line text preserves column or clamps to shorter line.
	ml := "abcdef\nxy\n123456"
	if got := moveCursorVertical(ml, 4, 1); got != 9 { // col 4 on line 0 -> clamped to end of "xy" (index 9)
		t.Fatalf("expected down from col 4 to clamp at 9, got %d", got)
	}
	if got := moveCursorVertical(ml, 14, -1); got != 9 { // col 4 on line 2 -> clamped to end of "xy" (index 9)
		t.Fatalf("expected up from line 2 col 4 to clamp at 9, got %d", got)
	}
	if got := moveCursorVertical(ml, 8, -1); got != 1 { // col 1 on line 1 -> col 1 on line 0
		t.Fatalf("expected up from line 1 col 1 to land at 1, got %d", got)
	}

	// Multi-line paste preserves newlines while normalizing CRLF and stripping ANSI.
	buf := ""
	cur := 0
	if !insertMultilineTextAtCursor(&buf, &cur, "\x1b[31mline1\x1b[0m\r\nline2") || buf != "line1\nline2" || cur != 11 {
		t.Fatalf("unexpected multiline paste: buf=%q cur=%d", buf, cur)
	}
}
