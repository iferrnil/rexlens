package tui

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// editTextCursor applies rune-safe single-line editing (left/right, Home/End, Ctrl+A/E/U/K,
// Backspace, Delete, text insertion) to *text and *cursor. Returns true if the event was handled.
func editTextCursor(text *string, cursor *int, msg tea.KeyPressMsg) bool {
	runes := []rune(*text)
	pos := *cursor
	if pos < 0 {
		pos = 0
	}
	if pos > len(runes) {
		pos = len(runes)
	}

	switch msg.String() {
	case "left", "ctrl+b":
		if pos > 0 {
			pos--
		}
		*cursor = pos
		return true
	case "right", "ctrl+f":
		if pos < len(runes) {
			pos++
		}
		*cursor = pos
		return true
	case "home", "ctrl+a":
		*cursor = 0
		return true
	case "end", "ctrl+e":
		*cursor = len(runes)
		return true
	case "ctrl+u":
		if pos > 0 {
			*text = string(runes[pos:])
			*cursor = 0
		}
		return true
	case "ctrl+k":
		if pos < len(runes) {
			*text = string(runes[:pos])
		}
		*cursor = pos
		return true
	case "backspace":
		if pos > 0 {
			next := make([]rune, 0, len(runes)-1)
			next = append(next, runes[:pos-1]...)
			next = append(next, runes[pos:]...)
			*text = string(next)
			*cursor = pos - 1
		}
		return true
	case "delete", "ctrl+d":
		if pos < len(runes) {
			next := make([]rune, 0, len(runes)-1)
			next = append(next, runes[:pos]...)
			next = append(next, runes[pos+1:]...)
			*text = string(next)
		}
		*cursor = pos
		return true
	default:
		if msg.Text != "" {
			ins := []rune(msg.Text)
			next := make([]rune, 0, len(runes)+len(ins))
			next = append(next, runes[:pos]...)
			next = append(next, ins...)
			next = append(next, runes[pos:]...)
			*text = string(next)
			*cursor = pos + len(ins)
			return true
		}
		return false
	}
}

// insertTextAtCursor collapses newlines/control characters and inserts sanitized text at *cursor.
func insertTextAtCursor(text *string, cursor *int, raw string) bool {
	if raw == "" {
		return false
	}
	collapsed := strings.ReplaceAll(raw, "\r\n", " ")
	collapsed = strings.ReplaceAll(collapsed, "\n", " ")
	collapsed = strings.ReplaceAll(collapsed, "\r", " ")
	san := sanitizeSingleLine(collapsed)
	if san == "" {
		return false
	}

	runes := []rune(*text)
	pos := *cursor
	if pos < 0 {
		pos = 0
	}
	if pos > len(runes) {
		pos = len(runes)
	}
	ins := []rune(san)
	next := make([]rune, 0, len(runes)+len(ins))
	next = append(next, runes[:pos]...)
	next = append(next, ins...)
	next = append(next, runes[pos:]...)
	*text = string(next)
	*cursor = pos + len(ins)
	return true
}

// sliceTextWindow slices text into a horizontal window keeping rune index cursor visible
// within maxWidth terminal columns, and returns the visible string alongside the cursor's
// 0-based display-column offset within visible.
func sliceTextWindow(text string, cursor, maxWidth int) (string, int) {
	runes := []rune(text)
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}

	if maxWidth <= 0 || ansi.StringWidth(text)+1 <= maxWidth {
		return text, ansi.StringWidth(string(runes[:cursor]))
	}

	budget := max(4, maxWidth)
	start := 0
	prefixReserve := 0
	for ansi.StringWidth(string(runes[start:cursor]))+prefixReserve+1 > budget && start < cursor {
		start++
		prefixReserve = 1 // reserve 1 col for leading "…"
	}

	avail := budget - prefixReserve
	end := cursor
	for end < len(runes) {
		nextW := ansi.StringWidth(string(runes[start : end+1]))
		suffixNeed := 0
		if end+1 < len(runes) {
			suffixNeed = 1
		}
		if nextW+suffixNeed > avail {
			break
		}
		end++
	}

	var sb strings.Builder
	if start > 0 {
		sb.WriteRune('…')
	}
	sb.WriteString(string(runes[start:end]))
	if end < len(runes) {
		sb.WriteRune('…')
	}
	cursorCol := prefixReserve + ansi.StringWidth(string(runes[start:cursor]))
	return sb.String(), cursorCol
}

func newBarCursor(x, y int) *tea.Cursor {
	cur := tea.NewCursor(max(0, x), max(0, y))
	cur.Shape = tea.CursorBar
	cur.Blink = true
	return cur
}

func runeLen(s string) int {
	return utf8.RuneCountInString(s)
}
