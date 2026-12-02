package tui

import (
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

var singleLineReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func prevWordPos(runes []rune, pos int) int {
	i := pos
	for i > 0 && !isWordRune(runes[i-1]) {
		i--
	}
	for i > 0 && isWordRune(runes[i-1]) {
		i--
	}
	return i
}

func nextWordPos(runes []rune, pos int) int {
	i := pos
	n := len(runes)
	for i < n && !isWordRune(runes[i]) {
		i++
	}
	for i < n && isWordRune(runes[i]) {
		i++
	}
	return i
}

// editTextCursor applies rune-safe single-line editing (left/right, word navigation/deletion,
// Home/End, Ctrl+A/E/U/K/W, Backspace, Delete, sanitized text insertion) to *text and *cursor.
// Returns true if the event was handled.
func editTextCursor(text *string, cursor *int, msg tea.KeyPressMsg) bool {
	runes := []rune(*text)
	pos := min(max(*cursor, 0), len(runes))

	switch msg.String() {
	case "left", "ctrl+b":
		*cursor = max(0, pos-1)
		return true
	case "right", "ctrl+f":
		*cursor = min(len(runes), pos+1)
		return true
	case "alt+left", "alt+b", "ctrl+left":
		*cursor = prevWordPos(runes, pos)
		return true
	case "alt+right", "alt+f", "ctrl+right":
		*cursor = nextWordPos(runes, pos)
		return true
	case "home", "ctrl+a":
		*cursor = 0
		return true
	case "end", "ctrl+e":
		*cursor = len(runes)
		return true
	case "ctrl+w", "alt+backspace", "ctrl+backspace":
		if prev := prevWordPos(runes, pos); prev < pos {
			*text = string(slices.Delete(runes, prev, pos))
			*cursor = prev
		}
		return true
	case "alt+d", "alt+delete":
		if nextEnd := nextWordPos(runes, pos); nextEnd > pos {
			*text = string(slices.Delete(runes, pos, nextEnd))
		}
		*cursor = pos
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
			*text = string(slices.Delete(runes, pos-1, pos))
			*cursor = pos - 1
		}
		return true
	case "delete", "ctrl+d":
		if pos < len(runes) {
			*text = string(slices.Delete(runes, pos, pos+1))
		}
		*cursor = pos
		return true
	default:
		if msg.Text == "" {
			return false
		}
		return insertSanitizedAtCursor(text, cursor, sanitizeSingleLine(msg.Text))
	}
}

// insertTextAtCursor collapses newlines/control characters and inserts sanitized text at *cursor.
func insertTextAtCursor(text *string, cursor *int, raw string) bool {
	if raw == "" {
		return false
	}
	return insertSanitizedAtCursor(text, cursor, sanitizeSingleLine(singleLineReplacer.Replace(raw)))
}

func insertSanitizedAtCursor(text *string, cursor *int, san string) bool {
	if san == "" {
		return false
	}
	runes := []rune(*text)
	pos := min(max(*cursor, 0), len(runes))
	ins := []rune(san)
	*text = string(slices.Insert(runes, pos, ins...))
	*cursor = pos + len(ins)
	return true
}

// sliceTextWindow slices text into a horizontal window keeping rune index cursor visible
// within maxWidth terminal columns, and returns the visible string alongside the cursor's
// 0-based display-column offset within visible.
func sliceTextWindow(text string, cursor, maxWidth int) (string, int) {
	runes := []rune(text)
	cursor = min(max(cursor, 0), len(runes))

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

func insertNewlineAtCursor(text *string, cursor *int) {
	runes := []rune(*text)
	pos := min(max(*cursor, 0), len(runes))
	*text = string(slices.Insert(runes, pos, '\n'))
	*cursor = pos + 1
}

// insertMultilineTextAtCursor inserts pasted text into a multi-line buffer,
// normalizing CRLF/CR to LF, stripping ANSI escapes and control characters,
// and expanding tabs to 4 spaces.
func insertMultilineTextAtCursor(text *string, cursor *int, raw string) bool {
	if raw == "" {
		return false
	}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	stripped := ansi.Strip(normalized)
	var sb strings.Builder
	sb.Grow(len(stripped))
	for _, r := range stripped {
		switch {
		case r == '\n':
			sb.WriteByte('\n')
		case r == '\t':
			sb.WriteString("    ")
		case r == '\uFEFF' || r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		default:
			sb.WriteRune(r)
		}
	}
	return insertSanitizedAtCursor(text, cursor, sb.String())
}

// moveCursorVertical moves a rune cursor up (delta < 0) or down (delta > 0)
// across '\n'-delimited logical lines while preserving column offset when possible.
func moveCursorVertical(text string, cursor, delta int) int {
	runes := []rune(text)
	pos := min(max(cursor, 0), len(runes))
	if delta == 0 {
		return pos
	}
	type lineSpan struct {
		start  int
		length int
	}
	spans := make([]lineSpan, 0, 4)
	lineStart := 0
	for i, r := range runes {
		if r == '\n' {
			spans = append(spans, lineSpan{start: lineStart, length: i - lineStart})
			lineStart = i + 1
		}
	}
	spans = append(spans, lineSpan{start: lineStart, length: len(runes) - lineStart})

	curLine := len(spans) - 1
	curCol := 0
	for i, sp := range spans {
		if pos >= sp.start && pos <= sp.start+sp.length {
			curLine = i
			curCol = pos - sp.start
			break
		}
	}
	targetLine := min(max(curLine+delta, 0), len(spans)-1)
	if targetLine == curLine {
		return pos
	}
	target := spans[targetLine]
	return target.start + min(curCol, target.length)
}

// wrapTextWithCursor soft-wraps text into lines up to width display columns (preserving
// explicit newlines) and returns the visible slice of up to maxLines keeping the cursor
// visible, along with 0-based (curRow, curCol) within the returned lines.
func wrapTextWithCursor(text string, cursor, width, maxLines int) (lines []string, curRow, curCol int) {
	width = max(4, width)
	maxLines = max(1, maxLines)
	runes := []rune(text)
	pos := min(max(cursor, 0), len(runes))

	allLines := make([]string, 0, 4)
	var lineBuf []rune
	lineW := 0
	absRow, absCol := 0, 0

	for i := 0; i <= len(runes); i++ {
		if i == len(runes) {
			if i == pos {
				absRow = len(allLines)
				absCol = lineW
			}
			allLines = append(allLines, string(lineBuf))
			break
		}
		r := runes[i]
		if r == '\n' {
			if i == pos {
				absRow = len(allLines)
				absCol = lineW
			}
			allLines = append(allLines, string(lineBuf))
			lineBuf = lineBuf[:0]
			lineW = 0
			continue
		}
		if r == '\r' || r < ' ' || r == 0x7f {
			if i == pos {
				absRow = len(allLines)
				absCol = lineW
			}
			continue
		}
		rw := ansi.StringWidth(string(r))
		if lineW > 0 && lineW+rw > width {
			allLines = append(allLines, string(lineBuf))
			lineBuf = lineBuf[:0]
			lineW = 0
		}
		if i == pos {
			absRow = len(allLines)
			absCol = lineW
		}
		lineBuf = append(lineBuf, r)
		lineW += rw
	}

	startRow := 0
	if absRow >= maxLines {
		startRow = absRow - maxLines + 1
	}
	endRow := min(len(allLines), startRow+maxLines)
	visible := allLines[startRow:endRow]
	return visible, absRow - startRow, min(absCol, width)
}

func newBarCursor(x, y int) *tea.Cursor {
	cur := tea.NewCursor(max(0, x), max(0, y))
	cur.Shape = tea.CursorBar
	cur.Blink = true
	return cur
}
