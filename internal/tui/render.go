package tui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexeditor/internal/comments"
	"github.com/lang/rexeditor/internal/snapshot"
)

func (m Model) openCommentCount() int {
	count := 0
	for _, c := range m.comments {
		if c.Status == comments.StatusOpen {
			count++
		}
	}
	return count
}

func (m Model) fileOpenCommentCount(path string) int {
	if m.openCommentsByFile != nil {
		return m.openCommentsByFile[path]
	}
	count := 0
	for _, c := range m.comments {
		if c.Path == path && c.Status == comments.StatusOpen {
			count++
		}
	}
	return count
}

func (m Model) commentsForLine(path string, line snapshot.DiffLine) []comments.Comment {
	if m.isReadOnlyScope() {
		return []comments.Comment{}
	}
	source := m.comments
	if m.commentsByFile != nil {
		source = m.commentsByFile[path]
	}
	out := []comments.Comment{}
	for _, c := range source {
		if c.Path != path {
			continue
		}
		matchOld := c.Side == comments.SideOld && line.OldLine > 0 && line.OldLine == c.StartLine
		matchNew := c.Side == comments.SideNew && line.NewLine > 0 && line.NewLine == c.StartLine
		if matchOld || matchNew {
			out = append(out, c)
		}
	}
	return out
}

func (m *Model) appendSplitComments(path string, leftLine, rightLine *snapshot.DiffLine, width, hunkIdx int) {
	seen := map[string]bool{}
	appendFor := func(l *snapshot.DiffLine) {
		if l == nil {
			return
		}
		for _, c := range m.commentsForLine(path, *l) {
			if seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			m.rows = append(m.rows, renderedRow{
				text:      m.renderInlineComment(c, width),
				isComment: true,
				commentID: c.ID,
				hunkIdx:   hunkIdx,
			})
		}
	}
	appendFor(leftLine)
	if rightLine != leftLine {
		appendFor(rightLine)
	}
}

type lazyRowKind uint8

const (
	lazyRowNone lazyRowKind = iota
	lazyRowUnchanged
	lazyRowUnified
	lazyRowSplit
)

type lazyRowSpec struct {
	kind      lazyRowKind
	path      string
	line      *snapshot.DiffLine
	rightLine *snapshot.DiffLine
	width     int
	lineNum   int
	chunkIdx  int
}

func isGeneratedOrLockfile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "go.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
		"cargo.lock", "poetry.lock", "gemfile.lock", "composer.lock":
		return true
	}
	return strings.HasSuffix(base, ".pb.go") ||
		strings.HasSuffix(base, ".min.js") ||
		strings.HasSuffix(base, ".min.css")
}

func (m Model) renderRowText(row renderedRow, selected bool) string {
	if row.lazy == nil {
		return row.text
	}
	if !selected && row.text != "" {
		return row.text
	}
	spec := row.lazy
	switch spec.kind {
	case lazyRowUnchanged:
		if spec.line == nil {
			return ""
		}
		codeW := max(8, spec.width-8)
		gutterStyle := lipgloss.NewStyle().Foreground(m.theme.LineNumFg)
		var lineBg color.Color
		if selected {
			lineBg = m.theme.VisualBg
			gutterStyle = lipgloss.NewStyle().
				Foreground(m.theme.Accent).
				Bold(true).
				Background(lineBg)
		}
		gText := "      │ "
		if spec.chunkIdx == 0 {
			gText = fmt.Sprintf(" %4d │ ", spec.lineNum)
		}
		rendered := m.hl.renderCodeLine(spec.path, *spec.line, m.theme, lineBg, nil, m.searchQuery)
		chunks := m.formatCodeColumns(rendered, codeW, lineBg)
		ci := min(spec.chunkIdx, len(chunks)-1)
		return gutterStyle.Render(gText) + chunks[ci]
	case lazyRowUnified:
		if spec.line == nil {
			return ""
		}
		st := m.computeUnifiedStyle(*spec.line, spec.width, selected)
		renderedCode := m.hl.renderCodeLine(spec.path, *spec.line, m.theme, st.lineBg, st.wordBg, m.searchQuery)
		chunks := m.formatCodeColumns(renderedCode, st.codeW, st.lineBg)
		ci := min(spec.chunkIdx, len(chunks)-1)
		return m.renderUnifiedChunk(st, chunks[ci], spec.chunkIdx == 0)
	case lazyRowSplit:
		sep := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render(" │ ")
		colW := max(10, (spec.width-3)/2)
		leftSel := selected && m.splitSelectLeft
		rightSel := selected && !m.splitSelectLeft
		return m.renderSplitCell(spec.path, spec.line, colW, true, leftSel) + sep + m.renderSplitCell(spec.path, spec.rightLine, colW, false, rightSel)
	default:
		return row.text
	}
}

func (m Model) renderCachedRowText(rowIdx int, row renderedRow, selected bool) string {
	if m.rowCache == nil {
		return m.renderRowText(row, selected)
	}
	sig := rowRenderSig{
		rowsGen:         m.rowsGen,
		width:           m.width,
		hScroll:         m.hScroll,
		searchQuery:     m.searchQuery,
		splitSelectLeft: m.splitSelectLeft,
		isDark:          m.theme.IsDark,
		diffTheme:       m.theme.DiffThemeName,
	}
	if m.rowCache.sig != sig {
		m.rowCache.sig = sig
		clear(m.rowCache.entries)
	}
	key := rowCacheKey{rowIdx: rowIdx, selected: selected}
	if cached, ok := m.rowCache.entries[key]; ok {
		return cached
	}
	rendered := m.renderRowText(row, selected)
	if len(m.rowCache.entries) >= 512 {
		clear(m.rowCache.entries)
	}
	m.rowCache.entries[key] = rendered
	return rendered
}

func (m *Model) rebuildDiffRows() {
	m.rows = []renderedRow{}
	m.rowsGen++
	if m.rowCache != nil {
		clear(m.rowCache.entries)
	}
	defer func() {
		if strings.TrimSpace(m.searchQuery) != "" {
			m.computeSearchMatches()
			if m.searchMatchIdx >= len(m.searchMatches) {
				m.searchMatchIdx = max(0, len(m.searchMatches)-1)
			}
		} else {
			m.searchMatches = nil
			m.searchMatchIdx = 0
		}
	}()
	pad := 5
	if m.isCompact() {
		pad = 1
	}
	innerWidth := max(16, m.diffWidth()-pad)

	// Changed file: render full unified/split diff.
	if m.selectedIdx >= 0 && m.selectedIdx < len(m.summary.Files) {
		file := m.summary.Files[m.selectedIdx]
		if file.Binary {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  Binary file changed (preview skipped)")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}
		if file.Truncated {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  File exceeds display limit (>2MB or >50k lines)")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}
		if isGeneratedOrLockfile(file.Path) && !m.expandedGenerated[file.Path] &&
			(file.Additions+file.Deletions > 80 || len(file.Hunks) > 5) {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(
				fmt.Sprintf("  Generated/lockfile diff collapsed (+%d -%d across %d hunk(s)) — press Enter to expand", file.Additions, file.Deletions, len(file.Hunks)),
			)
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}

		useSplit := m.splitMode && innerWidth >= 84

		// Full-file diff mode: show the entire file from line 1 to EOF with inline +/- & word highlights.
		if m.fullContext && file.Status != "D" && len(file.Hunks) > 0 {
			fullLines, isBin, isTrunc, _, ready := m.resolveFilePreview(file.Path)
			if ready && !isBin && !isTrunc {
				stitched := stitchFullFileDiff(file, fullLines)
				if len(stitched) > 0 {
					if useSplit {
						m.appendStitchedSplit(file.Path, stitched, innerWidth)
					} else {
						m.appendStitchedUnified(file.Path, stitched, innerWidth)
					}
					return
				}
			}
		}

		for idx, hunk := range file.Hunks {
			if idx > 0 {
				m.rows = append(m.rows, renderedRow{text: "", hunkIdx: -1})
			}
			header := lipgloss.NewStyle().
				Foreground(m.theme.HunkHeader).
				Bold(true).
				Render(ansi.Truncate(sanitizeSingleLine(hunk.Header), innerWidth, "…"))
			m.rows = append(m.rows, renderedRow{text: header, isHunk: true, hunkIdx: idx})

			if useSplit {
				m.appendSplitHunk(file.Path, idx, hunk, innerWidth)
			} else {
				m.appendUnifiedHunk(file.Path, idx, hunk, innerWidth)
			}
		}
		return
	}

	// Unchanged file selected in full-repo tree: render Chroma syntax-highlighted read-only preview.
	if m.selectedPath != "" {
		lines, isBin, isTrunc, err, ready := m.resolveFilePreview(m.selectedPath)
		if !ready {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  Loading preview...")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}
		if err != nil {
			msg := lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render("  Cannot read file: " + sanitizeSingleLine(err.Error()))
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}
		if isBin {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  Binary file (preview skipped)")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}
		if isTrunc {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  File exceeds preview limit (>2MB or >50k lines)")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}

		codeW := max(8, innerWidth-8)
		gutterStyle := lipgloss.NewStyle().Foreground(m.theme.LineNumFg)
		blankGutter := gutterStyle.Render("      │ ")
		for i, text := range lines {
			lineObj := snapshot.DiffLine{
				Kind:    snapshot.LineContext,
				OldLine: i + 1,
				NewLine: i + 1,
				Text:    text,
			}
			if !m.wrapLines {
				lineCopy := lineObj
				m.rows = append(m.rows, renderedRow{
					lazy: &lazyRowSpec{
						kind:    lazyRowUnchanged,
						path:    m.selectedPath,
						line:    &lineCopy,
						width:   innerWidth,
						lineNum: i + 1,
					},
					hunkIdx: -1,
					line:    &lineCopy,
				})
			} else {
				lineCopy := lineObj
				rendered := m.hl.renderCodeLine(m.selectedPath, lineObj, m.theme, nil, nil, m.searchQuery)
				chunks := m.formatCodeColumns(rendered, codeW, nil)
				for ci, chunk := range chunks {
					g := blankGutter
					if ci == 0 {
						g = gutterStyle.Render(fmt.Sprintf(" %4d │ ", i+1))
					}
					m.rows = append(m.rows, renderedRow{
						text: g + chunk,
						lazy: &lazyRowSpec{
							kind:     lazyRowUnchanged,
							path:     m.selectedPath,
							line:     &lineCopy,
							width:    innerWidth,
							lineNum:  i + 1,
							chunkIdx: ci,
						},
						hunkIdx: -1,
						line:    &lineCopy,
					})
				}
			}
			for _, c := range m.commentsForLine(m.selectedPath, lineObj) {
				m.rows = append(m.rows, renderedRow{
					text:      m.renderInlineComment(c, innerWidth),
					isComment: true,
					commentID: c.ID,
					hunkIdx:   -1,
				})
			}
		}
	}
}

func (m Model) formatCodeColumns(renderedCode string, codeW int, lineBg color.Color) []string {
	padLine := func(s string) string {
		if lineBg == nil {
			return s
		}
		vis := ansi.StringWidth(s)
		if vis < codeW {
			return s + lipgloss.NewStyle().Background(lineBg).Render(strings.Repeat(" ", codeW-vis))
		}
		return s
	}

	if m.wrapLines {
		wrapped := ansi.Hardwrap(renderedCode, codeW, false)
		parts := strings.Split(wrapped, "\n")
		for i := range parts {
			parts[i] = padLine(parts[i])
		}
		return parts
	}

	visible := renderedCode
	if m.hScroll > 0 {
		visible = ansi.Cut(renderedCode, m.hScroll, m.hScroll+codeW)
	}
	if ansi.StringWidth(visible) > codeW {
		visible = ansi.Truncate(visible, codeW, "…")
	}
	return []string{padLine(visible)}
}

type unifiedLineStyle struct {
	gutterW     int
	codeW       int
	numStr      string
	marker      string
	lineBg      color.Color
	wordBg      color.Color
	gutterStyle lipgloss.Style
	markStyle   lipgloss.Style
}

func (m Model) computeUnifiedStyle(line snapshot.DiffLine, width int, selected bool) unifiedLineStyle {
	const gutterW = 6
	codeW := max(8, width-gutterW-2)

	numStr := "    "
	if line.Kind != snapshot.LineDel && line.NewLine > 0 {
		numStr = fmt.Sprintf("%4d", line.NewLine)
	}

	var marker string
	var markerColor color.Color
	var gutterFg color.Color
	var gutterBg color.Color
	var lineBg color.Color
	var wordBg color.Color

	switch line.Kind {
	case snapshot.LineAdd:
		marker = "+"
		markerColor = m.theme.AddSignFg
		gutterFg = m.theme.AddGutterFg
		gutterBg = m.theme.AddGutterBg
		lineBg = m.theme.AddLineBg
		wordBg = m.theme.AddWordBg
	case snapshot.LineDel:
		marker = "-"
		markerColor = m.theme.DelSignFg
		gutterFg = m.theme.DelGutterFg
		gutterBg = m.theme.DelGutterBg
		lineBg = m.theme.DelLineBg
		wordBg = m.theme.DelWordBg
	default:
		marker = " "
		markerColor = m.theme.LineNumFg
		gutterFg = m.theme.LineNumFg
	}

	if selected {
		gutterFg = m.theme.Accent
		gutterBg = m.theme.VisualBg
		lineBg = m.theme.VisualBg
		wordBg = nil
	} else {
		if gutterBg == nil {
			gutterBg = lineBg
		}
		if gutterFg == nil {
			gutterFg = m.theme.LineNumFg
		}
	}

	gutterStyle := lipgloss.NewStyle().Foreground(gutterFg).Bold(selected)
	markStyle := lipgloss.NewStyle().Foreground(markerColor).Bold(line.Kind != snapshot.LineContext || selected)
	if gutterBg != nil {
		gutterStyle = gutterStyle.Background(gutterBg)
		markStyle = markStyle.Background(gutterBg)
	}

	return unifiedLineStyle{
		gutterW:     gutterW,
		codeW:       codeW,
		numStr:      numStr,
		marker:      marker,
		lineBg:      lineBg,
		wordBg:      wordBg,
		gutterStyle: gutterStyle,
		markStyle:   markStyle,
	}
}

func (m Model) renderUnifiedChunk(st unifiedLineStyle, chunk string, firstChunk bool) string {
	g := st.gutterStyle.Render(strings.Repeat(" ", st.gutterW))
	mk := st.markStyle.Render("  ")
	if firstChunk {
		g = st.gutterStyle.Render(" " + st.numStr + " ")
		mk = st.markStyle.Render(st.marker + " ")
	}
	return g + mk + chunk
}

func (m *Model) appendUnifiedRow(path string, line snapshot.DiffLine, hunkIdx int, isFirstInHunk bool, width int) {
	lineCopy := line
	if !m.wrapLines {
		m.rows = append(m.rows, renderedRow{
			lazy: &lazyRowSpec{
				kind:  lazyRowUnified,
				path:  path,
				line:  &lineCopy,
				width: width,
			},
			isHunk:  isFirstInHunk,
			hunkIdx: hunkIdx,
			line:    &lineCopy,
		})
	} else {
		st := m.computeUnifiedStyle(line, width, false)
		renderedCode := m.hl.renderCodeLine(path, line, m.theme, st.lineBg, st.wordBg, m.searchQuery)
		chunks := m.formatCodeColumns(renderedCode, st.codeW, st.lineBg)
		for ci, chunk := range chunks {
			m.rows = append(m.rows, renderedRow{
				text: m.renderUnifiedChunk(st, chunk, ci == 0),
				lazy: &lazyRowSpec{
					kind:     lazyRowUnified,
					path:     path,
					line:     &lineCopy,
					width:    width,
					chunkIdx: ci,
				},
				isHunk:  ci == 0 && isFirstInHunk,
				hunkIdx: hunkIdx,
				line:    &lineCopy,
			})
		}
	}

	for _, c := range m.commentsForLine(path, line) {
		m.rows = append(m.rows, renderedRow{
			text:      m.renderInlineComment(c, width),
			isComment: true,
			commentID: c.ID,
			hunkIdx:   hunkIdx,
		})
	}
}

func (m *Model) appendStitchedUnified(path string, stitched []stitchedLine, width int) {
	for i := range stitched {
		st := stitched[i]
		m.appendUnifiedRow(path, st.line, st.hunkIdx, st.isFirstInHnk, width)
	}
}

type splitInputLine struct {
	line         snapshot.DiffLine
	hunkIdx      int
	isFirstInHnk bool
}

func (m *Model) appendStitchedSplit(path string, stitched []stitchedLine, width int) {
	items := make([]splitInputLine, len(stitched))
	for i := range stitched {
		items[i] = splitInputLine{
			line:         stitched[i].line,
			hunkIdx:      stitched[i].hunkIdx,
			isFirstInHnk: stitched[i].isFirstInHnk,
		}
	}
	m.appendSplitLines(path, items, width)
}

func (m *Model) appendSplitHunk(path string, hunkIdx int, hunk snapshot.Hunk, width int) {
	items := make([]splitInputLine, len(hunk.Lines))
	for i := range hunk.Lines {
		items[i] = splitInputLine{
			line:    hunk.Lines[i],
			hunkIdx: hunkIdx,
		}
	}
	m.appendSplitLines(path, items, width)
}

func (m *Model) appendSplitLines(path string, items []splitInputLine, width int) {
	for i := 0; i < len(items); {
		if items[i].line.Kind == snapshot.LineContext {
			lineCopy := items[i].line
			hunkIdx := items[i].hunkIdx
			m.rows = append(m.rows, renderedRow{
				lazy: &lazyRowSpec{
					kind:      lazyRowSplit,
					path:      path,
					line:      &lineCopy,
					rightLine: &lineCopy,
					width:     width,
				},
				hunkIdx: hunkIdx,
				line:    &lineCopy,
			})
			m.appendSplitComments(path, &lineCopy, &lineCopy, width, hunkIdx)
			i++
			continue
		}

		delStart := i
		for i < len(items) && items[i].line.Kind == snapshot.LineDel {
			i++
		}
		delEnd := i

		addStart := i
		for i < len(items) && items[i].line.Kind == snapshot.LineAdd {
			i++
		}
		addEnd := i

		rows := max(delEnd-delStart, addEnd-addStart)
		for k := range rows {
			var leftLine *snapshot.DiffLine
			var rightLine *snapshot.DiffLine
			var primary *snapshot.DiffLine
			hunkIdx := -1
			isFirst := false

			if delStart+k < delEnd {
				lc := items[delStart+k].line
				leftLine = &lc
				primary = leftLine
				hunkIdx = items[delStart+k].hunkIdx
				isFirst = isFirst || items[delStart+k].isFirstInHnk
			}
			if addStart+k < addEnd {
				rc := items[addStart+k].line
				rightLine = &rc
				primary = rightLine
				if hunkIdx < 0 {
					hunkIdx = items[addStart+k].hunkIdx
				}
				isFirst = isFirst || items[addStart+k].isFirstInHnk
			}
			m.rows = append(m.rows, renderedRow{
				lazy: &lazyRowSpec{
					kind:      lazyRowSplit,
					path:      path,
					line:      leftLine,
					rightLine: rightLine,
					width:     width,
				},
				isHunk:  isFirst,
				hunkIdx: hunkIdx,
				line:    primary,
			})
			m.appendSplitComments(path, leftLine, rightLine, width, hunkIdx)
		}
	}
}

func (m *Model) appendUnifiedHunk(path string, hunkIdx int, hunk snapshot.Hunk, width int) {
	for i := range hunk.Lines {
		m.appendUnifiedRow(path, hunk.Lines[i], hunkIdx, false, width)
	}
}

func (m *Model) renderSplitCell(path string, line *snapshot.DiffLine, colW int, isLeft bool, selected bool) string {
	if line == nil {
		blank := strings.Repeat(" ", colW)
		if selected && m.theme.VisualBg != nil {
			return lipgloss.NewStyle().Background(m.theme.VisualBg).Render(blank)
		}
		return blank
	}

	num := line.NewLine
	if isLeft {
		num = line.OldLine
	}
	numStr := "    "
	if num > 0 {
		numStr = fmt.Sprintf("%4d", num)
	}

	marker := " "
	markerColor := m.theme.LineNumFg
	gutterFg := m.theme.LineNumFg
	var gutterBg color.Color
	var lineBg color.Color
	var wordBg color.Color
	switch line.Kind {
	case snapshot.LineAdd:
		marker = "+"
		markerColor = m.theme.AddSignFg
		gutterFg = m.theme.AddGutterFg
		gutterBg = m.theme.AddGutterBg
		lineBg = m.theme.AddLineBg
		wordBg = m.theme.AddWordBg
	case snapshot.LineDel:
		marker = "-"
		markerColor = m.theme.DelSignFg
		gutterFg = m.theme.DelGutterFg
		gutterBg = m.theme.DelGutterBg
		lineBg = m.theme.DelLineBg
		wordBg = m.theme.DelWordBg
	}

	if selected {
		gutterFg = m.theme.Accent
		gutterBg = m.theme.VisualBg
		lineBg = m.theme.VisualBg
		wordBg = nil
	} else {
		if gutterBg == nil {
			gutterBg = lineBg
		}
		if gutterFg == nil {
			gutterFg = m.theme.LineNumFg
		}
	}

	codeW := max(4, colW-7)
	gutterStyle := lipgloss.NewStyle().Foreground(gutterFg).Bold(selected)
	markStyle := lipgloss.NewStyle().Foreground(markerColor).Bold(line.Kind != snapshot.LineContext || selected)
	if gutterBg != nil {
		gutterStyle = gutterStyle.Background(gutterBg)
		markStyle = markStyle.Background(gutterBg)
	}

	code := m.hl.renderCodeLine(path, *line, m.theme, lineBg, wordBg, m.searchQuery)
	code = ansi.Truncate(code, codeW, "…")
	vis := ansi.StringWidth(code)
	if vis < codeW {
		padStyle := lipgloss.NewStyle()
		if lineBg != nil {
			padStyle = padStyle.Background(lineBg)
		}
		code += padStyle.Render(strings.Repeat(" ", codeW-vis))
	}

	return gutterStyle.Render(numStr+" ") + markStyle.Render(marker) + code
}

func (m Model) commentKindColor(k comments.Kind) color.Color {
	switch comments.NormalizeKind(k) {
	case comments.KindQuestion:
		return m.theme.HunkHeader
	case comments.KindSuggestion:
		return m.theme.Accent
	case comments.KindNit:
		return m.theme.TextMuted
	default:
		return m.theme.StatusDel
	}
}

func (m Model) renderInlineComment(c comments.Comment, width int) string {
	badgeColor := m.theme.StatusMod
	switch c.Status {
	case comments.StatusSent:
		badgeColor = m.theme.Accent
	case comments.StatusResolved:
		badgeColor = m.theme.StatusAdd
	case comments.StatusStale:
		badgeColor = m.theme.StatusDel
	}

	badge := lipgloss.NewStyle().Foreground(badgeColor).Bold(true).Render("[" + string(c.Status) + "]")
	k := comments.NormalizeKind(c.Kind)
	kindBadge := " " + lipgloss.NewStyle().Foreground(m.commentKindColor(k)).Bold(true).Render("["+string(k)+"]")
	rangeBadge := ""
	if c.EndLine > c.StartLine {
		rangeBadge = lipgloss.NewStyle().Foreground(m.theme.Accent).Render(fmt.Sprintf(" L%d-%d", c.StartLine, c.EndLine))
	}
	body := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(" " + sanitizeSingleLine(c.Body))
	box := lipgloss.NewStyle().
		Background(m.theme.AccentBg).
		Padding(0, 1).
		Render("↳ " + badge + kindBadge + rangeBadge + body)
	return "   " + ansi.Truncate(box, max(10, width-4), "…")
}

// View renders the translucent Bubble Tea v2 view.
func (m Model) View() tea.View {
	if m.width == 0 || m.height == 0 {
		v := tea.NewView("")
		v.AltScreen = true
		v.MouseMode = tea.MouseModeCellMotion
		return v
	}

	header := m.renderHeader()
	body := m.renderBody()
	footer := m.renderFooter()

	out := lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
	v := tea.NewView(out)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	if name := sanitizeSingleLine(filepath.Base(m.repoDir)); name != "" && name != "." && name != "/" {
		v.WindowTitle = "rexeditor · " + name
	} else {
		v.WindowTitle = "rexeditor"
	}
	return v
}

type scopeTabDef struct {
	key   string
	label string
	scope snapshot.Scope
}

func (m Model) visibleScopeTabs() []scopeTabDef {
	tabs := []scopeTabDef{
		{"1", "Changes", snapshot.ScopeUncommitted},
		{"2", "Commits", snapshot.ScopeCommit},
		{"3", "Branch", snapshot.ScopeBranch},
	}
	if len(m.turns) > 0 || m.scope == snapshot.ScopeLastTurn {
		tabs = append(tabs, scopeTabDef{"4", "Turns", snapshot.ScopeLastTurn})
	}
	return tabs
}

func (m Model) scopeTabAtX(x int) (snapshot.Scope, bool) {
	cur := ansi.StringWidth(" rexeditor") + 2
	for _, sc := range m.visibleScopeTabs() {
		w := ansi.StringWidth(fmt.Sprintf(" %s:%s ", sc.key, sc.label))
		if x >= cur && x < cur+w {
			return sc.scope, true
		}
		cur += w + 1
	}
	return "", false
}

func (m Model) renderHeader() string {
	if m.reviewFile != "" {
		title := lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render(" rexeditor · review")
		fileTag := "  " + lipgloss.NewStyle().
			Foreground(m.theme.TextPrimary).
			Bold(true).
			Render(sanitizeSingleLine(m.reviewFile))
		meta := ""
		if openCnt := m.openCommentCount(); openCnt > 0 {
			meta += "  " + lipgloss.NewStyle().
				Foreground(m.theme.StatusMod).
				Bold(true).
				Render(fmt.Sprintf("• %d open", openCnt))
		}
		if m.commentStore != nil && m.commentStore.IsMemory() {
			meta += "  " + lipgloss.NewStyle().
				Foreground(m.theme.TextMuted).
				Render("• in-memory")
		}
		line1 := title + fileTag + meta
		if m.isCompact() {
			return ansi.Truncate(line1, m.width, "…")
		}
		return ansi.Truncate(line1, m.width, "…") + "\n"
	}

	title := lipgloss.NewStyle().
		Foreground(m.theme.Accent).
		Bold(true).
		Render(" rexeditor")

	scopes := m.visibleScopeTabs()

	var tabs []string
	for _, sc := range scopes {
		label := fmt.Sprintf(" %s:%s ", sc.key, sc.label)
		if m.scope == sc.scope {
			tabs = append(tabs, lipgloss.NewStyle().
				Foreground(m.theme.Accent).
				Background(m.theme.AccentBg).
				Bold(true).
				Render(label))
		} else {
			tabs = append(tabs, lipgloss.NewStyle().
				Foreground(m.theme.TextMuted).
				Render(label))
		}
	}

	stats := fmt.Sprintf(
		"%d files  %s %s",
		m.summary.TotalFiles,
		lipgloss.NewStyle().Foreground(m.theme.StatusAdd).Render(fmt.Sprintf("+%d", m.summary.TotalAdditions)),
		lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render(fmt.Sprintf("-%d", m.summary.TotalDeletions)),
	)

	if m.isReadOnlyScope() {
		stats += "  " + lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Render("[read-only]")
	} else {
		if openCnt := m.openCommentCount(); openCnt > 0 {
			stats += "  " + lipgloss.NewStyle().
				Foreground(m.theme.StatusMod).
				Bold(true).
				Render(fmt.Sprintf("• %d open", openCnt))
		}
		if m.canReviewMark() {
			if rev := m.reviewedCount(); rev > 0 {
				stats += "  " + lipgloss.NewStyle().
					Foreground(m.theme.StatusAdd).
					Bold(true).
					Render(fmt.Sprintf("• ✓ %d/%d", rev, len(m.summary.Files)))
			}
		}
	}
	if m.scope == snapshot.ScopeBranch && m.summary.Label != "" {
		stats += "  " + lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Render("• "+sanitizeSingleLine(m.summary.Label))
	}
	if !m.wrapLines && m.hScroll > 0 {
		stats += "  " + lipgloss.NewStyle().
			Foreground(m.theme.HunkHeader).
			Render(fmt.Sprintf("• col +%d", m.hScroll))
	}
	if m.pendingUpdate {
		stats += "  " + lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render("• updated (r)")
	}

	narrowHeader := m.width < 88
	meta := stats
	if !narrowHeader {
		modeLabel := "unified"
		if m.splitMode {
			modeLabel = "split"
		}
		meta = lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("["+modeLabel+"]  ") + stats
	}

	line1 := title + "  " + strings.Join(tabs, " ") + "  " + meta
	if m.isCompact() {
		return ansi.Truncate(line1, m.width, "…")
	}
	return ansi.Truncate(line1, m.width, "…") + "\n"
}

func (m Model) renderBody() string {
	h := m.contentHeight()
	boxH := h + 2
	if m.isCompact() {
		boxH = h
	}
	if m.showHelp {
		return m.renderHelpOverlay(h)
	}
	if m.loading {
		return lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Height(boxH).
			Render("  Loading git diff...")
	}
	if m.loadErr != nil {
		msg := lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render("  Error: "+m.loadErr.Error()) +
			"\n" + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  Hint: run inside a Git repository · press ? for help · q to quit")
		return lipgloss.NewStyle().Height(boxH).Render(msg)
	}
	if m.paletteMode {
		return m.renderPaletteOverlay(h)
	}
	if m.commentsListMode {
		return m.renderCommentsOverlay(h)
	}
	if m.outlineMode {
		return m.renderOutlineOverlay(h)
	}
	if m.grepMode {
		return m.renderGrepOverlay(h)
	}
	if m.reviewFile == "" && len(m.treeRows) == 0 && len(m.summary.Files) == 0 {
		return lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Height(boxH).
			Render("  Working tree clean — no changes in scope " + string(m.scope))
	}

	diffPane := m.renderDiffPane(h)
	if !m.sidebarVisible() {
		return diffPane
	}

	sidebar := m.renderSidebar(h)
	if m.treeSide == TreeRight {
		return lipgloss.JoinHorizontal(lipgloss.Top, diffPane, sidebar)
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, sidebar, diffPane)
}

func (m Model) renderSidebar(h int) string {
	w := m.sidebarWidth()
	innerW := max(10, w-2)

	borderColor := m.theme.BorderInactive
	if m.focused && m.activePane == focusFiles {
		borderColor = m.theme.BorderActive
	}

	lines := make([]string, 0, h)
	if m.scope == snapshot.ScopeBranch && m.summary.Label != "" && h > 2 {
		banner := lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render(" ⎇ " + ansi.Truncate(sanitizeSingleLine(m.summary.Label), max(4, innerW-4), "…"))
		lines = append(lines, banner)
	}
	rowCap := max(1, h-len(lines))
	end := min(len(m.treeRows), m.fileScroll+rowCap)
	for i := m.fileScroll; i < end; i++ {
		r := m.treeRows[i]
		safeLabel := sanitizeSingleLine(r.label)
		safePrefix := sanitizeSingleLine(r.prefix)
		indent := strings.Repeat("  ", r.depth)
		var row string

		if r.isDir {
			arrow := "▾"
			if !r.expanded {
				arrow = "▸"
			}
			if r.groupKind == "commit" {
				hashStr := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(safePrefix)
				subjMax := max(4, innerW-len(indent)-ansi.StringWidth(safePrefix)-5)
				subjColor := m.theme.TextMuted
				if r.expanded {
					subjColor = m.theme.TextPrimary
				}
				subjStr := lipgloss.NewStyle().Foreground(subjColor).Render(ansi.Truncate(safeLabel, subjMax, "…"))
				row = " " + indent + arrow + " " + hashStr + " " + subjStr
			} else if r.groupKind == "turn" {
				turnColor := m.theme.TextMuted
				if r.expanded {
					turnColor = m.theme.Accent
				}
				turnStyle := lipgloss.NewStyle().Foreground(turnColor).Bold(r.expanded)
				row = " " + indent + turnStyle.Render(arrow+" "+ansi.Truncate(safeLabel, max(4, innerW-len(indent)-4), "…"))
			} else {
				dirColor := m.theme.TextMuted
				dot := ""
				if r.hasChanges {
					dirColor = m.theme.TextPrimary
					dot = " " + lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render("•")
				}
				dirStyle := lipgloss.NewStyle().Foreground(dirColor).Bold(true)
				row = " " + indent + dirStyle.Render(arrow+" "+ansi.Truncate(safeLabel+"/", max(4, innerW-len(indent)-6), "…")) + dot
			}
		} else {
			cmtSuffix := ""
			if cnt := m.fileOpenCommentCount(r.path); cnt > 0 {
				cmtSuffix = fmt.Sprintf(" (%d)", cnt)
			}
			if r.hasChanges {
				if m.isFileReviewed(r.path) {
					badge := lipgloss.NewStyle().Foreground(m.theme.StatusAdd).Bold(true).Render("✓")
					text := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(ansi.Truncate(safeLabel+cmtSuffix, max(4, innerW-len(indent)-5), "…"))
					row = " " + indent + badge + " " + text
				} else {
					changedColor := m.theme.StatusDel
					badge := lipgloss.NewStyle().Foreground(changedColor).Bold(true).Render(r.status)
					text := lipgloss.NewStyle().Foreground(changedColor).Render(ansi.Truncate(safeLabel+cmtSuffix, max(4, innerW-len(indent)-5), "…"))
					row = " " + indent + badge + " " + text
				}
			} else {
				text := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(ansi.Truncate(safeLabel+cmtSuffix, max(4, innerW-len(indent)-5), "…"))
				row = " " + indent + "  " + text
			}
		}

		isSelected := (!r.isDir && r.path == m.selectedPath) || (m.activePane == focusFiles && i == m.treeCursor)
		if isSelected {
			vis := ansi.StringWidth(row)
			if vis < innerW {
				row += strings.Repeat(" ", innerW-vis)
			}
			row = lipgloss.NewStyle().
				Background(m.theme.SelectBg).
				Foreground(m.theme.TextPrimary).
				Bold(true).
				Render(row)
		} else {
			row = lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(row)
		}
		lines = append(lines, row)
	}

	for len(lines) < h {
		lines = append(lines, "")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(w - 2).
		Height(h).
		Render(strings.Join(lines, "\n"))
}

func (m Model) renderDiffPane(h int) string {
	w := m.diffWidth()
	borderColor := m.theme.BorderInactive
	if m.focused && (m.activePane == focusDiff || !m.sidebarVisible()) {
		borderColor = m.theme.BorderActive
	}

	lines := make([]string, 0, h)
	start := min(m.diffScroll, len(m.rows))
	end := min(len(m.rows), start+h)
	selLo, selHi := m.selectedRowBounds()
	for i := start; i < end; i++ {
		prefix := " "
		isSelected := m.visualMode && i >= selLo && i <= selHi
		if isSelected && i == m.cursorRow {
			prefix = lipgloss.NewStyle().
				Background(m.theme.Accent).
				Foreground(lipgloss.Color("#111111")).
				Bold(true).
				Render("▸")
		} else if isSelected {
			bar := lipgloss.NewStyle().
				Foreground(m.theme.Accent).
				Bold(true)
			if m.theme.VisualBg != nil {
				bar = bar.Background(m.theme.VisualBg)
			}
			prefix = bar.Render("▌")
		} else if i == m.cursorRow {
			prefix = lipgloss.NewStyle().
				Background(m.theme.Accent).
				Foreground(lipgloss.Color("#111111")).
				Bold(true).
				Render("▸")
		}
		lines = append(lines, prefix+m.renderCachedRowText(i, m.rows[i], isSelected))
	}
	for len(lines) < h {
		lines = append(lines, "")
	}

	if m.isCompact() {
		divider := lipgloss.NewStyle().
			Foreground(borderColor).
			Render(strings.Repeat("─", max(10, m.width)))
		return divider + "\n" + strings.Join(lines, "\n")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(max(10, w-2)).
		Height(h).
		Render(strings.Join(lines, "\n"))
}

func (m Model) renderKindSelector(active comments.Kind, wide bool) string {
	norm := comments.NormalizeKind(active)
	if !wide {
		return lipgloss.NewStyle().
			Foreground(m.commentKindColor(norm)).
			Bold(true).
			Render("[" + string(norm) + "]")
	}

	kinds := []comments.Kind{
		comments.KindIssue,
		comments.KindQuestion,
		comments.KindSuggestion,
		comments.KindNit,
	}
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		if k == norm {
			parts = append(parts, lipgloss.NewStyle().
				Background(m.commentKindColor(k)).
				Foreground(lipgloss.Color("#111111")).
				Bold(true).
				Render(" "+string(k)+" "))
		} else {
			parts = append(parts, lipgloss.NewStyle().
				Foreground(m.theme.TextMuted).
				Render(" "+string(k)+" "))
		}
	}
	return strings.Join(parts, "")
}

func (m Model) renderFooter() string {
	if m.searchMode {
		prompt := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(" Find > ")
		input := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(renderTextWithCursor(m.searchQuery, m.searchCursor))
		hint := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  [Enter search · Esc clear]")
		return ansi.Truncate(prompt+input+hint, m.width, "…")
	}

	if m.filterMode {
		prompt := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(" Filter / ")
		input := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(renderTextWithCursor(m.filterQuery, m.filterCursor))
		hint := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  [Enter apply · Esc clear]")
		return ansi.Truncate(prompt+input+hint, m.width, "…")
	}

	if m.commentMode && (m.commentTarget != nil || m.commentEditID != "" || m.commentGeneral) {
		promptLabel := " Edit "
		if m.commentGeneral {
			promptLabel = " General "
		} else if m.commentEditID == "" && m.commentTarget != nil {
			lineNo := m.commentTarget.NewLine
			if m.commentTarget.Kind == snapshot.LineDel {
				lineNo = m.commentTarget.OldLine
			}
			loc := fmt.Sprintf(":%d", lineNo)
			if m.commentEndLine > lineNo {
				loc = fmt.Sprintf(":%d-%d", lineNo, m.commentEndLine)
			}
			promptLabel = fmt.Sprintf(" Comment %s ", loc)
		}
		k := comments.NormalizeKind(m.commentKind)
		prompt := lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render(promptLabel) +
			m.renderKindSelector(k, m.width >= 92) +
			lipgloss.NewStyle().
				Foreground(m.theme.Accent).
				Bold(true).
				Render(" > ")
		input := lipgloss.NewStyle().
			Foreground(m.theme.TextPrimary).
			Render(renderTextWithCursor(m.commentInput, m.commentCursor))
		hint := lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Render("  [Tab type · Enter save · Esc cancel]")
		return ansi.Truncate(prompt+input+hint, m.width, "…")
	}

	if m.visualMode {
		lo, hi := m.selectedRowBounds()
		sideLabel := ""
		sideHint := ""
		if m.splitMode {
			if m.splitSelectLeft {
				sideLabel = " (old)"
			} else {
				sideLabel = " (new)"
			}
			sideHint = " · h/l side"
		}
		pill := lipgloss.NewStyle().
			Background(m.theme.Accent).
			Foreground(lipgloss.Color("#111111")).
			Bold(true).
			Render(fmt.Sprintf(" VISUAL%s · %d lines ", sideLabel, hi-lo+1))
		hintText := "  s send to agent · c comment · y copy · Y path:line" + sideHint + " · Esc cancel"
		if !m.canComment() {
			hintText = "  s ask agent · y copy · Y path:line" + sideHint + " · Esc cancel"
		}
		hint := lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Render(hintText)
		return ansi.Truncate(" "+pill+hint, m.width, "…")
	}

	if m.statusMsg != "" {
		return ansi.Truncate(
			lipgloss.NewStyle().Foreground(m.theme.StatusMod).Bold(true).Render(" "+m.statusMsg),
			m.width,
			"…",
		)
	}

	fileInfo := ""
	if m.selectedPath != "" {
		fileInfo = fmt.Sprintf(" %s  ", m.selectedPath)
	}
	reviewedBadge := ""
	if m.selectedPath != "" && m.canReviewMark() && m.isFileReviewed(m.selectedPath) {
		reviewedBadge = lipgloss.NewStyle().
			Foreground(m.theme.StatusAdd).
			Bold(true).
			Render("[✓ reviewed]  ")
	}

	var keys string
	switch {
	case m.reviewFile != "":
		keys = "j/k move · o headings · / find · c comment · m send · w wrap · ? help · q quit"
	case m.scope == snapshot.ScopeCommit:
		keys = "read-only · ,/. commit · s split · f context · v→s ask agent · y copy · : cmd · ? help"
	case m.scope == snapshot.ScopeBranch:
		keys = "j/k move · Space ✓ · c comment · m comments · s split · : cmd · ? help"
	case m.scope == snapshot.ScopeLastTurn:
		keys = ",/. turn · s split · f context · v→s ask agent · : cmd · ? help"
	default:
		keys = "j/k move · / find · m comments · Space ✓ · : cmd · ? help · q quit"
	}
	line := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(fileInfo) +
		reviewedBadge +
		lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(keys)
	return ansi.Truncate(line, m.width, "…")
}
