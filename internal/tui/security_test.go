package tui

import (
	"strings"
	"testing"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func TestPasteAndTerminalSanitization(t *testing.T) {
	t.Parallel()

	// Nested bracketed-paste end marker + C1 CSI (\x9b) + raw OSC + CR must all be stripped.
	evil := "line1\x1b[20\x1b[201~1~\r\nline2\x9b31m\x1b]52;c;AAAA\x07\x03rm -rf /\r"
	gotPaste := sanitizePastePayload(evil)
	if strings.Contains(gotPaste, "\x1b") || strings.Contains(gotPaste, "\x9b") || strings.Contains(gotPaste, "\x03") || strings.Contains(gotPaste, "\r") || strings.Contains(gotPaste, "[201~") {
		t.Fatalf("unsafe control characters leaked into sanitized paste: %q", gotPaste)
	}

	wrapped := formatBracketedPaste(evil)
	if !strings.HasPrefix(wrapped, bracketedPasteStart) || !strings.HasSuffix(wrapped, bracketedPasteEnd) {
		t.Fatalf("expected bracketed paste wrapper, got %q", wrapped)
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(wrapped, bracketedPasteStart), bracketedPasteEnd)
	if strings.Contains(inner, "\x1b") {
		t.Fatalf("inner bracketed paste payload still contains ESC: %q", inner)
	}

	// sanitizeSingleLine expands tabs and strips ESC/CR/LF/C1.
	single := sanitizeSingleLine("a\tb\x1b]8;;https://evil\x07c\r\nd\x9b\u009b")
	if strings.Contains(single, "\x9b") || strings.ContainsAny(single, "\x1b\r\n\x07\u009b") || !strings.Contains(single, "a    b") {
		t.Fatalf("unexpected sanitizeSingleLine output: %q", single)
	}

	// comments.SafeCodeFence scales longer than embedded backticks.
	if fence := comments.SafeCodeFence("```go\ncode\n```"); fence != "````" {
		t.Fatalf("expected 4-backtick fence, got %q", fence)
	}
}

func TestParseEditorCommandQuotesAndTerminatorArgs(t *testing.T) {
	t.Parallel()

	bin, args := parseEditorCommand(`"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code" --reuse-window`, "/repo/+!pwn.go", 12)
	if bin != "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code" {
		t.Fatalf("expected quoted binary with spaces preserved, got %q", bin)
	}
	if len(args) < 4 || args[0] != "--reuse-window" || args[1] != "--wait" || args[2] != "--goto" {
		t.Fatalf("unexpected code args: %#v", args)
	}

	vbin, vargs := parseEditorCommand("nvim", "/repo/+!touch", 7)
	if vbin != "nvim" || len(vargs) != 3 || vargs[0] != "+7" || vargs[1] != "--" || vargs[2] != "/repo/+!touch" {
		t.Fatalf("expected '--' option terminator for nvim, got %#v", vargs)
	}
}

func TestHighlightUnicodeSearchDoesNotPanic(t *testing.T) {
	t.Parallel()

	hl := newSyntaxHighlighter()
	theme := newThemeWithConfig(true, ThemeConfig{})

	// U+212A (KELVIN SIGN K, 3 bytes -> "k" 1 byte) & U+0130 (İ, 2 bytes -> "i\u0307" 3 bytes)
	for _, sample := range []string{"KKK foo İİİ bar", "İKkİ test", "中文K测试"} {
		out := hl.renderCodeLine("test.go", snapshot.DiffLine{
			Kind: snapshot.LineContext,
			Text: sample,
		}, theme, nil, nil, "k")
		if out == "" {
			t.Fatalf("expected rendered output for %q", sample)
		}
	}
}
