package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

type jumpPoint struct {
	path string
	line int
}

type cursorAnchor struct {
	path       string
	hadChanges bool
	relOffset  int
	hasLine    bool
	lineKind   snapshot.LineKind
	oldLine    int
	newLine    int
}

func (m Model) captureCursorAnchor() cursorAnchor {
	a := cursorAnchor{
		path:       m.selectedPath,
		hadChanges: len(m.summary.Files) > 0,
		relOffset:  max(0, m.cursorRow-m.diffScroll),
	}
	if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].line != nil {
		l := m.rows[m.cursorRow].line
		a.hasLine = true
		a.lineKind = l.Kind
		a.oldLine = l.OldLine
		a.newLine = l.NewLine
	}
	return a
}

func (m *Model) restoreCursorAnchor(a cursorAnchor) {
	if !a.hadChanges && len(m.summary.Files) > 0 && a.path != m.selectedPath {
		m.jumpToFirstChange()
		return
	}
	if m.selectedPath != a.path {
		m.jumpToFirstChange()
		return
	}
	if !a.hasLine || len(m.rows) == 0 {
		m.clampCursor()
		return
	}

	matchedIdx := -1
	for i, r := range m.rows {
		if r.line == nil {
			continue
		}
		if a.newLine > 0 && r.line.NewLine == a.newLine {
			matchedIdx = i
			break
		}
		if a.lineKind == snapshot.LineDel && a.oldLine > 0 && r.line.Kind == snapshot.LineDel && r.line.OldLine == a.oldLine {
			matchedIdx = i
			break
		}
	}
	if matchedIdx >= 0 {
		m.cursorRow = matchedIdx
		m.diffScroll = max(0, matchedIdx-a.relOffset)
		if maxS := m.maxDiffScroll(); m.diffScroll > maxS {
			m.diffScroll = maxS
		}
	}
	m.clampCursor()
}

func (m *Model) clearVisualSelection() {
	m.visualMode = false
	m.mouseDragging = false
	m.splitSelectLeft = false
}

func (m *Model) selectChangedFile(idx int, path string) tea.Cmd {
	m.clearVisualSelection()
	m.pendingJumpLine = 0
	m.hScroll = 0
	m.selectedIdx = idx
	m.selectedPath = path
	m.diffScroll = 0
	m.cursorRow = 0
	m.rebuildDiffRows()
	m.jumpToFirstChange()
	return m.ensureActiveFilePreviewCmd()
}

func (m *Model) reconcileSelection() {
	if m.reviewFile != "" {
		m.selectedIdx = -1
		m.selectedPath = m.reviewFile
		return
	}
	showAll := m.effectiveShowAllFiles()
	if m.selectedPath != "" {
		for i, f := range m.summary.Files {
			if f.Path == m.selectedPath || (f.OldPath != "" && f.OldPath == m.selectedPath) {
				m.selectedIdx = i
				m.selectedPath = f.Path
				return
			}
		}
		// Keep unchanged file selected if it still exists in AllFiles.
		if showAll {
			for _, p := range m.summary.AllFiles {
				if p == m.selectedPath {
					m.selectedIdx = -1
					return
				}
			}
		}
	}

	if len(m.summary.Files) > 0 {
		m.selectedIdx = 0
		m.selectedPath = m.summary.Files[0].Path
		return
	}

	m.selectedIdx = -1
	if showAll && len(m.summary.AllFiles) > 0 {
		m.selectedPath = m.summary.AllFiles[0]
		return
	}
	m.selectedPath = ""
}

func (m *Model) rebuildTree() {
	switch m.scope {
	case snapshot.ScopeLastTurn:
		m.treeRows = buildTurnTreeRows(m.turns, m.turnIdx, m.summary.Files, m.turnExpanded, m.filterQuery)
	case snapshot.ScopeCommit:
		m.treeRows = buildCommitTreeRows(m.commits, m.commitIdx, m.summary.Files, m.commitExpanded, m.filterQuery)
	default:
		var hidePath func(string) bool
		if m.hideReviewed && m.canReviewMark() {
			hidePath = m.isFileReviewed
		}
		if m.treeSortMode != TreeSortPath && m.canSortTree() {
			m.treeRows = buildSortedFileRows(m.summary.Files, m.treeSortMode, m.fileRisks, m.filterQuery, hidePath)
		} else {
			m.treeRows = buildTreeRowsFiltered(m.summary.Files, m.summary.AllFiles, m.effectiveShowAllFiles(), m.dirExpanded, m.filterQuery, hidePath)
		}
	}
	if m.treeCursor >= len(m.treeRows) {
		m.treeCursor = max(0, len(m.treeRows)-1)
	}
	m.ensureTreeVisible()
}

func (m *Model) activateTreeRow(idx int) tea.Cmd {
	if idx < 0 || idx >= len(m.treeRows) {
		return nil
	}
	row := m.treeRows[idx]

	if row.groupKind == "turn" {
		if row.groupIdx < 0 || row.groupIdx >= len(m.turns) {
			return nil
		}
		turnNum := m.turns[row.groupIdx].Index
		if row.groupIdx == m.turnIdx {
			m.turnExpanded[turnNum] = !row.expanded
			m.rebuildTree()
			return nil
		}
		m.clearVisualSelection()
		m.turnIdx = row.groupIdx
		if row.groupIdx == len(m.turns)-1 {
			m.selectedTurnNumber = 0
		} else {
			m.selectedTurnNumber = turnNum
		}
		m.turnExpanded[turnNum] = true
		m.loading = true
		return m.reloadCmd(false)
	}

	if row.groupKind == "commit" {
		if row.groupIdx < 0 || row.groupIdx >= len(m.commits) {
			return nil
		}
		hash := m.commits[row.groupIdx].Hash
		if row.groupIdx == m.commitIdx {
			m.commitExpanded[hash] = !row.expanded
			m.rebuildTree()
			return nil
		}
		m.clearVisualSelection()
		m.commitIdx = row.groupIdx
		m.selectedCommitHash = hash
		m.commitExpanded[hash] = true
		m.loading = true
		return m.reloadCmd(false)
	}

	if row.isDir {
		m.dirExpanded[row.path] = !row.expanded
		m.rebuildTree()
		return nil
	}
	if row.path != m.selectedPath || row.fileIdx != m.selectedIdx {
		return m.selectChangedFile(row.fileIdx, row.path)
	}
	return nil
}

func (m *Model) syncTreeCursorToSelected() {
	for i, r := range m.treeRows {
		if !r.isDir && r.path == m.selectedPath && r.fileIdx == m.selectedIdx {
			m.treeCursor = i
			m.ensureTreeVisible()
			return
		}
	}
}

func (m *Model) pushJumpPoint() {
	if m.selectedPath == "" {
		return
	}
	lineNo := 1
	if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].line != nil {
		if l := m.rows[m.cursorRow].line.NewLine; l > 0 {
			lineNo = l
		} else if l := m.rows[m.cursorRow].line.OldLine; l > 0 {
			lineNo = l
		}
	}
	m.jumpStack = append(m.jumpStack, jumpPoint{path: m.selectedPath, line: lineNo})
	if len(m.jumpStack) > 50 {
		m.jumpStack = m.jumpStack[len(m.jumpStack)-50:]
	}
}

func (m *Model) openFileAtLine(relPath string, lineNo int) tea.Cmd {
	if relPath != m.reviewFile {
		if _, err := snapshot.ValidateRelPath(relPath); err != nil {
			m.statusMsg = "Invalid repository-relative path"
			return nil
		}
	}
	foundIdx := -1
	for i, f := range m.summary.Files {
		if f.Path == relPath {
			foundIdx = i
			break
		}
	}
	m.clearVisualSelection()
	m.hScroll = 0
	m.selectedIdx = foundIdx
	m.selectedPath = relPath
	m.activePane = focusDiff
	m.syncTreeCursorToSelected()
	m.rebuildDiffRows()
	m.jumpToLineNumber(lineNo)
	cmd := m.ensureActiveFilePreviewCmd()
	if cmd != nil {
		m.pendingJumpLine = lineNo
	} else {
		m.pendingJumpLine = 0
	}
	return cmd
}

func (m *Model) jumpToLineNumber(lineNo int) {
	for i, r := range m.rows {
		if r.line != nil && (r.line.NewLine == lineNo || (r.line.NewLine == 0 && r.line.OldLine == lineNo)) {
			m.cursorRow = i
			m.diffScroll = max(0, i-4)
			m.clampCursor()
			return
		}
	}
	m.cursorRow = 0
	m.diffScroll = 0
	m.clampCursor()
}

func (m Model) switchScope(scope snapshot.Scope) (tea.Model, tea.Cmd) {
	if m.scope == scope {
		return m, nil
	}
	if m.reviewedFiles != nil {
		if m.reviewedByScope == nil {
			m.reviewedByScope = map[snapshot.Scope]map[string]string{}
		}
		m.reviewedByScope[m.scope] = m.reviewedFiles
	}
	m.clearVisualSelection()
	m.pendingJumpLine = 0
	m.hScroll = 0
	m.scope = scope
	m.reviewedFiles = m.ensureScopeReviewedMap(scope)
	m.recomputeDerivedCaches()
	m.loading = true
	m.statusMsg = ""
	if scope == snapshot.ScopeLastTurn && len(m.turns) > 0 {
		m.turnIdx = len(m.turns) - 1
		m.selectedTurnNumber = 0
	}
	return m, m.reloadCmd(false)
}

func (m Model) stepHistory(delta int) (tea.Model, tea.Cmd) {
	switch m.scope {
	case snapshot.ScopeLastTurn:
		if len(m.turns) <= 1 {
			m.statusMsg = "No earlier turns recorded yet"
			return m, nil
		}
		next := m.turnIdx + delta
		if next < 0 {
			next = 0
		}
		if next >= len(m.turns) {
			next = len(m.turns) - 1
		}
		if next == m.turnIdx {
			return m, nil
		}
		m.clearVisualSelection()
		m.turnIdx = next
		if next == len(m.turns)-1 {
			m.selectedTurnNumber = 0
		} else {
			m.selectedTurnNumber = m.turns[next].Index
		}
		m.loading = true
		return m, m.reloadCmd(false)
	case snapshot.ScopeCommit:
		if len(m.commits) <= 1 {
			return m, nil
		}
		// In commits list (newest first at index 0): ',' goes older (+1), '.' goes newer (-1).
		next := m.commitIdx - delta
		if next < 0 {
			next = 0
		}
		if next >= len(m.commits) {
			next = len(m.commits) - 1
		}
		if next == m.commitIdx {
			return m, nil
		}
		m.clearVisualSelection()
		m.commitIdx = next
		m.selectedCommitHash = m.commits[next].Hash
		m.loading = true
		return m, m.reloadCmd(false)
	default:
		return m, nil
	}
}

func (m *Model) moveTreeCursor(delta int) {
	if len(m.treeRows) == 0 {
		return
	}
	next := m.treeCursor + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.treeRows) {
		next = len(m.treeRows) - 1
	}
	m.treeCursor = next
	m.ensureTreeVisible()
}

func (m Model) defaultCommentsCursor(items []comments.Comment) int {
	if len(items) == 0 {
		return 0
	}
	if m.selectedPath != "" {
		curLine := 0
		if m.cursorRow >= 0 && m.cursorRow < len(m.rows) {
			if l := m.rowLineForAction(m.rows[m.cursorRow]); l != nil {
				if l.NewLine > 0 {
					curLine = l.NewLine
				} else if l.OldLine > 0 {
					curLine = l.OldLine
				}
			}
		}
		bestIdx := -1
		bestDist := 1 << 30
		for i, c := range items {
			if c.Path != m.selectedPath {
				continue
			}
			if curLine <= 0 {
				return i
			}
			dist := curLine - c.StartLine
			if dist < 0 {
				dist = -dist
			}
			if bestIdx < 0 || dist < bestDist {
				bestIdx = i
				bestDist = dist
			}
		}
		if bestIdx >= 0 {
			return bestIdx
		}
	}
	return clampIndex(m.commentsCursor, len(items))
}

func (m Model) visibleChangedFileIndices() []int {
	if len(m.summary.Files) == 0 {
		return nil
	}
	if (!m.hideReviewed || !m.canReviewMark()) && (m.treeSortMode == TreeSortPath || !m.canSortTree()) && strings.TrimSpace(m.filterQuery) == "" {
		order := make([]int, len(m.summary.Files))
		for i := range order {
			order[i] = i
		}
		return order
	}
	seen := make([]bool, len(m.summary.Files))
	order := make([]int, 0, len(m.summary.Files))
	for _, r := range m.treeRows {
		if !r.isDir && r.groupKind == "" && r.fileIdx >= 0 && r.fileIdx < len(m.summary.Files) && !seen[r.fileIdx] {
			seen[r.fileIdx] = true
			order = append(order, r.fileIdx)
		}
	}
	if len(order) > 0 {
		return order
	}
	for i, f := range m.summary.Files {
		if m.hideReviewed && m.canReviewMark() && m.isFileReviewed(f.Path) {
			continue
		}
		order = append(order, i)
	}
	return order
}

func (m *Model) moveFileSelection(delta int) tea.Cmd {
	order := m.visibleChangedFileIndices()
	if len(order) == 0 {
		return nil
	}
	pos := slices.Index(order, m.selectedIdx)
	var next int
	if pos < 0 {
		if delta > 0 {
			next = order[0]
		} else {
			next = order[len(order)-1]
		}
	} else {
		nextPos := clampIndex(pos+delta, len(order))
		next = order[nextPos]
	}
	if next == m.selectedIdx {
		return nil
	}
	cmd := m.selectChangedFile(next, m.summary.Files[next].Path)
	m.syncTreeCursorToSelected()
	return cmd
}

func (m *Model) scrollDiffViewport(delta int) {
	if len(m.rows) == 0 {
		return
	}
	m.diffScroll += delta
	if m.diffScroll < 0 {
		m.diffScroll = 0
	}
	if maxS := m.maxDiffScroll(); m.diffScroll > maxS {
		m.diffScroll = maxS
	}
	if !m.visualMode {
		h := m.contentHeight()
		if m.cursorRow < m.diffScroll {
			m.cursorRow = m.diffScroll
		} else if h > 0 && m.cursorRow >= m.diffScroll+h {
			m.cursorRow = min(len(m.rows)-1, m.diffScroll+h-1)
		}
	}
}

func (m *Model) ensureTreeVisible() {
	h := m.contentHeight()
	if m.sidebarHasBanner(h) {
		h--
	}
	if h <= 0 {
		return
	}
	if m.treeCursor < m.fileScroll {
		m.fileScroll = m.treeCursor
	}
	if m.treeCursor >= m.fileScroll+h {
		m.fileScroll = m.treeCursor - h + 1
	}
}

func (m *Model) moveCursor(delta int) {
	if len(m.rows) == 0 {
		return
	}
	m.cursorRow += delta
	m.clampCursor()
}

func (m *Model) clampCursor() {
	if len(m.rows) == 0 {
		m.cursorRow = 0
		m.diffScroll = 0
		return
	}
	if m.cursorRow < 0 {
		m.cursorRow = 0
	}
	if m.cursorRow >= len(m.rows) {
		m.cursorRow = len(m.rows) - 1
	}
	h := m.contentHeight()
	if m.cursorRow < m.diffScroll {
		m.diffScroll = m.cursorRow
	}
	if m.cursorRow >= m.diffScroll+h {
		m.diffScroll = m.cursorRow - h + 1
	}
	if maxS := m.maxDiffScroll(); m.diffScroll > maxS {
		m.diffScroll = maxS
	}
}

func (m *Model) jumpToFirstChange() {
	for i, r := range m.rows {
		if r.isHunk {
			m.cursorRow = i
			m.diffScroll = max(0, i-3)
			m.clampCursor()
			return
		}
	}
	m.clampCursor()
}

func (m *Model) jumpHunk(dir int) {
	if len(m.rows) == 0 {
		return
	}
	stops := make([]int, 0, 8)
	for i, r := range m.rows {
		if r.isHunk {
			stops = append(stops, i)
		}
	}
	if len(stops) == 0 {
		m.statusMsg = "No changes in current file"
		return
	}

	pos := -1
	wrapped := false
	if dir > 0 {
		for idx, row := range stops {
			if row > m.cursorRow {
				pos = idx
				break
			}
		}
		if pos < 0 {
			pos = 0
			wrapped = len(stops) > 1
		}
	} else {
		for idx := len(stops) - 1; idx >= 0; idx-- {
			if stops[idx] < m.cursorRow {
				pos = idx
				break
			}
		}
		if pos < 0 {
			pos = len(stops) - 1
			wrapped = len(stops) > 1
		}
	}

	m.cursorRow = stops[pos]
	contextAbove := min(4, max(1, m.contentHeight()/4))
	m.diffScroll = max(0, m.cursorRow-contextAbove)
	m.clampCursor()

	switch {
	case wrapped && dir > 0:
		m.statusMsg = fmt.Sprintf("Change %d/%d (wrapped to top)", pos+1, len(stops))
	case wrapped && dir < 0:
		m.statusMsg = fmt.Sprintf("Change %d/%d (wrapped to bottom)", pos+1, len(stops))
	default:
		m.statusMsg = fmt.Sprintf("Change %d/%d", pos+1, len(stops))
	}
}

func (m Model) handleTreeExpandKey(act KeyAction) (tea.Model, tea.Cmd) {
	if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor < len(m.treeRows) {
		row := m.treeRows[m.treeCursor]
		if act == actLeft {
			switch {
			case row.groupKind == "turn" && row.expanded:
				if row.groupIdx >= 0 && row.groupIdx < len(m.turns) {
					m.turnExpanded[m.turns[row.groupIdx].Index] = false
				}
				m.rebuildTree()
			case row.groupKind == "commit" && row.expanded:
				if row.groupIdx >= 0 && row.groupIdx < len(m.commits) {
					m.commitExpanded[m.commits[row.groupIdx].Hash] = false
				}
				m.rebuildTree()
			case row.isDir && row.groupKind == "" && row.expanded:
				m.dirExpanded[row.path] = false
				m.rebuildTree()
			default:
				if row.depth > 0 {
					for i := m.treeCursor - 1; i >= 0; i-- {
						if m.treeRows[i].depth < row.depth {
							m.treeCursor = i
							m.ensureTreeVisible()
							break
						}
					}
				}
			}
			return m, nil
		}

		switch {
		case row.groupKind == "turn":
			if row.groupIdx != m.turnIdx {
				return m, m.activateTreeRow(m.treeCursor)
			}
			if !row.expanded {
				if row.groupIdx >= 0 && row.groupIdx < len(m.turns) {
					m.turnExpanded[m.turns[row.groupIdx].Index] = true
				}
				m.rebuildTree()
			} else if m.treeCursor+1 < len(m.treeRows) && m.treeRows[m.treeCursor+1].depth > row.depth {
				m.treeCursor++
				m.ensureTreeVisible()
			}
		case row.groupKind == "commit":
			if row.groupIdx != m.commitIdx {
				return m, m.activateTreeRow(m.treeCursor)
			}
			if !row.expanded {
				if row.groupIdx >= 0 && row.groupIdx < len(m.commits) {
					m.commitExpanded[m.commits[row.groupIdx].Hash] = true
				}
				m.rebuildTree()
			} else if m.treeCursor+1 < len(m.treeRows) && m.treeRows[m.treeCursor+1].depth > row.depth {
				m.treeCursor++
				m.ensureTreeVisible()
			}
		case row.isDir && row.groupKind == "":
			if !row.expanded {
				m.dirExpanded[row.path] = true
				m.rebuildTree()
			} else if m.treeCursor+1 < len(m.treeRows) && m.treeRows[m.treeCursor+1].depth > row.depth {
				m.treeCursor++
				m.ensureTreeVisible()
			}
		default:
			cmd := m.activateTreeRow(m.treeCursor)
			m.activePane = focusDiff
			return m, cmd
		}
		return m, nil
	}

	if act == actLeft {
		switch {
		case m.isSplitActive() && m.visualMode:
			m.splitSelectLeft = true
		case (!m.wrapLines || m.isSplitActive()) && m.hScroll > 0:
			m.hScroll = max(0, m.hScroll-8)
		}
		return m, nil
	}

	switch {
	case m.isSplitActive() && m.visualMode:
		m.splitSelectLeft = false
	case !m.wrapLines || m.isSplitActive():
		m.hScroll += 8
	}
	return m, nil
}

func (m Model) maxDiffScroll() int {
	h := m.contentHeight()
	if len(m.rows) <= h {
		return 0
	}
	return len(m.rows) - h
}

func (m Model) isCompact() bool {
	return m.width < 68 || m.height < 22
}

func (m Model) sidebarVisible() bool {
	return m.showSidebar && !m.isCompact()
}

func (m Model) isPointInSidebar(x int) bool {
	if !m.sidebarVisible() {
		return false
	}
	if m.treeSide == TreeRight {
		return x >= m.diffWidth()
	}
	return x < m.sidebarWidth()
}

func (m Model) isPointInSplitLeft(x int) bool {
	diffX := x
	if m.sidebarVisible() && m.treeSide == TreeLeft {
		diffX -= m.sidebarWidth()
	}
	leftInset := 2
	if m.isCompact() {
		leftInset = 1
	}
	innerWidth := m.diffInnerWidth()
	colW := max(10, (innerWidth-3)/2)
	return diffX-leftInset < colW
}

func (m Model) sidebarWidth() int {
	if !m.sidebarVisible() {
		return 0
	}
	w := (m.width * 21) / 100
	minW := 22
	if m.width < 80 {
		minW = 20
	}
	if w < minW {
		w = minW
	}
	if w > 34 {
		w = 34
	}
	return w
}

func (m Model) diffWidth() int {
	w := m.width - m.sidebarWidth()
	if w < 20 {
		return 20
	}
	return w
}

func (m Model) contentHeight() int {
	// Compact mode drops the rounded box borders (reclaiming 2 vertical rows for code).
	reserved := 5
	if m.isCompact() {
		reserved = 3
	}
	h := m.height - reserved
	if h < 1 {
		return 1
	}
	return h
}
