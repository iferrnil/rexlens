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

func (m Model) openHumanCommentCount() int {
	count := 0
	for _, c := range m.comments {
		if c.Status == comments.StatusOpen && !c.IsAgent() {
			count++
		}
	}
	return count
}

func (m Model) openAgentCommentCount() int {
	count := 0
	for _, c := range m.comments {
		if c.Status == comments.StatusOpen && c.IsAgent() {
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

type fileCommentKey struct {
	side comments.Side
	line int
}

type fileCommentIndex struct {
	byLine map[fileCommentKey][]comments.Comment
}

func (m Model) buildFileCommentIndex(path string) fileCommentIndex {
	if m.isReadOnlyScope() || path == "" {
		return fileCommentIndex{}
	}
	source := m.comments
	if m.commentsByFile != nil {
		source = m.commentsByFile[path]
	}
	if len(source) == 0 {
		return fileCommentIndex{}
	}
	byLine := make(map[fileCommentKey][]comments.Comment, len(source))
	for _, c := range source {
		if c.Path != path || c.StartLine <= 0 {
			continue
		}
		k := fileCommentKey{side: c.Side, line: c.StartLine}
		byLine[k] = append(byLine[k], c)
	}
	return fileCommentIndex{byLine: byLine}
}

func (idx fileCommentIndex) forLine(line snapshot.DiffLine) []comments.Comment {
	if len(idx.byLine) == 0 {
		return nil
	}
	var oldCmts, newCmts []comments.Comment
	if line.OldLine > 0 {
		oldCmts = idx.byLine[fileCommentKey{side: comments.SideOld, line: line.OldLine}]
	}
	if line.NewLine > 0 {
		newCmts = idx.byLine[fileCommentKey{side: comments.SideNew, line: line.NewLine}]
	}
	if len(oldCmts) == 0 {
		return newCmts
	}
	if len(newCmts) == 0 {
		return oldCmts
	}
	out := make([]comments.Comment, 0, len(oldCmts)+len(newCmts))
	out = append(out, oldCmts...)
	out = append(out, newCmts...)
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

func (m *Model) appendSplitComments(cmtIdx fileCommentIndex, leftLine, rightLine *snapshot.DiffLine, width, hunkIdx int) {
	if len(cmtIdx.byLine) == 0 {
		return
	}
	var seen map[string]bool
	appendFor := func(l *snapshot.DiffLine) {
		if l == nil {
			return
		}
		for _, c := range cmtIdx.forLine(*l) {
			if seen == nil {
				seen = make(map[string]bool, 4)
			} else if seen[c.ID] {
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

func unchangedCodeWidth(lineNum, width int) (codeW, extraDigits int) {
	for n := lineNum; n >= 10000; n /= 10 {
		extraDigits++
	}
	return max(8, width-8-extraDigits), extraDigits
}

func (m Model) renderLazyLineChunks(spec *lazyRowSpec, selected bool) []string {
	switch spec.kind {
	case lazyRowUnchanged:
		if spec.line == nil {
			return []string{""}
		}
		codeW, extraDigits := unchangedCodeWidth(spec.lineNum, spec.width)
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
		firstGutter := gutterStyle.Render(fmt.Sprintf(" %4d │ ", spec.lineNum))
		var contGutter string
		if len(chunks) > 1 {
			contText := "      │ "
			if extraDigits > 0 {
				contText = strings.Repeat(" ", 6+extraDigits) + "│ "
			}
			contGutter = gutterStyle.Render(contText)
		}
		out := make([]string, len(chunks))
		for ci, ch := range chunks {
			if ci == 0 {
				out[ci] = firstGutter + ch
			} else {
				out[ci] = contGutter + ch
			}
		}
		return out
	case lazyRowUnified:
		if spec.line == nil {
			return []string{""}
		}
		st := m.computeUnifiedStyle(*spec.line, spec.width, selected)
		renderedCode := m.hl.renderCodeLine(spec.path, *spec.line, m.theme, st.vis.lineBg, st.vis.wordBg, m.searchQuery)
		chunks := m.formatCodeColumns(renderedCode, st.codeW, st.vis.lineBg)
		out := make([]string, len(chunks))
		for ci, ch := range chunks {
			out[ci] = m.renderUnifiedChunk(st, ch, ci == 0)
		}
		return out
	default:
		return nil
	}
}

func (m Model) renderRowText(row renderedRow, selected bool) string {
	if row.lazy == nil {
		return row.text
	}
	spec := row.lazy
	switch spec.kind {
	case lazyRowUnchanged, lazyRowUnified:
		chunks := m.renderLazyLineChunks(spec, selected)
		if len(chunks) == 0 {
			return ""
		}
		ci := min(spec.chunkIdx, len(chunks)-1)
		return chunks[ci]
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

func clipRenderedRowWidth(rendered string, maxW int, pad bool) string {
	if maxW <= 0 {
		return rendered
	}
	vis := ansi.StringWidth(rendered)
	if vis > maxW {
		rendered = ansi.Truncate(rendered, maxW, "…")
		vis = ansi.StringWidth(rendered)
	}
	if pad && vis < maxW {
		rendered += strings.Repeat(" ", maxW-vis)
	}
	return rendered
}

func normalizeRenderedRowWidth(rendered string, padToW int) string {
	return clipRenderedRowWidth(rendered, padToW, true)
}

func (m Model) syncRowCache() {
	if m.rowCache == nil {
		return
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
}

func (m Model) renderCachedRowText(rowIdx int, row renderedRow, selected bool, maxW int, pad bool) string {
	if m.rowCache == nil {
		return clipRenderedRowWidth(m.renderRowText(row, selected), maxW, pad)
	}
	key := rowCacheKey{rowIdx: rowIdx, selected: selected}
	if cached, ok := m.rowCache.entries[key]; ok {
		return cached
	}
	if m.wrapLines && row.lazy != nil && (row.lazy.kind == lazyRowUnchanged || row.lazy.kind == lazyRowUnified) && row.lazy.line != nil {
		chunks := m.renderLazyLineChunks(row.lazy, selected)
		if len(chunks) > 0 {
			if len(m.rowCache.entries)+len(chunks) >= 512 {
				clear(m.rowCache.entries)
			}
			baseIdx := rowIdx - row.lazy.chunkIdx
			for ci, ch := range chunks {
				targetIdx := baseIdx + ci
				if targetIdx < 0 || targetIdx >= len(m.rows) {
					continue
				}
				sib := m.rows[targetIdx]
				if sib.lazy == nil || sib.lazy.line != row.lazy.line || sib.lazy.chunkIdx != ci {
					continue
				}
				m.rowCache.entries[rowCacheKey{rowIdx: targetIdx, selected: selected}] = clipRenderedRowWidth(ch, maxW, pad)
			}
			if cached, ok := m.rowCache.entries[key]; ok {
				return cached
			}
			ci := min(row.lazy.chunkIdx, len(chunks)-1)
			rendered := clipRenderedRowWidth(chunks[ci], maxW, pad)
			m.rowCache.entries[key] = rendered
			return rendered
		}
	}
	rendered := clipRenderedRowWidth(m.renderRowText(row, selected), maxW, pad)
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

func (m *Model) appendNoticeRow(text string, fg color.Color) {
	m.rows = append(m.rows, renderedRow{
		text:    lipgloss.NewStyle().Foreground(fg).Render(text),
		hunkIdx: -1,
	})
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
			m.appendNoticeRow("  Binary file changed (preview skipped)", m.theme.TextMuted)
			return
		}
		if file.Truncated {
			m.appendNoticeRow("  File exceeds display limit (>2MB or >50k lines)", m.theme.TextMuted)
			return
		}
		if isLargeGeneratedFile(file) && !m.expandedGenerated[file.Path] {
			m.appendNoticeRow(
				fmt.Sprintf("  Generated/lockfile diff collapsed (+%d -%d across %d hunk(s)) — press Enter to expand (or click)", file.Additions, file.Deletions, len(file.Hunks)),
				m.theme.TextMuted,
			)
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
			m.appendNoticeRow(notice, m.theme.TextMuted)
			if m.fullContext && file.Status != "D" && file.Kind == snapshot.KindFile {
				if lines, isBin, isTrunc, ready, err := m.resolveFilePreview(file.Path); ready && err == nil && !isBin && !isTrunc && len(lines) > 0 {
					m.rows = append(m.rows, renderedRow{text: "", hunkIdx: -1})
					m.appendPreviewLines(file.Path, lines, innerWidth)
				}
			}
			return
		}

		useSplit := m.isSplitActive()
		cmtIdx := m.buildFileCommentIndex(file.Path)

		// Full-file diff mode: show the entire file from line 1 to EOF with inline +/- & word highlights.
		if m.fullContext && file.Status != "D" && file.Status != "T" && len(file.Hunks) > 0 {
			fullLines, isBin, isTrunc, ready, _ := m.resolveFilePreview(file.Path)
			if ready && !isBin && !isTrunc {
				m.hl.prepareFileTokensWithKey(file.Path, m.previewCacheKey(file.Path), fullLines)
				stitched := stitchFullFileDiff(file, fullLines)
				if len(stitched) > 0 {
					if useSplit {
						m.appendSplitLines(file.Path, cmtIdx, stitched, innerWidth)
					} else {
						for i := range stitched {
							st := stitched[i]
							m.appendUnifiedRow(file.Path, cmtIdx, st.line, st.hunkIdx, st.isFirstInHnk, innerWidth)
						}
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
				m.appendSplitHunk(file.Path, cmtIdx, idx, hunk, innerWidth)
			} else {
				m.appendUnifiedHunk(file.Path, cmtIdx, idx, hunk, innerWidth)
			}
		}
		return
	}

	// Unchanged file selected in full-repo tree: render Chroma syntax-highlighted read-only preview.
	if m.selectedPath != "" {
		lines, isBin, isTrunc, ready, err := m.resolveFilePreview(m.selectedPath)
		if !ready {
			m.appendNoticeRow("  Loading preview...", m.theme.TextMuted)
			return
		}
		if err != nil {
			m.appendNoticeRow("  Cannot read file: "+sanitizeSingleLine(err.Error()), m.theme.StatusDel)
			return
		}
		if isBin {
			m.appendNoticeRow("  Binary file (preview skipped)", m.theme.TextMuted)
			return
		}
		if isTrunc {
			m.appendNoticeRow("  File exceeds preview limit (>2MB or >50k lines)", m.theme.TextMuted)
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
	cmtIdx := m.buildFileCommentIndex(path)
	for i, text := range lines {
		lineCopy := snapshot.DiffLine{
			Kind:    snapshot.LineContext,
			OldLine: i + 1,
			NewLine: i + 1,
			Text:    text,
		}
		chunkCount := 1
		if m.wrapLines {
			lineCodeW, _ := unchangedCodeWidth(i+1, innerWidth)
			chunkCount = wrappedChunkCount(text, lineCodeW)
		}
		for ci := range chunkCount {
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
		for _, c := range cmtIdx.forLine(lineCopy) {
			m.appendInlineCommentRows(c, innerWidth, -1)
		}
	}
}

func padCodeBg(s string, codeW int, lineBg color.Color, padAlways bool) string {
	if !padAlways && lineBg == nil {
		return s
	}
	vis := ansi.StringWidth(s)
	if vis >= codeW {
		return s
	}
	pad := strings.Repeat(" ", codeW-vis)
	if lineBg != nil {
		return s + lipgloss.NewStyle().Background(lineBg).Render(pad)
	}
	return s + pad
}

func clipAndPadCode(rendered string, hScroll, codeW int, lineBg color.Color, padAlways bool) string {
	if hScroll > 0 {
		rendered = ansi.Cut(rendered, hScroll, hScroll+codeW)
	}
	if ansi.StringWidth(rendered) > codeW {
		rendered = ansi.Truncate(rendered, codeW, "…")
	}
	return padCodeBg(rendered, codeW, lineBg, padAlways)
}

func (m Model) formatCodeColumns(renderedCode string, codeW int, lineBg color.Color) []string {
	if m.wrapLines {
		parts := strings.Split(ansi.Hardwrap(renderedCode, codeW, false), "\n")
		for i := range parts {
			parts[i] = padCodeBg(parts[i], codeW, lineBg, false)
		}
		return parts
	}
	return []string{clipAndPadCode(renderedCode, m.hScroll, codeW, lineBg, false)}
}

type lineVisuals struct {
	marker      string
	lineBg      color.Color
	wordBg      color.Color
	gutterStyle lipgloss.Style
	markStyle   lipgloss.Style
}

type unifiedLineStyle struct {
	gutterW int
	codeW   int
	numStr  string
	vis     lineVisuals
}

func (m Model) computeLineVisuals(kind snapshot.LineKind, selected bool) lineVisuals {
	var marker string
	var markerColor, gutterFg, gutterBg, lineBg, wordBg color.Color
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

	gutterStyle := lipgloss.NewStyle().Foreground(gutterFg).Bold(selected)
	markStyle := lipgloss.NewStyle().Foreground(markerColor).Bold(kind != snapshot.LineContext || selected)
	if gutterBg != nil {
		gutterStyle = gutterStyle.Background(gutterBg)
		markStyle = markStyle.Background(gutterBg)
	}
	return lineVisuals{
		marker:      marker,
		lineBg:      lineBg,
		wordBg:      wordBg,
		gutterStyle: gutterStyle,
		markStyle:   markStyle,
	}
}

func (m Model) computeUnifiedStyle(line snapshot.DiffLine, width int, selected bool) unifiedLineStyle {
	numStr := "    "
	if line.Kind != snapshot.LineDel && line.NewLine > 0 {
		numStr = fmt.Sprintf("%4d", line.NewLine)
	}
	gutterW := 2 + len(numStr)
	return unifiedLineStyle{
		gutterW: gutterW,
		codeW:   max(8, width-gutterW-2),
		numStr:  numStr,
		vis:     m.computeLineVisuals(line.Kind, selected),
	}
}

func (m Model) renderUnifiedChunk(st unifiedLineStyle, chunk string, firstChunk bool) string {
	g := st.vis.gutterStyle.Render(strings.Repeat(" ", st.gutterW))
	mk := st.vis.markStyle.Render("  ")
	if firstChunk {
		g = st.vis.gutterStyle.Render(" " + st.numStr + " ")
		mk = st.vis.markStyle.Render(st.vis.marker + " ")
	}
	return g + mk + chunk
}

func (m *Model) appendUnifiedRow(path string, cmtIdx fileCommentIndex, line snapshot.DiffLine, hunkIdx int, isFirstInHunk bool, width int) {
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

	for _, c := range cmtIdx.forLine(line) {
		m.appendInlineCommentRows(c, width, hunkIdx)
	}
}

type hunkBlockTracker struct {
	blocks  int
	inBlock bool
}

func (t *hunkBlockTracker) isSubBlockStart(kind snapshot.LineKind) bool {
	if kind == snapshot.LineContext {
		t.inBlock = false
		return false
	}
	if !t.inBlock {
		t.inBlock = true
		t.blocks++
		return t.blocks > 1
	}
	return false
}

func (m *Model) appendSplitHunk(path string, cmtIdx fileCommentIndex, hunkIdx int, hunk snapshot.Hunk, width int) {
	items := make([]stitchedLine, len(hunk.Lines))
	var tracker hunkBlockTracker
	for i := range hunk.Lines {
		items[i] = stitchedLine{
			line:         hunk.Lines[i],
			hunkIdx:      hunkIdx,
			isFirstInHnk: tracker.isSubBlockStart(hunk.Lines[i].Kind),
		}
	}
	m.appendSplitLines(path, cmtIdx, items, width)
}

func (m *Model) appendSplitLines(path string, cmtIdx fileCommentIndex, items []stitchedLine, width int) {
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
			m.appendSplitComments(cmtIdx, &lineCopy, &lineCopy, width, hunkIdx)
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
			m.appendSplitComments(cmtIdx, leftLine, rightLine, width, hunkIdx)
		}
	}
}

func (m *Model) appendUnifiedHunk(path string, cmtIdx fileCommentIndex, hunkIdx int, hunk snapshot.Hunk, width int) {
	var tracker hunkBlockTracker
	for i := range hunk.Lines {
		m.appendUnifiedRow(path, cmtIdx, hunk.Lines[i], hunkIdx, tracker.isSubBlockStart(hunk.Lines[i].Kind), width)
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

	vis := m.computeLineVisuals(line.Kind, selected)
	codeW := max(4, colW-2-len(numStr))
	code := m.hl.renderCodeLine(path, *line, m.theme, vis.lineBg, vis.wordBg, m.searchQuery)
	code = clipAndPadCode(code, m.hScroll, codeW, vis.lineBg, true)

	return vis.gutterStyle.Render(numStr+" ") + vis.markStyle.Render(vis.marker) + code
}

func (m Model) commentKindColor(k comments.Kind) color.Color {
	switch comments.NormalizeKind(k) {
	case comments.KindQuestion:
		return m.theme.HunkHeader
	case comments.KindSuggestion:
		return m.theme.Accent
	case comments.KindNit:
		return m.theme.TextMuted
	case comments.KindNote:
		return m.theme.StatusAdd
	default:
		return m.theme.StatusDel
	}
}

func (m Model) renderCommentAuthorBadge(c comments.Comment) string {
	if !c.IsAgent() {
		return ""
	}
	return lipgloss.NewStyle().
		Foreground(m.theme.Accent).
		Bold(true).
		Render("[@" + sanitizeSingleLine(c.AuthorLabel()) + "]")
}

func (m Model) commentStatusColor(status comments.Status) color.Color {
	switch status {
	case comments.StatusSent:
		return m.theme.Accent
	case comments.StatusResolved:
		return m.theme.StatusAdd
	case comments.StatusStale:
		return m.theme.StatusDel
	default:
		return m.theme.StatusMod
	}
}

func wrapClampedLines(text string, width, maxLines int) []string {
	if maxLines <= 0 {
		return nil
	}
	width = max(4, width)
	wordWrapped := strings.Split(ansi.Wordwrap(text, width, ""), "\n")
	parts := make([]string, 0, len(wordWrapped))
	for _, line := range wordWrapped {
		if ansi.StringWidth(line) > width {
			parts = append(parts, strings.Split(ansi.Wrap(line, width, ""), "\n")...)
		} else {
			parts = append(parts, line)
		}
	}
	if len(parts) > maxLines {
		tail := strings.Join(parts[maxLines-1:], " ")
		parts = append(parts[:maxLines-1], ansi.Truncate(tail, width, "…"))
	}
	return parts
}

func (m Model) renderInlineCommentLines(c comments.Comment, width int) []string {
	authorBadge := ""
	if ab := m.renderCommentAuthorBadge(c); ab != "" {
		authorBadge = ab + " "
	}
	badge := lipgloss.NewStyle().Foreground(m.commentStatusColor(c.Status)).Bold(true).Render("[" + string(c.Status) + "]")
	k := comments.NormalizeKind(c.Kind)
	kindBadge := " " + lipgloss.NewStyle().Foreground(m.commentKindColor(k)).Bold(true).Render("["+string(k)+"]")
	rangeBadge := ""
	if c.EndLine > c.StartLine {
		rangeBadge = lipgloss.NewStyle().Foreground(m.theme.Accent).Render(fmt.Sprintf(" L%d-%d", c.StartLine, c.EndLine))
	}
	prefix := "↳ " + authorBadge + badge + kindBadge + rangeBadge + " "
	maxBoxW := max(10, width-4)
	innerW := max(8, maxBoxW-2)
	prefixW := ansi.StringWidth(prefix)
	sanBody := sanitizeSingleLine(c.Body)

	boxStyle := lipgloss.NewStyle().Background(m.theme.AccentBg).Padding(0, 1)
	bodyStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)

	// When badges consume nearly the whole width, place badges on row 0 and wrap body on rows 1..2
	// so body text is never silently clipped off row 0.
	if sanBody != "" && prefixW+8 > innerW {
		headBox := boxStyle.Render(strings.TrimRight(prefix, " "))
		out := []string{"   " + ansi.Truncate(headBox, maxBoxW, "…")}
		bodyParts := wrapClampedLines(sanBody, max(4, innerW-2), 2)
		for _, part := range bodyParts {
			box := boxStyle.Render("  " + bodyStyle.Render(part))
			out = append(out, "   "+ansi.Truncate(box, maxBoxW, "…"))
		}
		return out
	}

	bodyW := max(8, innerW-prefixW)
	if sanBody == "" || ansi.StringWidth(sanBody) <= bodyW {
		box := boxStyle.Render(prefix + bodyStyle.Render(sanBody))
		return []string{"   " + ansi.Truncate(box, maxBoxW, "…")}
	}

	parts := wrapClampedLines(sanBody, bodyW, 3)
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

func (m Model) buildProgramResume() *tea.ProgramResume {
	if m.quitting || m.scope == snapshot.ScopeStdin || m.exportFormat != "" || m.resumeDir == "" {
		return nil
	}
	exe := m.resumeExe
	if exe == "" {
		exe = "rexlens"
	}
	dir := m.resumeDir

	var args []string
	switch {
	case m.reviewFile != "":
		args = []string{exe, "review"}
		if m.themeCfg.DiffTheme != "" {
			args = append(args, "--diff-theme", m.themeCfg.DiffTheme)
		}
		args = append(args, "--", m.reviewFile)
	case m.scope == snapshot.ScopeRange && m.diffRange != "":
		args = []string{exe, "diff", "--repo", dir, "--tree", string(m.treeSide)}
		if m.iconMode != "" {
			args = append(args, "--icons", m.iconMode)
		}
		if m.themeCfg.DiffTheme != "" {
			args = append(args, "--diff-theme", m.themeCfg.DiffTheme)
		}
		args = append(args, "--", m.diffRange)
	default:
		treeMode := "changed"
		if m.showAllFiles {
			treeMode = "all"
		}
		args = []string{
			exe, "ui",
			"--repo", dir,
			"--scope", string(m.scope),
			"--tree", string(m.treeSide),
			"--tree-mode", treeMode,
		}
		if m.scope == snapshot.ScopeUncommitted && m.changesFilter != snapshot.ChangesAll {
			args = append(args, "--changes", string(m.changesFilter))
		}
		if m.scope == snapshot.ScopeBranch && m.branchBase != "" {
			args = append(args, "--base", m.branchBase)
		}
		if m.iconMode != "" {
			args = append(args, "--icons", m.iconMode)
		}
		if m.themeCfg.DiffTheme != "" {
			args = append(args, "--diff-theme", m.themeCfg.DiffTheme)
		}
	}
	return &tea.ProgramResume{
		Args: args,
		Dir:  dir,
	}
}

// View renders the translucent Bubble Tea v2 view.
func (m Model) View() tea.View {
	if m.width == 0 || m.height == 0 {
		v := tea.NewView("")
		v.AltScreen = true
		v.MouseMode = tea.MouseModeCellMotion
		v.ReportFocus = true
		v.ProgramResume = m.buildProgramResume()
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
	title := "rexlens"
	if name := sanitizeSingleLine(filepath.Base(m.repoDir)); name != "" && name != "." && name != "/" {
		title = "rexlens · " + name
	}
	if m.canComment() {
		if openCnt := m.openCommentCount(); openCnt > 0 {
			title += fmt.Sprintf(" (%d open)", openCnt)
		}
	}
	v.WindowTitle = title

	v.ProgramResume = m.buildProgramResume()
	if !m.quitting {
		switch {
		case m.sending:
			v.ProgramStatus = &tea.ProgramStatus{
				State:   tea.ProgramStateWorking,
				App:     "rexlens",
				Message: "Sending review to agent",
			}
			v.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
		case m.loading:
			v.ProgramStatus = &tea.ProgramStatus{
				State:   tea.ProgramStateWorking,
				App:     "rexlens",
				Message: "Loading git diff",
			}
			v.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
		case m.grepLoading:
			v.ProgramStatus = &tea.ProgramStatus{
				State:   tea.ProgramStateWorking,
				App:     "rexlens",
				Message: "Searching repository",
			}
			v.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
		case m.canReviewMark() && len(m.summary.Files) > 0:
			if rev := m.reviewedCount(); rev > 0 {
				pct := min(100, max(1, (rev*100)/len(m.summary.Files)))
				v.ProgressBar = tea.NewProgressBar(tea.ProgressBarDefault, pct)
			}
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

func (m Model) headerSegmentAtX(seg string, x int) bool {
	if seg == "" {
		return false
	}
	line1 := ansi.Strip(m.renderHeader())
	if nl := strings.IndexByte(line1, '\n'); nl >= 0 {
		line1 = line1[:nl]
	}
	idx := strings.Index(line1, seg)
	if idx < 0 {
		return false
	}
	startX := ansi.StringWidth(line1[:idx])
	endX := startX + ansi.StringWidth(seg)
	return x >= startX && x < endX
}

func (m Model) headerOpenBadgeAtX(x int) bool {
	if !m.canComment() {
		return false
	}
	openCnt := m.openCommentCount()
	if openCnt <= 0 {
		return false
	}
	return m.headerSegmentAtX(fmt.Sprintf("• %d open", openCnt), x)
}

func (m Model) headerChangesBadgeAtX(x int) bool {
	if m.reviewFile != "" || m.scope != snapshot.ScopeUncommitted || m.changesFilter == snapshot.ChangesAll {
		return false
	}
	return m.headerSegmentAtX("• "+string(m.changesFilter), x)
}

func (m Model) renderHeaderMeta(prefixWidth int, isStatic bool) string {
	sidebarShown := !isStatic && m.sidebarVisible()

	var baseCount string
	if !sidebarShown {
		baseCount = fmt.Sprintf("%d files", m.summary.TotalFiles)
	}

	var readOnlyOrOpen string
	if !isStatic && m.isReadOnlyScope() {
		readOnlyOrOpen = lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Render("[read-only]")
	} else if openCnt := m.openCommentCount(); openCnt > 0 {
		readOnlyOrOpen = lipgloss.NewStyle().
			Foreground(m.theme.StatusMod).
			Bold(true).
			Render(fmt.Sprintf("• %d open", openCnt))
	}

	var riskSeg string
	if m.riskFileCount > 0 {
		riskSeg = lipgloss.NewStyle().
			Foreground(m.theme.StatusDel).
			Bold(true).
			Render(fmt.Sprintf("• ! %d", m.riskFileCount))
	}

	var exportSeg string
	if m.exportFormat != "" {
		exportSeg = lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render("• export:" + m.exportFormat)
	}

	var colSeg string
	if (!m.wrapLines || m.isSplitActive()) && m.hScroll > 0 {
		colSeg = lipgloss.NewStyle().
			Foreground(m.theme.HunkHeader).
			Render(fmt.Sprintf("• col +%d", m.hScroll))
	}

	var truncSeg string
	if m.summary.Truncated {
		truncSeg = lipgloss.NewStyle().
			Foreground(m.theme.StatusMod).
			Bold(true).
			Render("• truncated")
	}

	var updatedSeg string
	if !isStatic && m.pendingUpdate {
		updatedSeg = lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render(fmt.Sprintf("• updated (%s)", m.keymap.Primary(actReload)))
	}

	used := prefixWidth
	reserve := func(seg string) {
		if seg == "" {
			return
		}
		if used > prefixWidth {
			used += 2
		}
		used += ansi.StringWidth(seg)
	}
	reserve(baseCount)
	reserve(readOnlyOrOpen)
	reserve(riskSeg)
	reserve(exportSeg)
	reserve(colSeg)
	reserve(truncSeg)
	reserve(updatedSeg)

	fits := func(seg string) string {
		if seg == "" {
			return ""
		}
		sep := 0
		if used > prefixWidth {
			sep = 2
		}
		w := ansi.StringWidth(seg) + sep
		if m.width > 0 && used+w > m.width {
			return ""
		}
		used += w
		return seg
	}

	var modeSeg string
	if !isStatic && m.isSplitActive() {
		modeSeg = fits(lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("[split]"))
	}

	diffSeg := fits(fmt.Sprintf(
		"%s %s",
		lipgloss.NewStyle().Foreground(m.theme.StatusAdd).Render(fmt.Sprintf("+%d", m.summary.TotalAdditions)),
		lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render(fmt.Sprintf("-%d", m.summary.TotalDeletions)),
	))

	var revSeg string
	if !sidebarShown && (isStatic || (!m.isReadOnlyScope() && m.canReviewMark())) {
		if rev := m.reviewedCount(); rev > 0 {
			revSeg = fits(lipgloss.NewStyle().
				Foreground(m.theme.StatusAdd).
				Bold(true).
				Render(fmt.Sprintf("• ✓ %d/%d", rev, len(m.summary.Files))))
		}
	}

	var labelSeg string
	showBranchLabel := m.scope == snapshot.ScopeBranch && (!sidebarShown || !m.sidebarHasBanner(m.contentHeight()))
	showChangesLabel := m.scope == snapshot.ScopeUncommitted && m.changesFilter != snapshot.ChangesAll
	if showChangesLabel {
		labelSeg = fits(lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render("• " + string(m.changesFilter)))
	} else if (isStatic || showBranchLabel) && m.summary.Label != "" {
		labelSeg = fits(lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Render("• " + sanitizeSingleLine(m.summary.Label)))
	}

	candidates := []string{
		modeSeg,
		baseCount,
		diffSeg,
		readOnlyOrOpen,
		revSeg,
		riskSeg,
		labelSeg,
		exportSeg,
		colSeg,
		truncSeg,
		updatedSeg,
	}
	parts := make([]string, 0, len(candidates))
	for _, s := range candidates {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "  ")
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

func (m Model) emptyScopeView(boxH int) string {
	var title, hints string
	switch m.scope {
	case snapshot.ScopeUncommitted:
		switch m.changesFilter {
		case snapshot.ChangesStaged:
			title = "  No staged changes"
			hints = joinEnabledHints(
				footerHintPart{m.keymap.IsEnabled(actCycleChangesFilter), m.keymap.Primary(actCycleChangesFilter) + " switch to unstaged/all"},
				footerHintPart{m.keymap.IsEnabled(actScopeCommits), m.keymap.Primary(actScopeCommits) + ":Commits"},
				footerHintPart{m.keymap.IsEnabled(actScopeBranch), m.keymap.Primary(actScopeBranch) + ":Branch"},
			)
		case snapshot.ChangesUnstaged:
			title = "  No unstaged changes"
			hints = joinEnabledHints(
				footerHintPart{m.keymap.IsEnabled(actCycleChangesFilter), m.keymap.Primary(actCycleChangesFilter) + " show all changes"},
				footerHintPart{m.keymap.IsEnabled(actScopeCommits), m.keymap.Primary(actScopeCommits) + ":Commits"},
				footerHintPart{m.keymap.IsEnabled(actScopeBranch), m.keymap.Primary(actScopeBranch) + ":Branch"},
			)
		default:
			title = "  Working tree clean — no uncommitted changes"
			hints = joinEnabledHints(
				footerHintPart{m.keymap.IsEnabled(actScopeCommits), m.keymap.Primary(actScopeCommits) + ":Commits"},
				footerHintPart{m.keymap.IsEnabled(actScopeBranch), m.keymap.Primary(actScopeBranch) + ":Branch"},
				footerHintPart{m.canToggleAllFiles() && m.keymap.IsEnabled(actToggleAllFiles), m.keymap.Primary(actToggleAllFiles) + " full repo"},
			)
		}
	case snapshot.ScopeBranch:
		title = "  No differences against base branch"
		hints = joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actCommandPalette), m.keymap.Primary(actCommandPalette) + " pick base"},
			footerHintPart{m.keymap.IsEnabled(actScopeChanges), m.keymap.Primary(actScopeChanges) + ":Changes"},
			footerHintPart{m.keymap.IsEnabled(actScopeCommits), m.keymap.Primary(actScopeCommits) + ":Commits"},
		)
	case snapshot.ScopeCommit:
		title = "  No changed files in this commit"
		histHint := m.keymap.PairSlash(actPrevHistory, actNextHistory)
		hints = joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actPrevHistory) || m.keymap.IsEnabled(actNextHistory), histHint + " step commit"},
			footerHintPart{m.keymap.IsEnabled(actScopeChanges), m.keymap.Primary(actScopeChanges) + ":Changes"},
		)
	case snapshot.ScopeLastTurn:
		title = "  No file changes in this turn"
		histHint := m.keymap.PairSlash(actPrevHistory, actNextHistory)
		hints = joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actPrevHistory) || m.keymap.IsEnabled(actNextHistory), histHint + " step turn"},
			footerHintPart{m.keymap.IsEnabled(actScopeChanges), m.keymap.Primary(actScopeChanges) + ":Changes"},
		)
	default:
		title = "  No file changes in diff"
		hints = joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actHelp), m.keymap.Primary(actHelp) + " help"},
			footerHintPart{m.keymap.IsEnabled(actQuit), m.keymap.Primary(actQuit) + " quit"},
		)
	}
	content := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(title)
	if hints != "" {
		content += "\n" + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  "+hints)
	}
	return lipgloss.NewStyle().Height(boxH).Render(content)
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
		return m.emptyScopeView(boxH)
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
	var rect modalRect
	var modal string
	var cursor *tea.Cursor
	switch m.mode {
	case modeHelp:
		rect = m.modalBoxRect(modalHelp, h)
		modal = m.renderHelpOverlay(rect)
	case modeBranchPicker:
		rect = m.modalBoxRect(modalBranchPicker, h)
		modal, cursor = m.renderBranchPickerOverlay(rect)
	case modePalette:
		rect = m.modalBoxRect(modalPalette, h)
		modal, cursor = m.renderPaletteOverlay(rect)
	case modeCommentsList:
		rect = m.modalBoxRect(modalComments, h)
		modal = m.renderCommentsOverlayRect(rect)
	case modeGrep:
		rect = m.modalBoxRect(modalGrep, h)
		modal, cursor = m.renderGrepOverlayRect(rect)
	case modeComment:
		if !m.isCompact() && (m.commentTarget != nil || m.commentEditID != "" || m.commentGeneral) {
			rect = m.modalBoxRect(modalComment, h)
			modal, cursor = m.renderCommentOverlay(rect)
		} else {
			return m.renderBaseBody(h, boxH), nil
		}
	default:
		return m.renderBaseBody(h, boxH), nil
	}
	if !rect.floating {
		return modal, cursor
	}
	return m.composeModalOverBase(m.renderBaseBody(h, boxH), modal, rect, boxH), cursor
}

func (m Model) renderDiffTopBorder(innerW int, borderColor color.Color) string {
	plainTop := func() string {
		return renderStyledSeg("╭"+strings.Repeat("─", innerW)+"╮", borderColor, nil, false, false)
	}
	if m.selectedPath == "" || innerW < 6 {
		return plainTop()
	}

	var rightTitle string
	if m.cursorRow >= 0 && m.cursorRow < len(m.rows) {
		if l := m.rowLineForAction(m.rows[m.cursorRow]); l != nil {
			ln := l.NewLine
			if ln == 0 {
				ln = l.OldLine
			}
			if ln > 0 {
				if len(m.rows) > m.contentHeight() && len(m.rows) > 1 {
					pct := (m.cursorRow * 100) / (len(m.rows) - 1)
					rightTitle = fmt.Sprintf("L%d · %d%%", ln, pct)
				} else {
					rightTitle = fmt.Sprintf("L%d", ln)
				}
			}
		}
	}

	var rightSeg string
	var rightW int
	if rightTitle != "" {
		w := ansi.StringWidth(rightTitle) + 3
		if innerW >= w+12 {
			rightSeg = renderStyledSeg(" "+rightTitle+" ", m.theme.TextMuted, nil, false, false) +
				renderStyledSeg("─", borderColor, nil, false, false)
			rightW = w
		}
	}

	leftMaxW := innerW - rightW - 4
	if leftMaxW < 1 {
		return plainTop()
	}

	pathText := sanitizeSingleLine(m.selectedPath)
	minPathCols := min(20, max(8, ansi.StringWidth(filepath.Base(pathText))))

	var badgeSegs []string
	badgeTotalW := 0
	if m.canReviewMark() && m.isFileReviewed(m.selectedPath) {
		revText := "[✓ reviewed]"
		if revW := ansi.StringWidth(revText); revW+1+minPathCols <= leftMaxW {
			badgeSegs = append(badgeSegs, renderStyledSeg(revText, m.theme.StatusAdd, nil, true, false))
			badgeTotalW += 1 + revW
		}
	}
	if m.fileRisks != nil {
		if risk, ok := m.fileRisks[m.selectedPath]; ok && risk.IsHighSignal() {
			riskFg := m.theme.StatusMod
			if risk.Level == snapshot.RiskSecret || risk.Level == snapshot.RiskTestDel {
				riskFg = m.theme.StatusDel
			}
			riskText := "[! " + risk.Summary() + "]"
			if riskW := ansi.StringWidth(riskText); badgeTotalW+1+riskW+minPathCols <= leftMaxW {
				badgeSegs = append(badgeSegs, renderStyledSeg(riskText, riskFg, nil, true, false))
				badgeTotalW += 1 + riskW
			}
		}
	}

	pathBudget := max(1, leftMaxW-badgeTotalW)
	if ansi.StringWidth(pathText) > pathBudget {
		if lastSlash := strings.LastIndex(pathText, "/"); lastSlash > 0 && lastSlash < len(pathText)-1 {
			parent := pathText[:lastSlash+1]
			leaf := pathText[lastSlash+1:]
			leafW := ansi.StringWidth(leaf)
			switch {
			case leafW+4 <= pathBudget:
				pathText = truncatePathPrefixLeft(parent, pathBudget-leafW) + leaf
			case leafW <= pathBudget:
				pathText = ansi.Truncate(pathText, pathBudget, "…")
			default:
				pathText = ansi.Truncate(leaf, pathBudget, "…")
			}
		}
		if ansi.StringWidth(pathText) > pathBudget {
			pathText = ansi.Truncate(pathText, pathBudget, "…")
		}
	}

	isFocused := m.focused && (m.activePane == focusDiff || !m.sidebarVisible())
	pathFg := m.theme.TextMuted
	if isFocused {
		pathFg = m.theme.Accent
	} else if m.focused {
		pathFg = m.theme.TextPrimary
	}

	leftInner := renderStyledSeg(pathText, pathFg, nil, isFocused, false)
	for _, b := range badgeSegs {
		leftInner += " " + b
	}
	leftBlock := renderStyledSeg("─", borderColor, nil, false, false) + " " + leftInner + " "
	usedW := ansi.StringWidth(leftBlock) + rightW
	if usedW > innerW {
		return plainTop()
	}

	fillW := innerW - usedW
	middle := leftBlock + renderStyledSeg(strings.Repeat("─", fillW), borderColor, nil, false, false) + rightSeg
	return renderStyledSeg("╭", borderColor, nil, false, false) +
		middle +
		renderStyledSeg("╮", borderColor, nil, false, false)
}

func (m Model) renderDiffPane(h int) string {
	m.syncRowCache()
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
		compactRowW := max(1, m.width-1)
		lines := make([]string, 0, h)
		for i := start; i < end; i++ {
			isSelected := m.visualMode && i >= selLo && i <= selHi
			lines = append(lines, rowPrefix(i, isSelected)+m.renderCachedRowText(i, m.rows[i], isSelected, compactRowW, false))
		}
		for len(lines) < h {
			lines = append(lines, "")
		}
		divider := lipgloss.NewStyle().
			Foreground(borderColor).
			Render(strings.Repeat("─", max(1, m.width)))
		return divider + "\n" + strings.Join(lines, "\n")
	}

	innerW := max(8, w-2)
	rowW := max(1, innerW-1)
	borderV := renderStyledSeg("│", borderColor, nil, false, false)
	blankRow := borderV + strings.Repeat(" ", innerW) + borderV

	var sb strings.Builder
	sb.Grow((h + 2) * (w + 24))
	sb.WriteString(m.renderDiffTopBorder(innerW, borderColor))
	sb.WriteByte('\n')

	for rowIdx := 0; rowIdx < h; rowIdx++ {
		i := start + rowIdx
		if i < end {
			isSelected := m.visualMode && i >= selLo && i <= selHi
			sb.WriteString(borderV)
			sb.WriteString(rowPrefix(i, isSelected))
			sb.WriteString(m.renderCachedRowText(i, m.rows[i], isSelected, rowW, true))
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
	if norm == comments.KindNote {
		kinds = append(kinds, comments.KindNote)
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
	if strings.ContainsAny(query, "\r\n") {
		query = strings.Map(func(r rune) rune {
			if r == '\n' || r == '\r' {
				return ' '
			}
			return r
		}, query)
	}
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
	if m.mode == modeSearch {
		prompt := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(" Find > ")
		hint := "  [Enter search · Esc clear]"
		if strings.TrimSpace(m.searchQuery) != "" {
			if len(m.searchMatches) == 0 {
				hint = "  [0 matches · Esc clear]"
			} else {
				hint = fmt.Sprintf("  [%d/%d · ↑/↓ step · Enter jump · Esc clear]", m.searchMatchIdx+1, len(m.searchMatches))
			}
		}
		rendered, cursorX := m.renderPromptInput(prompt, hint, m.searchQuery, m.searchCursor)
		return rendered, cursorX, true
	}

	if m.mode == modeFilter {
		prompt := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(" Filter / ")
		hint := "  [Enter open · ↑/↓ select · Esc cancel]"
		if m.filterPersistent {
			hint = "  [Enter keep filter · ↑/↓ select · Esc clear]"
		}
		rendered, cursorX := m.renderPromptInput(prompt, hint, m.filterQuery, m.filterCursor)
		return rendered, cursorX, true
	}

	if m.mode == modeComment && (m.commentTarget != nil || m.commentEditID != "" || m.commentGeneral) {
		if !m.isCompact() {
			hint := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(" Comment — Tab/click type · Enter save · Shift+Enter newline · Esc cancel")
			return ansi.Truncate(hint, m.width, "…"), 0, false
		}
		promptLabel := m.commentComposerTitle(false)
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
		codeLines := len(m.selectedDiffLines())
		lineWord := "lines"
		if codeLines == 1 {
			lineWord = "line"
		}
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
			Render(fmt.Sprintf(" VISUAL%s · %d %s ", sideLabel, codeLines, lineWord))
		hintText := "  " + joinEnabledHints(
			footerHintPart{m.canSendToAgent() && m.keymap.IsEnabled(actVisualSend), m.keymap.Primary(actVisualSend) + " send to agent"},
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

	fileInfo := " "
	var reviewedBadge, riskBadge string
	if m.isCompact() {
		fileInfo = ""
		if m.selectedPath != "" {
			fileInfo = fmt.Sprintf(" %s  ", sanitizeSingleLine(m.selectedPath))
		}
		if m.selectedPath != "" && m.canReviewMark() && m.isFileReviewed(m.selectedPath) {
			reviewedBadge = lipgloss.NewStyle().
				Foreground(m.theme.StatusAdd).
				Bold(true).
				Render("[✓ reviewed]  ")
		}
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
	case m.inSidebar():
		keys = joinEnabledHints(
			footerHintPart{m.isReadOnlyScope(), "read-only"},
			footerHintPart{m.keymap.IsEnabled(actLeft) || m.keymap.IsEnabled(actRight), m.keymap.PairSlash(actLeft, actRight) + " fold/open"},
			footerHintPart{m.keymap.IsEnabled(actSearch), m.keymap.Primary(actSearch) + " filter"},
			footerHintPart{m.keymap.IsEnabled(actHelp), m.keymap.Primary(actHelp) + " help"},
		)
	case !m.inSidebar() && m.canComment() && m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].isComment:
		keys = joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actEdit), m.keymap.Primary(actEdit) + " edit"},
			footerHintPart{m.keymap.IsEnabled(actToggleCommentStatus), m.keymap.Primary(actToggleCommentStatus) + " toggle"},
			footerHintPart{m.keymap.IsEnabled(actDeleteComment), m.keymap.Primary(actDeleteComment) + " del"},
			footerHintPart{m.keymap.IsEnabled(actCommentsPanel), m.keymap.Primary(actCommentsPanel) + " comments"},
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
