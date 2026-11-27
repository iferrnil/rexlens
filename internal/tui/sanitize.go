package tui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// sanitizeSingleLine strips ANSI/OSC/CSI escape sequences, expands tabs to 4 spaces,
// and drops CR/LF plus C0/C1/DEL control characters for safe single-line TUI display.
func sanitizeSingleLine(s string) string {
	if s == "" {
		return ""
	}
	stripped := ansi.Strip(s)
	var sb strings.Builder
	sb.Grow(len(stripped))
	for _, r := range stripped {
		switch {
		case r == '\t':
			sb.WriteString("    ")
		case r == '\uFEFF' || r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// sanitizePastePayload normalizes CRLF/CR to LF, strips all ANSI/OSC/CSI escape
// sequences, and filters out C0/C1/DEL control characters (preserving '\n' and '\t').
// Because ESC and C1 CSI are completely removed after stripping, multi-pass
// "\x1b[201~" reconstruction bypasses are impossible.
func sanitizePastePayload(s string) string {
	if s == "" {
		return ""
	}
	normalized := strings.ReplaceAll(s, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	stripped := ansi.Strip(normalized)

	var sb strings.Builder
	sb.Grow(len(stripped))
	for _, r := range stripped {
		switch {
		case r == '\n' || r == '\t':
			sb.WriteRune(r)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		case !unicode.IsPrint(r) && r != ' ':
			continue
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// safeCodeFence returns a Markdown backtick fence longer than any contiguous
// backtick sequence present in body (minimum 3).
func safeCodeFence(body string) string {
	longest := 0
	run := 0
	for i := 0; i < len(body); i++ {
		if body[i] == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	n := longest + 1
	if n < 3 {
		n = 3
	}
	return strings.Repeat("`", n)
}
