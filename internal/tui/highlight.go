package tui

import (
	"encoding/binary"
	"hash/fnv"
	"image/color"
	"path/filepath"
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"

	"github.com/lang/rexlens/internal/snapshot"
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

const (
	maxWholeFileHighlightLines = 4000
	maxWholeFileHighlightBytes = 512 * 1024
)

type fileTokenCache struct {
	path        string
	cacheKey    string
	firstLine   string
	lineCount   int
	contentHash uint64
	lineTokens  [][]syntaxTokenSpan
	lineText    []string
}

type syntaxHighlighter struct {
	lexerCache   map[string]chroma.Lexer
	styleCache   map[chromaStyleKey]lipgloss.Style
	darkStyle    *chroma.Style
	lightStyle   *chroma.Style
	cachedSearch string
	cachedRegex  *regexp.Regexp
	fileTokens   *fileTokenCache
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

func matchShebangLexer(firstLine string) chroma.Lexer {
	trimmed := strings.TrimSpace(firstLine)
	if !strings.HasPrefix(trimmed, "#!") {
		return nil
	}
	if lex := lexers.Analyse(trimmed + "\n"); lex != nil && lex != lexers.Fallback {
		return lex
	}
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "#!"))
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return nil
	}
	interp := strings.ToLower(filepath.Base(fields[0]))
	if interp == "env" {
		for _, f := range fields[1:] {
			if strings.HasPrefix(f, "-") {
				continue
			}
			interp = strings.ToLower(filepath.Base(f))
			break
		}
	}
	var lang string
	switch {
	case strings.HasPrefix(interp, "python"):
		lang = "python"
	case interp == "bash", interp == "sh", interp == "zsh", interp == "ksh", interp == "ash", interp == "dash":
		lang = "bash"
	case interp == "node", interp == "nodejs", interp == "deno", interp == "bun":
		lang = "javascript"
	case interp == "ruby":
		lang = "ruby"
	case interp == "perl":
		lang = "perl"
	case interp == "php":
		lang = "php"
	case interp == "lua":
		lang = "lua"
	case interp == "pwsh", interp == "powershell":
		lang = "powershell"
	default:
		return nil
	}
	return lexers.Get(lang)
}

func specialLangForFilename(path string) (fenceLang, lexerName string, ok bool) {
	baseLower := strings.ToLower(filepath.Base(path))
	switch {
	case baseLower == "dockerfile" || strings.HasPrefix(baseLower, "dockerfile.") || strings.HasSuffix(baseLower, ".dockerfile"):
		return "dockerfile", "docker", true
	case baseLower == "makefile" || baseLower == "gnumakefile" || strings.HasPrefix(baseLower, "makefile.") || strings.HasSuffix(baseLower, ".mk"):
		return "makefile", "makefile", true
	case baseLower == ".env" || strings.HasPrefix(baseLower, ".env."):
		return "dotenv", "dotenv", true
	case baseLower == "jenkinsfile" || strings.HasPrefix(baseLower, "jenkinsfile."):
		return "groovy", "groovy", true
	case baseLower == ".zshrc" || baseLower == ".zprofile" || baseLower == ".zshenv" ||
		baseLower == ".bashrc" || baseLower == ".bash_profile" || baseLower == ".profile":
		return "bash", "bash", true
	case baseLower == "podfile" || baseLower == "fastfile" || baseLower == "gemfile" ||
		baseLower == "rakefile" || baseLower == "vagrantfile" || baseLower == "brewfile":
		return "ruby", "ruby", true
	default:
		return "", "", false
	}
}

func matchLexerByPathOnly(path string) chroma.Lexer {
	if _, lexerName, ok := specialLangForFilename(path); ok {
		if lex := lexers.Get(lexerName); lex != nil {
			return lex
		}
		if lexerName == "dotenv" {
			if lex := lexers.Get("bash"); lex != nil {
				return lex
			}
		}
	}

	return lexers.Match(path)
}

func matchLexerByPath(path, firstLine string) chroma.Lexer {
	if lex := matchLexerByPathOnly(path); lex != nil {
		return lex
	}
	return matchShebangLexer(firstLine)
}

func (h *syntaxHighlighter) lexerFor(path, firstLine string) chroma.Lexer {
	baseKey := "base:" + strings.ToLower(filepath.Base(path))
	if cached, ok := h.lexerCache[baseKey]; ok {
		if cached != nil {
			return cached
		}
	} else {
		lex := matchLexerByPathOnly(path)
		if lex != nil {
			lex = chroma.Coalesce(lex)
		}
		if len(h.lexerCache) >= 512 {
			clear(h.lexerCache)
		}
		h.lexerCache[baseKey] = lex
		if lex != nil {
			return lex
		}
	}

	trimmedFirst := strings.TrimSpace(firstLine)
	if trimmedFirst == "" {
		return chroma.Coalesce(lexers.Fallback)
	}

	key := "shebang:" + strings.ToLower(filepath.Base(path)) + "\x00" + trimmedFirst
	if cached, ok := h.lexerCache[key]; ok {
		return cached
	}
	lex := matchShebangLexer(trimmedFirst)
	if lex == nil {
		lex = lexers.Fallback
	}
	lex = chroma.Coalesce(lex)
	if len(h.lexerCache) >= 512 {
		clear(h.lexerCache)
	}
	h.lexerCache[key] = lex
	return lex
}

func (h *syntaxHighlighter) invalidateFileTokens() {
	if h != nil {
		h.fileTokens = nil
	}
}

func hashLinesContent(lines []string) uint64 {
	hasher := fnv.New64a()
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(lines)))
	_, _ = hasher.Write(lenBuf[:])
	for _, l := range lines {
		_, _ = hasher.Write([]byte(l))
		_, _ = hasher.Write([]byte{'\n'})
	}
	return hasher.Sum64()
}

func (h *syntaxHighlighter) cachedFirstLine(path string) string {
	if h == nil || h.fileTokens == nil || h.fileTokens.path != path {
		return ""
	}
	return h.fileTokens.firstLine
}

func (h *syntaxHighlighter) prepareFileTokensWithKey(path, cacheKey string, rawLines []string) {
	if h == nil || path == "" || len(rawLines) == 0 {
		return
	}
	if cacheKey != "" && h.fileTokens != nil &&
		h.fileTokens.path == path &&
		h.fileTokens.cacheKey == cacheKey &&
		h.fileTokens.lineCount == len(rawLines) {
		return
	}
	firstLine := rawLines[0]
	contentHash := hashLinesContent(rawLines)
	if h.fileTokens != nil &&
		h.fileTokens.path == path &&
		h.fileTokens.lineCount == len(rawLines) &&
		h.fileTokens.contentHash == contentHash {
		h.fileTokens.cacheKey = cacheKey
		return
	}

	cache := &fileTokenCache{
		path:        path,
		cacheKey:    cacheKey,
		firstLine:   firstLine,
		lineCount:   len(rawLines),
		contentHash: contentHash,
	}
	h.fileTokens = cache

	if len(rawLines) > maxWholeFileHighlightLines {
		return
	}

	sanitized := make([]string, len(rawLines))
	totalBytes := 0
	for i, raw := range rawLines {
		s := sanitizeSingleLine(raw)
		sanitized[i] = s
		totalBytes += len(s) + 1
		if totalBytes > maxWholeFileHighlightBytes {
			return
		}
	}

	lex := h.lexerFor(path, firstLine)
	it, err := lex.Tokenise(nil, strings.Join(sanitized, "\n"))
	if err != nil {
		return
	}

	lineTokens := make([][]syntaxTokenSpan, len(sanitized))
	lineNo := 1
	col := 0
	for tok := it(); tok != chroma.EOF; tok = it() {
		val := tok.Value
		start := 0
		for start < len(val) {
			nl := strings.IndexByte(val[start:], '\n')
			if nl < 0 {
				segLen := len(val) - start
				if lineNo <= len(sanitized) {
					maxLen := len(sanitized[lineNo-1])
					end := min(col+segLen, maxLen)
					if end > col {
						lineTokens[lineNo-1] = append(lineTokens[lineNo-1], syntaxTokenSpan{
							start: col,
							end:   end,
							tok:   tok.Type,
						})
					}
					col += segLen
				}
				break
			}
			if nl > 0 && lineNo <= len(sanitized) {
				maxLen := len(sanitized[lineNo-1])
				end := min(col+nl, maxLen)
				if end > col {
					lineTokens[lineNo-1] = append(lineTokens[lineNo-1], syntaxTokenSpan{
						start: col,
						end:   end,
						tok:   tok.Type,
					})
				}
			}
			lineNo++
			col = 0
			start += nl + 1
		}
	}

	cache.lineTokens = lineTokens
	cache.lineText = sanitized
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
		return h.renderTokenizedRanges(path, line.NewLine, fullBuf.String(), ranges, theme, searchQuery)
	}

	san := sanitizeSingleLine(line.Text)
	if san == "" {
		return ""
	}
	return h.renderTokenizedRanges(
		path,
		line.NewLine,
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

func (h *syntaxHighlighter) tokensForLine(path string, lineNo int, text string) []syntaxTokenSpan {
	if lineNo > 0 && h.fileTokens != nil && h.fileTokens.path == path && lineNo <= len(h.fileTokens.lineText) {
		if h.fileTokens.lineText[lineNo-1] == text {
			return h.fileTokens.lineTokens[lineNo-1]
		}
	}
	return h.tokenizeText(path, h.cachedFirstLine(path), text)
}

func (h *syntaxHighlighter) renderTokenizedRanges(
	path string,
	lineNo int,
	text string,
	bgRanges []styledBgRange,
	theme Theme,
	searchQuery string,
) string {
	if text == "" {
		return ""
	}

	tokens := h.tokensForLine(path, lineNo, text)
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

func (h *syntaxHighlighter) tokenizeText(path, firstLine, text string) []syntaxTokenSpan {
	lex := h.lexerFor(path, firstLine)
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
