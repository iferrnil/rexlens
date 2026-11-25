package tui

import (
	"image/color"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"

	"github.com/lang/rexeditor/internal/snapshot"
)

type syntaxHighlighter struct {
	lexerCache map[string]chroma.Lexer
	darkStyle  *chroma.Style
	lightStyle *chroma.Style
}

func newSyntaxHighlighter() *syntaxHighlighter {
	dark := styles.Get("tokyonight-night")
	if dark == nil {
		dark = styles.Get("monokai")
	}
	light := styles.Get("github")
	if light == nil {
		light = styles.Fallback
	}
	return &syntaxHighlighter{
		lexerCache: map[string]chroma.Lexer{},
		darkStyle:  dark,
		lightStyle: light,
	}
}

func (h *syntaxHighlighter) lexerFor(path string) chroma.Lexer {
	ext := strings.ToLower(filepath.Ext(path))
	key := ext
	if key == "" {
		key = filepath.Base(path)
	}
	if lex, ok := h.lexerCache[key]; ok {
		return lex
	}

	lex := lexers.Match(path)
	if lex == nil {
		lex = lexers.Fallback
	}
	lex = chroma.Coalesce(lex)
	h.lexerCache[key] = lex
	return lex
}

// renderCodeLine renders a diff line with Chroma syntax foreground colors and optional
// diff line / word-level diff background colors, preserving Rex translucency on context lines.
func (h *syntaxHighlighter) renderCodeLine(
	path string,
	line snapshot.DiffLine,
	theme Theme,
	lineBg color.Color,
	wordBg color.Color,
) string {
	// If word-level spans exist on add/del lines, render each span with syntax fg + appropriate bg.
	if len(line.Spans) > 0 && (line.Kind == snapshot.LineAdd || line.Kind == snapshot.LineDel) {
		var sb strings.Builder
		for _, sp := range line.Spans {
			bg := lineBg
			if sp.Changed && wordBg != nil {
				bg = wordBg
			}
			sb.WriteString(h.renderSegment(path, sp.Text, theme, bg))
		}
		return sb.String()
	}

	return h.renderSegment(path, line.Text, theme, lineBg)
}

func (h *syntaxHighlighter) renderSegment(
	path string,
	text string,
	theme Theme,
	bg color.Color,
) string {
	if text == "" {
		return ""
	}

	// Expand tabs to 4 spaces for deterministic column widths in TUI.
	text = strings.ReplaceAll(text, "\t", "    ")

	lex := h.lexerFor(path)
	st := h.darkStyle
	if !theme.IsDark {
		st = h.lightStyle
	}

	it, err := lex.Tokenise(nil, text)
	if err != nil {
		s := lipgloss.NewStyle().Foreground(theme.TextPrimary)
		if bg != nil {
			s = s.Background(bg)
		}
		return s.Render(text)
	}

	var sb strings.Builder
	for tok := it(); tok != chroma.EOF; tok = it() {
		val := strings.TrimRight(tok.Value, "\r\n")
		if val == "" {
			continue
		}
		entry := st.Get(tok.Type)
		s := lipgloss.NewStyle()
		if entry.Colour.IsSet() {
			s = s.Foreground(lipgloss.Color(entry.Colour.String()))
		} else {
			s = s.Foreground(theme.TextPrimary)
		}
		if entry.Bold == chroma.Yes {
			s = s.Bold(true)
		}
		if entry.Italic == chroma.Yes {
			s = s.Italic(true)
		}
		if bg != nil {
			s = s.Background(bg)
		}
		sb.WriteString(s.Render(val))
	}

	return sb.String()
}
