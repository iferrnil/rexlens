package tui

import (
	"image/color"
	"path/filepath"
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"

	"github.com/lang/rexeditor/internal/snapshot"
)

type rgbaKey struct {
	ok bool
	r  uint32
	g  uint32
	b  uint32
	a  uint32
}

func makeColorKey(c color.Color) rgbaKey {
	if c == nil {
		return rgbaKey{}
	}
	r, g, b, a := c.RGBA()
	return rgbaKey{ok: true, r: r, g: g, b: b, a: a}
}

type chromaStyleKey struct {
	isDark bool
	tok    chroma.TokenType
	bg     rgbaKey
}

type syntaxHighlighter struct {
	lexerCache   map[string]chroma.Lexer
	styleCache   map[chromaStyleKey]lipgloss.Style
	darkStyle    *chroma.Style
	lightStyle   *chroma.Style
	cachedSearch string
	cachedRegex  *regexp.Regexp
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
		styleCache: map[chromaStyleKey]lipgloss.Style{},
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
	if len(h.lexerCache) < 256 {
		h.lexerCache[key] = lex
	}
	return lex
}

func (h *syntaxHighlighter) searchRegexp(query string) *regexp.Regexp {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	if q == h.cachedSearch && h.cachedRegex != nil {
		return h.cachedRegex
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(q))
	if err != nil {
		return nil
	}
	h.cachedSearch = q
	h.cachedRegex = re
	return re
}

type styledBgRange struct {
	start int
	end   int
	bg    color.Color
}

type syntaxTokenSpan struct {
	start int
	end   int
	tok   chroma.TokenType
}

// renderCodeLine renders a diff line with Chroma syntax foreground colors and optional
// diff line / word-level diff background colors, preserving Rex translucency on context lines.
// Tokenizes the full line once so multi-character syntax tokens remain intact across word spans.
func (h *syntaxHighlighter) renderCodeLine(
	path string,
	line snapshot.DiffLine,
	theme Theme,
	lineBg color.Color,
	wordBg color.Color,
	searchQuery string,
) string {
	if len(line.Spans) > 0 && (line.Kind == snapshot.LineAdd || line.Kind == snapshot.LineDel) {
		var fullBuf strings.Builder
		ranges := make([]styledBgRange, 0, len(line.Spans)*2)
		appendSeg := func(raw string, bg color.Color) {
			san := sanitizeSingleLine(raw)
			if san == "" {
				return
			}
			start := fullBuf.Len()
			fullBuf.WriteString(san)
			end := fullBuf.Len()
			if len(ranges) > 0 && makeColorKey(ranges[len(ranges)-1].bg) == makeColorKey(bg) {
				ranges[len(ranges)-1].end = end
				return
			}
			ranges = append(ranges, styledBgRange{start: start, end: end, bg: bg})
		}

		for _, sp := range line.Spans {
			if !sp.Changed || wordBg == nil {
				appendSeg(sp.Text, lineBg)
				continue
			}
			lead, core, trail := splitEdgeWhitespace(sp.Text)
			appendSeg(lead, lineBg)
			appendSeg(core, wordBg)
			appendSeg(trail, lineBg)
		}
		return h.renderTokenizedRanges(path, fullBuf.String(), ranges, theme, searchQuery)
	}

	san := sanitizeSingleLine(line.Text)
	if san == "" {
		return ""
	}
	return h.renderTokenizedRanges(
		path,
		san,
		[]styledBgRange{{start: 0, end: len(san), bg: lineBg}},
		theme,
		searchQuery,
	)
}

func splitEdgeWhitespace(s string) (lead, core, trail string) {
	trimmedLeft := strings.TrimLeft(s, " \t")
	if trimmedLeft == "" {
		return s, "", ""
	}
	lead = s[:len(s)-len(trimmedLeft)]
	core = strings.TrimRight(trimmedLeft, " \t")
	trail = trimmedLeft[len(core):]
	return lead, core, trail
}

func (h *syntaxHighlighter) renderSegment(
	path string,
	text string,
	theme Theme,
	bg color.Color,
	searchQuery string,
) string {
	san := sanitizeSingleLine(text)
	if san == "" {
		return ""
	}
	return h.renderTokenizedRanges(
		path,
		san,
		[]styledBgRange{{start: 0, end: len(san), bg: bg}},
		theme,
		searchQuery,
	)
}

func (h *syntaxHighlighter) renderTokenizedRanges(
	path string,
	text string,
	bgRanges []styledBgRange,
	theme Theme,
	searchQuery string,
) string {
	if text == "" {
		return ""
	}

	tokens := h.tokenizeText(path, text)
	var matches [][]int
	if re := h.searchRegexp(searchQuery); re != nil {
		matches = re.FindAllStringIndex(text, -1)
	}
	var matchStyle lipgloss.Style
	if len(matches) > 0 {
		matchStyle = lipgloss.NewStyle().
			Background(theme.StatusMod).
			Foreground(lipgloss.Color("#111111")).
			Bold(true)
	}

	var out strings.Builder
	bgIdx := 0
	matchIdx := 0
	tokIdx := 0
	pos := 0
	n := len(text)

	for pos < n {
		for bgIdx < len(bgRanges) && bgRanges[bgIdx].end <= pos {
			bgIdx++
		}
		for matchIdx < len(matches) && matches[matchIdx][1] <= pos {
			matchIdx++
		}
		for tokIdx < len(tokens) && tokens[tokIdx].end <= pos {
			tokIdx++
		}

		next := n
		var curBg color.Color
		if bgIdx < len(bgRanges) && bgRanges[bgIdx].start <= pos {
			curBg = bgRanges[bgIdx].bg
			if bgRanges[bgIdx].end < next {
				next = bgRanges[bgIdx].end
			}
		} else if bgIdx < len(bgRanges) && bgRanges[bgIdx].start < next {
			next = bgRanges[bgIdx].start
		}

		inMatch := false
		if matchIdx < len(matches) {
			if matches[matchIdx][0] <= pos {
				inMatch = true
				if matches[matchIdx][1] < next {
					next = matches[matchIdx][1]
				}
			} else if matches[matchIdx][0] < next {
				next = matches[matchIdx][0]
			}
		}

		curTok := chroma.Text
		if tokIdx < len(tokens) {
			if tokens[tokIdx].start <= pos {
				curTok = tokens[tokIdx].tok
				if tokens[tokIdx].end < next {
					next = tokens[tokIdx].end
				}
			} else if tokens[tokIdx].start < next {
				next = tokens[tokIdx].start
			}
		}

		if next <= pos {
			break
		}
		chunk := text[pos:next]
		if inMatch {
			out.WriteString(matchStyle.Render(chunk))
		} else {
			out.WriteString(h.tokenStyle(theme, curTok, curBg).Render(chunk))
		}
		pos = next
	}

	return out.String()
}

func (h *syntaxHighlighter) tokenizeText(path, text string) []syntaxTokenSpan {
	lex := h.lexerFor(path)
	it, err := lex.Tokenise(nil, text)
	if err != nil {
		return []syntaxTokenSpan{{start: 0, end: len(text), tok: chroma.Text}}
	}
	spans := make([]syntaxTokenSpan, 0, 16)
	pos := 0
	for tok := it(); tok != chroma.EOF; tok = it() {
		rawLen := len(tok.Value)
		if rawLen == 0 {
			continue
		}
		end := pos + rawLen
		if end > len(text) {
			end = len(text)
		}
		if end > pos {
			spans = append(spans, syntaxTokenSpan{start: pos, end: end, tok: tok.Type})
		}
		pos = end
	}
	return spans
}

func (h *syntaxHighlighter) tokenStyle(theme Theme, tokType chroma.TokenType, bg color.Color) lipgloss.Style {
	key := chromaStyleKey{
		isDark: theme.IsDark,
		tok:    tokType,
		bg:     makeColorKey(bg),
	}
	if cached, ok := h.styleCache[key]; ok {
		return cached
	}

	st := h.darkStyle
	if !theme.IsDark {
		st = h.lightStyle
	}
	entry := st.Get(tokType)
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
	if len(h.styleCache) < 1024 {
		h.styleCache[key] = s
	}
	return s
}
