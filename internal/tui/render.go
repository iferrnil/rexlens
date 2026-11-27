package tui

import (
	"fmt"
	"image/color"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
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

func (m *Model) appendInlineCommentRows(c comments.Comment, width, hunkIdx int) {
	for _, lineText := range m.renderInlineCommentLines(c, width) {
		m.rows = append(m.rows, renderedRow{
			text:      lineText,
			isComment: true,
			commentID: c.ID,
			hunkIdx:   hunkIdx,
		})
	}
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
			m.appendInlineCommentRows(c, width, hunkIdx)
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
		gText := "      │ "
		extraDigits := 0
		if spec.lineNum >= 10000 {
			numStr := fmt.Sprintf("%d", spec.lineNum)
			extraDigits = len(numStr) - 4
		}
		if spec.chunkIdx == 0 {
			gText = fmt.Sprintf(" %4d │ ", spec.lineNum)
		} else if extraDigits > 0 {
			gText = strings.Repeat(" ", 6+extraDigits) + "│ "
		}
		codeW := max(8, spec.width-8-extraDigits)
		gutterStyle := lipgloss.NewStyle().Foreground(m.theme.LineNumFg)
		var lineBg color.Color
		if selected {
			lineBg = m.theme.VisualBg
			gutterStyle = lipgloss.NewStyle().
				Foreground(m.theme.Accent).
				Bold(true).
				Background(lineBg)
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

func normalizeRenderedRowWidth(rendered string, padToW int) string {
	if padToW <= 0 {
		return rendered
	}
	vis := ansi.StringWidth(rendered)
	if vis > padToW {
		rendered = ansi.Truncate(rendered, padToW, "…")
		vis = ansi.StringWidth(rendered)
	}
	if vis < padToW {
		rendered += strings.Repeat(" ", padToW-vis)
	}
	return rendered
}

func (m Model) renderCachedRowText(rowIdx int, row renderedRow, selected bool, padToW int) string {
	if m.rowCache == nil {
		return normalizeRenderedRowWidth(m.renderRowText(row, selected), padToW)
	}
	sig := rowRenderSig{
		rowsGen:         m.rowsGen,
		width:           m.width,
		diffW:           m.diffWidth(),
		compact:         m.isCompact(),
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
	rendered := normalizeRenderedRowWidth(m.renderRowText(row, selected), padToW)
	if len(m.rowCache.entries) >= 512 {
		clear(m.rowCache.entries)
	}
	m.rowCache.entries[key] = rendered
	return rendered
}

func (m Model) diffInnerWidth() int {
	pad := 3
	if m.isCompact() {
		pad = 1
	}
	return max(16, m.diffWidth()-pad)
}

func (m Model) isSplitActive() bool {
	return m.splitMode && m.selectedIdx >= 0 && m.diffInnerWidth() >= 84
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
	innerWidth := m.diffInnerWidth()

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
		if snapshot.IsGeneratedOrLockfile(file.Path) && !m.expandedGenerated[file.Path] &&
			(file.Additions+file.Deletions > 80 || len(file.Hunks) > 5) {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(
				fmt.Sprintf("  Generated/lockfile diff collapsed (+%d -%d across %d hunk(s)) — press Enter to expand", file.Additions, file.Deletions, len(file.Hunks)),
			)
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}

		if len(file.Hunks) == 0 {
			var notice string
			switch {
			case file.Kind == snapshot.KindSubmodule:
				notice = "  Submodule updated (no inline diff)"
			case file.Status == "R" && file.OldPath != "":
				notice = fmt.Sprintf("  Renamed from %s (no content changes)", sanitizeSingleLine(file.OldPath))
			case file.Status == "A":
				notice = "  Empty file added"
			case file.Status == "D":
				notice = "  Empty file deleted"
			default:
				notice = "  File mode or metadata changed (no content changes)"
			}
			m.rows = append(m.rows, renderedRow{
				text:    lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(notice),
				hunkIdx: -1,
			})
			if m.fullContext && file.Status != "D" && file.Kind == snapshot.KindFile {
				if lines, isBin, isTrunc, ready, err := m.resolveFilePreview(file.Path); ready && err == nil && !isBin && !isTrunc && len(lines) > 0 {
					m.rows = append(m.rows, renderedRow{text: "", hunkIdx: -1})
					m.appendPreviewLines(file.Path, lines, innerWidth)
				}
			}
			return
		}

		useSplit := m.isSplitActive()

		// Full-file diff mode: show the entire file from line 1 to EOF with inline +/- & word highlights.
		if m.fullContext && file.Status != "D" && file.Status != "T" && len(file.Hunks) > 0 {
			fullLines, isBin, isTrunc, ready, _ := m.resolveFilePreview(file.Path)
			if ready && !isBin && !isTrunc {
				m.hl.prepareFileTokensWithKey(file.Path, m.previewCacheKey(file.Path), fullLines)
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
		} else if m.previewCache != nil && m.previewCache.key == m.previewCacheKey(file.Path) &&
			m.previewCache.err == nil && !m.previewCache.isBin && !m.previewCache.isTrunc {
			m.hl.prepareFileTokensWithKey(file.Path, m.previewCacheKey(file.Path), m.previewCache.lines)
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
		lines, isBin, isTrunc, ready, err := m.resolveFilePreview(m.selectedPath)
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

		m.appendPreviewLines(m.selectedPath, lines, innerWidth)
	}
}

func wrappedChunkCount(text string, codeW int) int {
	san := sanitizeSingleLine(text)
	if san == "" || len(san) <= codeW {
		return 1
	}
	if ansi.StringWidth(san) <= codeW {
		return 1
	}
	return strings.Count(ansi.Hardwrap(san, codeW, false), "\n") + 1
}

func (m *Model) appendPreviewLines(path string, lines []string, innerWidth int) {
	m.hl.prepareFileTokensWithKey(path, m.previewCacheKey(path), lines)
	for i, text := range lines {
		lineObj := snapshot.DiffLine{
			Kind:    snapshot.LineContext,
			OldLine: i + 1,
			NewLine: i + 1,
			Text:    text,
		}
		chunkCount := 1
		if m.wrapLines {
			extraDigits := 0
			if i+1 >= 10000 {
				extraDigits = len(fmt.Sprintf("%d", i+1)) - 4
			}
			lineCodeW := max(8, innerWidth-8-extraDigits)
			chunkCount = wrappedChunkCount(text, lineCodeW)
		}
		for ci := range chunkCount {
			lineCopy := lineObj
			m.rows = append(m.rows, renderedRow{
				lazy: &lazyRowSpec{
					kind:     lazyRowUnchanged,
					path:     path,
					line:     &lineCopy,
					width:    innerWidth,
					lineNum:  i + 1,
					chunkIdx: ci,
				},
				hunkIdx: -1,
				line:    &lineCopy,
			})
		}
		for _, c := range m.commentsForLine(path, lineObj) {
			m.appendInlineCommentRows(c, innerWidth, -1)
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

func (m Model) computeLineColors(kind snapshot.LineKind, selected bool) (marker string, markerColor, gutterFg, gutterBg, lineBg, wordBg color.Color) {
	switch kind {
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
	return marker, markerColor, gutterFg, gutterBg, lineBg, wordBg
}

func (m Model) computeUnifiedStyle(line snapshot.DiffLine, width int, selected bool) unifiedLineStyle {
	numStr := "    "
	if line.Kind != snapshot.LineDel && line.NewLine > 0 {
		numStr = fmt.Sprintf("%4d", line.NewLine)
	}
	gutterW := 2 + len(numStr)
	codeW := max(8, width-gutterW-2)

	marker, markerColor, gutterFg, gutterBg, lineBg, wordBg := m.computeLineColors(line.Kind, selected)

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
	chunkCount := 1
	if m.wrapLines {
		st := m.computeUnifiedStyle(line, width, false)
		chunkCount = wrappedChunkCount(line.Text, st.codeW)
	}
	for ci := range chunkCount {
		m.rows = append(m.rows, renderedRow{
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

	for _, c := range m.commentsForLine(path, line) {
		m.appendInlineCommentRows(c, width, hunkIdx)
	}
}

func (m *Model) appendStitchedUnified(path string, stitched []stitchedLine, width int) {
	for i := range stitched {
		st := stitched[i]
		m.appendUnifiedRow(path, st.line, st.hunkIdx, st.isFirstInHnk, width)
	}
}

func (m *Model) appendStitchedSplit(path string, stitched []stitchedLine, width int) {
	m.appendSplitLines(path, stitched, width)
}

func (m *Model) appendSplitHunk(path string, hunkIdx int, hunk snapshot.Hunk, width int) {
	items := make([]stitchedLine, len(hunk.Lines))
	blocks := 0
	inChangeBlock := false
	for i := range hunk.Lines {
		isSubBlock := false
		if hunk.Lines[i].Kind == snapshot.LineContext {
			inChangeBlock = false
		} else if !inChangeBlock {
			inChangeBlock = true
			blocks++
			isSubBlock = blocks > 1
		}
		items[i] = stitchedLine{
			line:         hunk.Lines[i],
			hunkIdx:      hunkIdx,
			isFirstInHnk: isSubBlock,
		}
	}
	m.appendSplitLines(path, items, width)
}

func (m *Model) appendSplitLines(path string, items []stitchedLine, width int) {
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
	blocks := 0
	inChangeBlock := false
	for i := range hunk.Lines {
		isSubBlock := false
		if hunk.Lines[i].Kind == snapshot.LineContext {
			inChangeBlock = false
		} else if !inChangeBlock {
			inChangeBlock = true
			blocks++
			isSubBlock = blocks > 1
		}
		m.appendUnifiedRow(path, hunk.Lines[i], hunkIdx, isSubBlock, width)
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

	marker, markerColor, gutterFg, gutterBg, lineBg, wordBg := m.computeLineColors(line.Kind, selected)

	codeW := max(4, colW-2-len(numStr))
	gutterStyle := lipgloss.NewStyle().Foreground(gutterFg).Bold(selected)
	markStyle := lipgloss.NewStyle().Foreground(markerColor).Bold(line.Kind != snapshot.LineContext || selected)
	if gutterBg != nil {
		gutterStyle = gutterStyle.Background(gutterBg)
		markStyle = markStyle.Background(gutterBg)
	}

	code := m.hl.renderCodeLine(path, *line, m.theme, lineBg, wordBg, m.searchQuery)
	if m.hScroll > 0 {
		code = ansi.Cut(code, m.hScroll, m.hScroll+codeW)
	}
	if ansi.StringWidth(code) > codeW {
		code = ansi.Truncate(code, codeW, "…")
	}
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

func (m Model) renderInlineCommentLines(c comments.Comment, width int) []string {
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
	prefix := "↳ " + badge + kindBadge + rangeBadge + " "
	maxBoxW := max(10, width-4)
	innerW := max(8, maxBoxW-2)
	bodyW := max(8, innerW-ansi.StringWidth(prefix))
	sanBody := sanitizeSingleLine(c.Body)

	boxStyle := lipgloss.NewStyle().Background(m.theme.AccentBg).Padding(0, 1)
	bodyStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)

	if sanBody == "" || ansi.StringWidth(sanBody) <= bodyW {
		box := boxStyle.Render(prefix + bodyStyle.Render(sanBody))
		return []string{"   " + ansi.Truncate(box, maxBoxW, "…")}
	}

	wrapped := ansi.Wordwrap(sanBody, bodyW, "")
	parts := strings.Split(wrapped, "\n")
	const maxLines = 3
	if len(parts) > maxLines {
		tail := strings.Join(parts[maxLines-1:], " ")
		parts = append(parts[:maxLines-1], ansi.Truncate(tail, bodyW, "…"))
	}
	out := make([]string, 0, len(parts))
	for i, part := range parts {
		lead := "  "
		if i == 0 {
			lead = prefix
		}
		box := boxStyle.Render(lead + bodyStyle.Render(part))
		out = append(out, "   "+ansi.Truncate(box, maxBoxW, "…"))
	}
	return out
}

// View renders the translucent Bubble Tea v2 view.
func (m Model) View() tea.View {
	if m.width == 0 || m.height == 0 {
		v := tea.NewView("")
		v.AltScreen = true
		v.MouseMode = tea.MouseModeCellMotion
		v.ReportFocus = true
		return v
	}

	header := m.renderHeader()
	body, bodyCursor := m.renderBody()
	footer, footerCursorX, hasFooterCursor := m.renderFooterWithCursor()

	out := lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
	v := tea.NewView(out)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.ReportFocus = true
	if m.focused {
		headerLines := strings.Count(header, "\n") + 1
		if hasFooterCursor {
			bodyLines := strings.Count(body, "\n") + 1
			v.Cursor = newBarCursor(footerCursorX, headerLines+bodyLines)
		} else if bodyCursor != nil {
			bodyCursor.Y += headerLines
			v.Cursor = bodyCursor
		}
	}
	if name := sanitizeSingleLine(filepath.Base(m.repoDir)); name != "" && name != "." && name != "/" {
		v.WindowTitle = "rexlens · " + name
	} else {
		v.WindowTitle = "rexlens"
	}
	if m.sending {
		v.ProgramStatus = &tea.ProgramStatus{
			State:   tea.ProgramStateWorking,
			App:     "rexlens",
			Message: "Sending review to agent",
		}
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
		{m.keymap.Primary(actScopeChanges), "Changes", snapshot.ScopeUncommitted},
		{m.keymap.Primary(actScopeCommits), "Commits", snapshot.ScopeCommit},
		{m.keymap.Primary(actScopeBranch), "Branch", snapshot.ScopeBranch},
	}
	if len(m.turns) > 0 || m.scope == snapshot.ScopeLastTurn {
		tabs = append(tabs, scopeTabDef{m.keymap.Primary(actScopeTurns), "Turns", snapshot.ScopeLastTurn})
	}
	return tabs
}

func (m Model) scopeTabLabel(sc scopeTabDef) string {
	if m.width > 0 && m.width < 92 && m.scope != sc.scope {
		return fmt.Sprintf(" %s ", sc.key)
	}
	return fmt.Sprintf(" %s:%s ", sc.key, sc.label)
}

func (m Model) scopeTabAtX(x int) (snapshot.Scope, bool) {
	cur := ansi.StringWidth(" rexlens") + 2
	for _, sc := range m.visibleScopeTabs() {
		w := ansi.StringWidth(m.scopeTabLabel(sc))
		if x >= cur && x < cur+w {
			return sc.scope, true
		}
		cur += w + 1
	}
	return "", false
}

func (m Model) renderHeaderMeta(prefixWidth int, isStatic bool) string {
	baseCount := fmt.Sprintf("%d files", m.summary.TotalFiles)

	var readOnlyOrOpen string
	if !isStatic && m.isReadOnlyScope() {
		readOnlyOrOpen = "  " + lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Render("[read-only]")
	} else if openCnt := m.openCommentCount(); openCnt > 0 {
		readOnlyOrOpen = "  " + lipgloss.NewStyle().
			Foreground(m.theme.StatusMod).
			Bold(true).
			Render(fmt.Sprintf("• %d open", openCnt))
	}

	var riskSeg string
	if m.riskFileCount > 0 {
		riskSeg = "  " + lipgloss.NewStyle().
			Foreground(m.theme.StatusDel).
			Bold(true).
			Render(fmt.Sprintf("• ! %d", m.riskFileCount))
	}

	var exportSeg string
	if m.exportFormat != "" {
		exportSeg = "  " + lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render("• export:"+m.exportFormat)
	}

	var colSeg string
	if (!m.wrapLines || m.isSplitActive()) && m.hScroll > 0 {
		colSeg = "  " + lipgloss.NewStyle().
			Foreground(m.theme.HunkHeader).
			Render(fmt.Sprintf("• col +%d", m.hScroll))
	}

	var truncSeg string
	if m.summary.Truncated {
		truncSeg = "  " + lipgloss.NewStyle().
			Foreground(m.theme.StatusMod).
			Bold(true).
			Render("• truncated")
	}

	var updatedSeg string
	if !isStatic && m.pendingUpdate {
		updatedSeg = "  " + lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render(fmt.Sprintf("• updated (%s)", m.keymap.Primary(actReload)))
	}

	used := prefixWidth + ansi.StringWidth(baseCount) +
		ansi.StringWidth(readOnlyOrOpen) +
		ansi.StringWidth(riskSeg) +
		ansi.StringWidth(exportSeg) +
		ansi.StringWidth(colSeg) +
		ansi.StringWidth(truncSeg) +
		ansi.StringWidth(updatedSeg)

	fits := func(seg string) string {
		if seg == "" {
			return ""
		}
		w := ansi.StringWidth(seg)
		if m.width > 0 && used+w > m.width {
			return ""
		}
		used += w
		return seg
	}

	var modeSeg string
	if !isStatic && m.width >= 88 {
		modeLabel := "unified"
		if m.isSplitActive() {
			modeLabel = "split"
		}
		modeSeg = fits(lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("[" + modeLabel + "]  "))
	}

	diffSeg := fits(fmt.Sprintf(
		"  %s %s",
		lipgloss.NewStyle().Foreground(m.theme.StatusAdd).Render(fmt.Sprintf("+%d", m.summary.TotalAdditions)),
		lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render(fmt.Sprintf("-%d", m.summary.TotalDeletions)),
	))

	var revSeg string
	if isStatic || (!m.isReadOnlyScope() && m.canReviewMark()) {
		if rev := m.reviewedCount(); rev > 0 {
			revSeg = fits("  " + lipgloss.NewStyle().
				Foreground(m.theme.StatusAdd).
				Bold(true).
				Render(fmt.Sprintf("• ✓ %d/%d", rev, len(m.summary.Files))))
		}
	}

	var labelSeg string
	if (isStatic || m.scope == snapshot.ScopeBranch) && m.summary.Label != "" {
		labelSeg = fits("  " + lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Render("• "+sanitizeSingleLine(m.summary.Label)))
	}

	return modeSeg + baseCount + diffSeg + readOnlyOrOpen + revSeg + riskSeg + labelSeg + exportSeg + colSeg + truncSeg + updatedSeg
}

func (m Model) renderHeader() string {
	finish := func(line1 string) string {
		if m.isCompact() {
			return ansi.Truncate(line1, m.width, "…")
		}
		return ansi.Truncate(line1, m.width, "…") + "\n"
	}

	if m.isStaticDiffMode() {
		modeTag := " · diff"
		if m.scope == snapshot.ScopeStdin {
			modeTag = " · stdin"
		}
		prefix := lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render(" rexlens" + modeTag)
		return finish(prefix + "  " + m.renderHeaderMeta(ansi.StringWidth(prefix)+2, true))
	}

	if m.reviewFile != "" {
		title := lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render(" rexlens · review")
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
		return finish(title + fileTag + meta)
	}

	title := lipgloss.NewStyle().
		Foreground(m.theme.Accent).
		Bold(true).
		Render(" rexlens")

	scopes := m.visibleScopeTabs()
	tabs := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		label := m.scopeTabLabel(sc)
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

	prefix := title + "  " + strings.Join(tabs, " ")
	return finish(prefix + "  " + m.renderHeaderMeta(ansi.StringWidth(prefix)+2, false))
}

func (m Model) renderBaseBody(h, boxH int) string {
	if m.loading {
		return lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Height(boxH).
			Render("  Loading git diff...")
	}
	if m.loadErr != nil {
		msg := lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render("  Error: "+sanitizeSingleLine(m.loadErr.Error())) +
			"\n" + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(
			fmt.Sprintf("  Hint: run inside a Git repository · press %s for help · %s to quit", m.keymap.Primary(actHelp), m.keymap.Primary(actQuit)),
		)
		return lipgloss.NewStyle().Height(boxH).Render(msg)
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

func (m Model) renderBody() (string, *tea.Cursor) {
	h := m.contentHeight()
	boxH := h + 2
	if m.isCompact() {
		boxH = h
	}
	if m.showHelp {
		rect := m.modalBoxRect(modalHelp, h)
		modal := m.renderHelpOverlay(h)
		if !rect.floating {
			return modal, nil
		}
		return m.composeModalOverBase(m.renderBaseBody(h, boxH), modal, rect, boxH), nil
	}
	if m.branchPickerMode {
		rect := m.modalBoxRect(modalBranchPicker, h)
		modal, cursor := m.renderBranchPickerOverlay(h)
		if !rect.floating {
			return modal, cursor
		}
		return m.composeModalOverBase(m.renderBaseBody(h, boxH), modal, rect, boxH), cursor
	}
	if m.paletteMode {
		rect := m.modalBoxRect(modalPalette, h)
		modal, cursor := m.renderPaletteOverlay(h)
		if !rect.floating {
			return modal, cursor
		}
		return m.composeModalOverBase(m.renderBaseBody(h, boxH), modal, rect, boxH), cursor
	}
	if m.commentsListMode {
		rect := m.modalBoxRect(modalComments, h)
		modal := m.renderCommentsOverlay(h)
		if !rect.floating {
			return modal, nil
		}
		return m.composeModalOverBase(m.renderBaseBody(h, boxH), modal, rect, boxH), nil
	}
	if m.grepMode {
		rect := m.modalBoxRect(modalGrep, h)
		modal, cursor := m.renderGrepOverlay(h)
		if !rect.floating {
			return modal, cursor
		}
		return m.composeModalOverBase(m.renderBaseBody(h, boxH), modal, rect, boxH), cursor
	}
	return m.renderBaseBody(h, boxH), nil
}

func (m Model) renderDiffPane(h int) string {
	w := max(10, m.diffWidth())
	borderColor := m.theme.BorderInactive
	if m.focused && (m.activePane == focusDiff || !m.sidebarVisible()) {
		borderColor = m.theme.BorderActive
	}

	cursorPrefix := renderStyledSeg("▸", lipgloss.Color("#111111"), m.theme.Accent, true, false)
	visualBarPrefix := renderStyledSeg("▌", m.theme.Accent, m.theme.VisualBg, true, false)

	start := min(m.diffScroll, len(m.rows))
	end := min(len(m.rows), start+h)
	selLo, selHi := m.selectedRowBounds()

	rowPrefix := func(rowIdx int, isSelected bool) string {
		if rowIdx == m.cursorRow {
			return cursorPrefix
		}
		if isSelected {
			return visualBarPrefix
		}
		return " "
	}

	if m.isCompact() {
		lines := make([]string, 0, h)
		for i := start; i < end; i++ {
			isSelected := m.visualMode && i >= selLo && i <= selHi
			lines = append(lines, rowPrefix(i, isSelected)+m.renderCachedRowText(i, m.rows[i], isSelected, 0))
		}
		for len(lines) < h {
			lines = append(lines, "")
		}
		divider := lipgloss.NewStyle().
			Foreground(borderColor).
			Render(strings.Repeat("─", max(10, m.width)))
		return divider + "\n" + strings.Join(lines, "\n")
	}

	innerW := max(8, w-2)
	rowW := max(1, innerW-1)
	borderV := renderStyledSeg("│", borderColor, nil, false, false)
	blankRow := borderV + strings.Repeat(" ", innerW) + borderV

	var sb strings.Builder
	sb.Grow((h + 2) * (w + 24))
	sb.WriteString(renderStyledSeg("╭"+strings.Repeat("─", innerW)+"╮", borderColor, nil, false, false))
	sb.WriteByte('\n')

	for rowIdx := 0; rowIdx < h; rowIdx++ {
		i := start + rowIdx
		if i < end {
			isSelected := m.visualMode && i >= selLo && i <= selHi
			sb.WriteString(borderV)
			sb.WriteString(rowPrefix(i, isSelected))
			sb.WriteString(m.renderCachedRowText(i, m.rows[i], isSelected, rowW))
			sb.WriteString(borderV)
		} else {
			sb.WriteString(blankRow)
		}
		sb.WriteByte('\n')
	}

	sb.WriteString(renderStyledSeg("╰"+strings.Repeat("─", innerW)+"╯", borderColor, nil, false, false))
	return sb.String()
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

type footerHintPart struct {
	enabled bool
	text    string
}

func joinEnabledHints(parts ...footerHintPart) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p.enabled && p.text != "" {
			out = append(out, p.text)
		}
	}
	return strings.Join(out, " · ")
}

func (m Model) renderPromptInput(prompt, hintText, query string, cursor int) (string, int) {
	promptW := ansi.StringWidth(prompt)
	textStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)
	if m.width > 0 && promptW+ansi.StringWidth(query)+1+ansi.StringWidth(hintText) > m.width {
		avail := max(8, m.width-promptW)
		visible, cursorCol := sliceTextWindow(query, cursor, avail)
		x := min(max(0, m.width-1), promptW+cursorCol)
		return ansi.Truncate(prompt+textStyle.Render(visible), m.width, "…"), x
	}
	visible, cursorCol := sliceTextWindow(query, cursor, 0)
	x := promptW + cursorCol
	if m.width > 0 {
		x = min(max(0, m.width-1), x)
	}
	hint := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(hintText)
	return ansi.Truncate(prompt+textStyle.Render(visible)+hint, m.width, "…"), x
}

func (m Model) renderFooterWithCursor() (string, int, bool) {
	if m.searchMode {
		prompt := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(" Find > ")
		rendered, cursorX := m.renderPromptInput(prompt, "  [Enter search · Esc clear]", m.searchQuery, m.searchCursor)
		return rendered, cursorX, true
	}

	if m.filterMode {
		prompt := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(" Filter / ")
		hint := "  [Enter open · ↑/↓ select · Esc cancel]"
		if m.filterPersistent {
			hint = "  [Enter keep filter · ↑/↓ select · Esc clear]"
		}
		rendered, cursorX := m.renderPromptInput(prompt, hint, m.filterQuery, m.filterCursor)
		return rendered, cursorX, true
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
		rendered, cursorX := m.renderPromptInput(prompt, "  [Tab type · Enter save · Esc cancel]", m.commentInput, m.commentCursor)
		return rendered, cursorX, true
	}

	if m.visualMode {
		lo, hi := m.selectedRowBounds()
		sideLabel := ""
		sideHint := ""
		if m.isSplitActive() {
			if m.splitSelectLeft {
				sideLabel = " (old)"
			} else {
				sideLabel = " (new)"
			}
			sideHint = fmt.Sprintf(" · %s side", m.keymap.PairSlash(actLeft, actRight))
		}
		pill := lipgloss.NewStyle().
			Background(m.theme.Accent).
			Foreground(lipgloss.Color("#111111")).
			Bold(true).
			Render(fmt.Sprintf(" VISUAL%s · %d lines ", sideLabel, hi-lo+1))
		sendLabel := "send to agent"
		if !m.canComment() {
			sendLabel = "ask agent"
		}
		hintText := "  " + joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actVisualSend), m.keymap.Primary(actVisualSend) + " " + sendLabel},
			footerHintPart{m.canComment() && m.keymap.IsEnabled(actAddComment), m.keymap.Primary(actAddComment) + " comment"},
			footerHintPart{m.keymap.IsEnabled(actCopyCode), m.keymap.Primary(actCopyCode) + " copy"},
			footerHintPart{m.keymap.IsEnabled(actCopyLocation), m.keymap.Primary(actCopyLocation) + " path:line"},
			footerHintPart{sideHint != "", strings.TrimPrefix(sideHint, " · ")},
			footerHintPart{true, "Esc cancel"},
		)
		hint := lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Render(hintText)
		return ansi.Truncate(" "+pill+hint, m.width, "…"), 0, false
	}

	if m.statusMsg != "" {
		return ansi.Truncate(
			lipgloss.NewStyle().Foreground(m.theme.StatusMod).Bold(true).Render(" "+sanitizeSingleLine(m.statusMsg)),
			m.width,
			"…",
		), 0, false
	}

	fileInfo := ""
	if m.selectedPath != "" {
		fileInfo = fmt.Sprintf(" %s  ", sanitizeSingleLine(m.selectedPath))
	}
	reviewedBadge := ""
	if m.selectedPath != "" && m.canReviewMark() && m.isFileReviewed(m.selectedPath) {
		reviewedBadge = lipgloss.NewStyle().
			Foreground(m.theme.StatusAdd).
			Bold(true).
			Render("[✓ reviewed]  ")
	}
	riskBadge := ""
	if m.selectedPath != "" && m.fileRisks != nil {
		if risk, ok := m.fileRisks[m.selectedPath]; ok && risk.IsHighSignal() {
			fg := m.theme.StatusMod
			if risk.Level == snapshot.RiskSecret || risk.Level == snapshot.RiskTestDel {
				fg = m.theme.StatusDel
			}
			riskBadge = lipgloss.NewStyle().
				Foreground(fg).
				Bold(true).
				Render("[! " + risk.Summary() + "]  ")
		}
	}

	var keys string
	histHint := footerHintPart{m.keymap.IsEnabled(actPrevHistory) || m.keymap.IsEnabled(actNextHistory), m.keymap.PairSlash(actPrevHistory, actNextHistory)}
	switch {
	case m.reviewFile != "":
		keys = joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actSearch), m.keymap.Primary(actSearch) + " find"},
			footerHintPart{m.keymap.IsEnabled(actAddComment), m.keymap.Primary(actAddComment) + " comment"},
			footerHintPart{m.keymap.IsEnabled(actCommentsPanel), m.keymap.Primary(actCommentsPanel) + " send"},
			footerHintPart{m.keymap.IsEnabled(actHelp), m.keymap.Primary(actHelp) + " help"},
		)
	case m.activePane == focusFiles && m.sidebarVisible():
		keys = joinEnabledHints(
			footerHintPart{m.isReadOnlyScope(), "read-only"},
			footerHintPart{m.keymap.IsEnabled(actLeft) || m.keymap.IsEnabled(actRight), m.keymap.PairSlash(actLeft, actRight) + " fold/open"},
			footerHintPart{m.keymap.IsEnabled(actSearch), m.keymap.Primary(actSearch) + " filter"},
			footerHintPart{m.keymap.IsEnabled(actHelp), m.keymap.Primary(actHelp) + " help"},
		)
	case m.scope == snapshot.ScopeCommit:
		keys = joinEnabledHints(
			footerHintPart{true, "read-only"},
			footerHintPart{histHint.enabled, histHint.text + " commit"},
			footerHintPart{m.keymap.IsEnabled(actCommandPalette), m.keymap.Primary(actCommandPalette) + " cmd"},
			footerHintPart{m.keymap.IsEnabled(actHelp), m.keymap.Primary(actHelp) + " help"},
		)
	case m.scope == snapshot.ScopeLastTurn:
		keys = joinEnabledHints(
			footerHintPart{histHint.enabled, histHint.text + " turn"},
			footerHintPart{m.keymap.IsEnabled(actCommandPalette), m.keymap.Primary(actCommandPalette) + " cmd"},
			footerHintPart{m.keymap.IsEnabled(actHelp), m.keymap.Primary(actHelp) + " help"},
		)
	default:
		quitLabel := " quit"
		if m.exportFormat != "" {
			quitLabel = " export & quit"
		}
		cmdLabel := " cmd"
		if m.scope == snapshot.ScopeBranch {
			cmdLabel = " cmd/base"
		}
		keys = joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actAddComment), m.keymap.Primary(actAddComment) + " comment"},
			footerHintPart{m.keymap.IsEnabled(actCommandPalette), m.keymap.Primary(actCommandPalette) + cmdLabel},
			footerHintPart{m.keymap.IsEnabled(actHelp), m.keymap.Primary(actHelp) + " help"},
			footerHintPart{m.keymap.IsEnabled(actQuit), m.keymap.Primary(actQuit) + quitLabel},
		)
	}
	line := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(fileInfo) +
		reviewedBadge +
		riskBadge +
		lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(keys)
	return ansi.Truncate(line, m.width, "…"), 0, false
}
