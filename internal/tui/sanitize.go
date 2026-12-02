package tui

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// sanitizeSingleLine strips ANSI/OSC/CSI escape sequences, expands tabs to 4 spaces,
// folds CR/LF line breaks into single spaces (so multi-line bodies never glue words
// together), and drops remaining C0/C1/DEL control characters for safe single-line display.
func sanitizeSingleLine(s string) string {
	if s == "" {
		return ""
	}
	stripped := ansi.Strip(strings.ReplaceAll(s, "\r\n", "\n"))
	var sb strings.Builder
	sb.Grow(len(stripped))
	for _, r := range stripped {
		switch {
		case r == '\t':
			sb.WriteString("    ")
		case r == '\n' || r == '\r':
			sb.WriteByte(' ')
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
		case !unicode.IsPrint(r):
			continue
		default:
			sb.WriteRune(r)
		}
	}
	return sb.String()
}
