package tui

import (
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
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

// renderTextWithCursor renders a visible block/bar cursor inside text at rune index cursor.
func renderTextWithCursor(text string, cursor int) string {
	runes := []rune(text)
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	if cursor == len(runes) {
		return text + "█"
	}
	return string(runes[:cursor]) + "▏" + string(runes[cursor:])
}

func runeLen(s string) int {
	return utf8.RuneCountInString(s)
}
