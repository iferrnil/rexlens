package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexeditor/internal/comments"
	"github.com/lang/rexeditor/internal/snapshot"
)

func (m Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.filterMode = false
		m.filterQuery = ""
		m.filterCursor = 0
		m.rebuildTree()
		return m, nil
	case "enter":
		m.filterMode = false
		return m, nil
	}
	if editTextCursor(&m.filterQuery, &m.filterCursor, msg) {
		m.rebuildTree()
	}
	return m, nil
}

func (m Model) filteredOutlineSymbols() []SymbolItem {
	q := strings.ToLower(strings.TrimSpace(m.outlineQuery))
	if q == "" {
		return m.outlineSymbols
	}
	out := make([]SymbolItem, 0, len(m.outlineSymbols))
	for _, s := range m.outlineSymbols {
		if fuzzyMatch(strings.ToLower(s.Name), q) {
			out = append(out, s)
		}
	}
	return out
}

func (m Model) handleOutlineKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	items := m.filteredOutlineSymbols()
	switch msg.String() {
	case "esc":
		m.outlineMode = false
		m.outlineQuery = ""
		m.outlineCursorPos = 0
		return m, nil
	case "up", "ctrl+p":
		if m.outlineCursor > 0 {
			m.outlineCursor--
		}
		return m, nil
	case "down", "ctrl+n":
		if m.outlineCursor < len(items)-1 {
			m.outlineCursor++
		}
		return m, nil
	case "enter":
		m.outlineMode = false
		m.outlineQuery = ""
		m.outlineCursorPos = 0
		if m.outlineCursor >= 0 && m.outlineCursor < len(items) {
			m.pushJumpPoint()
			m.jumpToLineNumber(items[m.outlineCursor].Line)
		}
		return m, nil
	}
	if editTextCursor(&m.outlineQuery, &m.outlineCursorPos, msg) {
		m.outlineCursor = 0
	}
	return m, nil
}

func (m Model) handleGrepKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "esc" {
		m.grepMode = false
		m.grepInputFocused = false
		return m, nil
	}
	if key == "tab" {
		m.grepInputFocused = !m.grepInputFocused
		return m, nil
	}

	if m.grepInputFocused {
		if key == "enter" {
			q := strings.TrimSpace(m.grepQuery)
			if q == "" {
				return m, nil
			}
			repoDir := m.repoDir
			return m, func() tea.Msg {
				hits, err := searchRepo(context.Background(), repoDir, q)
				return globalSearchMsg{query: q, hits: hits, err: err}
			}
		}
		editTextCursor(&m.grepQuery, &m.grepCursorPos, msg)
		return m, nil
	}

	switch key {
	case "j", "down":
		if m.grepCursor < len(m.grepHits)-1 {
			m.grepCursor++
		}
		return m, nil
	case "k", "up":
		if m.grepCursor > 0 {
			m.grepCursor--
		}
		return m, nil
	case "/":
		m.grepInputFocused = true
		return m, nil
	case "enter":
		if m.grepCursor >= 0 && m.grepCursor < len(m.grepHits) {
			hit := m.grepHits[m.grepCursor]
			m.grepMode = false
			m.pushJumpPoint()
			m.openFileAtLine(hit.Path, hit.Line)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) handleSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.searchMode = false
		m.searchQuery = ""
		m.searchCursor = 0
		m.searchMatches = nil
		m.searchMatchIdx = 0
		m.statusMsg = ""
		m.rebuildDiffRows()
		return m, nil
	case "enter":
		m.searchMode = false
		m.rebuildDiffRows()
		m.computeSearchMatches()
		if len(m.searchMatches) == 0 {
			m.statusMsg = fmt.Sprintf("No matches for %q", m.searchQuery)
			return m, nil
		}
		m.searchMatchIdx = 0
		m.cursorRow = m.searchMatches[0]
		m.clampCursor()
		m.statusMsg = fmt.Sprintf("Match 1/%d for %q (n/Enter next · N prev · Esc clear)", len(m.searchMatches), m.searchQuery)
		return m, nil
	}
	editTextCursor(&m.searchQuery, &m.searchCursor, msg)
	return m, nil
}

func (m *Model) computeSearchMatches() {
	m.searchMatches = []int{}
	q := strings.ToLower(strings.TrimSpace(m.searchQuery))
	if q == "" {
		return
	}
	for i, r := range m.rows {
		if r.line != nil && strings.Contains(strings.ToLower(r.line.Text), q) {
			m.searchMatches = append(m.searchMatches, i)
		}
	}
}

func (m *Model) jumpSearchMatch(delta int) {
	if len(m.searchMatches) == 0 {
		return
	}
	m.searchMatchIdx = (m.searchMatchIdx + delta + len(m.searchMatches)) % len(m.searchMatches)
	m.cursorRow = m.searchMatches[m.searchMatchIdx]
	m.clampCursor()
	m.statusMsg = fmt.Sprintf("Match %d/%d for %q (n/Enter next · N prev · Esc clear)", m.searchMatchIdx+1, len(m.searchMatches), m.searchQuery)
}

func (m Model) handleCommentKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "tab":
		m.commentKind = comments.NextKind(m.commentKind)
		return m, nil
	case "esc":
		m.commentMode = false
		m.commentGeneral = false
		m.commentEditID = ""
		m.commentKind = comments.KindIssue
		m.commentInput = ""
		m.commentCursor = 0
		m.commentTarget = nil
		m.commentEndLine = 0
		m.commentRangeSnippet = ""
		m.visualMode = false
		m.statusMsg = "Comment cancelled"
		return m, nil
	case "enter":
		body := strings.TrimSpace(m.commentInput)
		editID := m.commentEditID
		isGeneral := m.commentGeneral
		kind := comments.NormalizeKind(m.commentKind)
		target := m.commentTarget
		endLine := m.commentEndLine
		snippet := m.commentRangeSnippet
		m.commentMode = false
		m.commentGeneral = false
		m.commentEditID = ""
		m.commentKind = comments.KindIssue
		m.commentInput = ""
		m.commentCursor = 0
		m.commentTarget = nil
		m.commentEndLine = 0
		m.commentRangeSnippet = ""
		m.visualMode = false
		if body == "" {
			return m, nil
		}
		if editID != "" {
			return m, m.updateCommentBodyCmd(editID, kind, body)
		}
		if isGeneral {
			return m, m.saveGeneralCommentCmd(kind, body)
		}
		if target == nil {
			return m, nil
		}
		return m, m.saveCommentCmd(target, endLine, kind, snippet, body)
	}
	editTextCursor(&m.commentInput, &m.commentCursor, msg)
	return m, nil
}

func (m Model) filteredComments() []comments.Comment {
	if !m.commentsOpenOnly {
		return m.comments
	}
	out := make([]comments.Comment, 0, len(m.comments))
	for _, c := range m.comments {
		if c.Status == comments.StatusOpen {
			out = append(out, c)
		}
	}
	return out
}

func (m Model) handleCommentsListKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	items := m.filteredComments()
	switch msg.String() {
	case "esc", "m", "C", "q":
		m.commentsListMode = false
		return m, nil
	case "ctrl+c":
		return m, tea.Quit
	case "j", "down":
		if m.commentsCursor < len(items)-1 {
			m.commentsCursor++
		}
		return m, nil
	case "k", "up":
		if m.commentsCursor > 0 {
			m.commentsCursor--
		}
		return m, nil
	case "f":
		m.commentsOpenOnly = !m.commentsOpenOnly
		nextItems := m.filteredComments()
		if m.commentsCursor >= len(nextItems) {
			m.commentsCursor = max(0, len(nextItems)-1)
		}
		return m, nil
	case "tab":
		if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			c := items[m.commentsCursor]
			return m, m.updateCommentBodyCmd(c.ID, comments.NextKind(c.Kind), c.Body)
		}
		return m, nil
	case "y", "Y":
		return m.copyOpenCommentsMarkdown()
	case "s":
		return m.sendOpenCommentsToPane()
	case "a":
		return m.startGeneralComment()
	case "v":
		m.compactExport = !m.compactExport
		if m.compactExport {
			m.statusMsg = "Export mode: compact (no code snippets)"
		} else {
			m.statusMsg = "Export mode: full (with code snippets)"
		}
		return m, nil
	case "e":
		if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			return m.startEditComment(items[m.commentsCursor].ID)
		}
		return m, nil
	case "t":
		if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			return m, m.toggleCommentStatusByID(items[m.commentsCursor].ID)
		}
		return m, nil
	case "D":
		if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			return m, m.deleteCommentByID(items[m.commentsCursor].ID)
		}
		return m, nil
	case "x":
		return m, m.pruneCompletedCommentsCmd()
	case "enter":
		if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			c := items[m.commentsCursor]
			if c.Path == "" {
				m.statusMsg = "General comment has no file location — press e to edit or s to send"
				return m, nil
			}
			m.commentsListMode = false
			m.pushJumpPoint()
			m.openFileAtLine(c.Path, c.StartLine)
			// Prefer landing directly on the inline comment row if rendered.
			for i, r := range m.rows {
				if r.isComment && r.commentID == c.ID {
					m.cursorRow = i
					m.diffScroll = max(0, i-4)
					m.clampCursor()
					break
				}
			}
			m.statusMsg = fmt.Sprintf("Jumped to comment on %s:%d (Ctrl+O to return)", filepath.Base(c.Path), c.StartLine)
		}
		return m, nil
	}
	return m, nil
}

type paletteAction struct {
	id       string
	label    string
	shortcut string
	keywords string
}

func paletteActions() []paletteAction {
	return []paletteAction{
		{id: "send-comments", label: "Send Open Comments to Source Pane (agy)", shortcut: "m → s", keywords: "send paste agy pane comments review submit"},
		{id: "comments", label: "Open Global Comments Panel", shortcut: "m / C", keywords: "comments list review preview jump"},
		{id: "add-general-comment", label: "Add General (Overall) Review Comment", shortcut: "m → a", keywords: "general overall architecture review comment"},
		{id: "toggle-compact-export", label: "Toggle Compact / Full Comment Export", shortcut: "m → v", keywords: "compact full token snippet export markdown"},
		{id: "toggle-reviewed", label: "Toggle File Reviewed ✓", shortcut: "Space / R", keywords: "reviewed viewed check mark file done"},
		{id: "copy-comments", label: "Copy All Open Comments as Markdown", shortcut: "Y", keywords: "copy export markdown agent send comments"},
		{id: "clean-comments", label: "Clean Resolved & Stale Comments", shortcut: "m → x", keywords: "clean prune clear resolved stale comments"},
		{id: "add-comment", label: "Add Inline Comment on Current Line", shortcut: "c", keywords: "comment note review"},
		{id: "copy-code", label: "Copy Selected Code (Plain)", shortcut: "Ctrl+Y", keywords: "copy code snippet plain text"},
		{id: "search-file", label: "Search in Current File", shortcut: "/ / Ctrl+F", keywords: "find search file"},
		{id: "search-repo", label: "Search Across Repository", shortcut: "Ctrl+G / F", keywords: "grep rg find repo global"},
		{id: "filter-tree", label: "Filter File Tree (Quick Open)", shortcut: "Ctrl+P", keywords: "file tree filter quick open"},
		{id: "outline", label: "Jump to Function / Type (Outline)", shortcut: "o", keywords: "outline symbol function struct"},
		{id: "split", label: "Toggle Split / Unified Diff", shortcut: "s", keywords: "split unified side view"},
		{id: "full-context", label: "Toggle Full File / Changed Hunks Only", shortcut: "f", keywords: "full context hunks diff"},
		{id: "wrap", label: "Toggle Soft Line Wrap", shortcut: "w", keywords: "wrap long lines"},
		{id: "tree-mode", label: "Toggle Full Repo Tree / Changed Only", shortcut: "a", keywords: "all changed files tree"},
		{id: "sidebar", label: "Toggle Sidebar Visibility", shortcut: "b / Ctrl+B", keywords: "sidebar tree hide show"},
		{id: "flip-sidebar", label: "Flip Sidebar Left / Right", shortcut: "B", keywords: "flip sidebar left right"},
		{id: "copy-loc", label: "Copy Current path:line", shortcut: "y", keywords: "copy path line location"},
		{id: "editor", label: "Open Current File in $EDITOR", shortcut: "e", keywords: "edit vim nvim editor"},
		{id: "revert-hunk", label: "Revert Current Hunk", shortcut: "x", keywords: "revert discard undo hunk"},
		{id: "revert-file", label: "Revert Entire File", shortcut: "X", keywords: "revert discard undo file"},
		{id: "reload", label: "Reload Git Diff", shortcut: "r", keywords: "reload refresh git diff"},
		{id: "scope-branch", label: "Switch Scope: Branch Diff (vs main)", shortcut: "4", keywords: "branch main master pr review scope"},
		{id: "help", label: "Show All Shortcuts", shortcut: "?", keywords: "help shortcuts keys"},
	}
}

func (m Model) filteredPaletteActions() []paletteAction {
	all := paletteActions()
	q := strings.ToLower(strings.TrimSpace(m.paletteQuery))
	if q == "" {
		return all
	}
	exact := make([]paletteAction, 0, len(all))
	fuzzy := make([]paletteAction, 0, len(all))
	for _, a := range all {
		hay := strings.ToLower(a.label + " " + a.shortcut + " " + a.keywords)
		if strings.Contains(hay, q) {
			exact = append(exact, a)
		} else if fuzzyMatch(strings.ToLower(a.label), q) {
			fuzzy = append(fuzzy, a)
		}
	}
	return append(exact, fuzzy...)
}

func (m Model) handlePaletteKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	items := m.filteredPaletteActions()
	switch msg.String() {
	case "esc":
		m.paletteMode = false
		m.paletteQuery = ""
		m.paletteCursorPos = 0
		return m, nil
	case "ctrl+c":
		return m, tea.Quit
	case "up", "ctrl+p":
		if m.paletteCursor > 0 {
			m.paletteCursor--
		}
		return m, nil
	case "down", "ctrl+n":
		if m.paletteCursor < len(items)-1 {
			m.paletteCursor++
		}
		return m, nil
	case "enter":
		m.paletteMode = false
		m.paletteQuery = ""
		m.paletteCursorPos = 0
		if m.paletteCursor >= 0 && m.paletteCursor < len(items) {
			return m.executePaletteAction(items[m.paletteCursor].id)
		}
		return m, nil
	}
	if editTextCursor(&m.paletteQuery, &m.paletteCursorPos, msg) {
		m.paletteCursor = 0
	}
	return m, nil
}

func (m Model) executePaletteAction(id string) (tea.Model, tea.Cmd) {
	switch id {
	case "send-comments":
		return m.sendOpenCommentsToPane()
	case "comments":
		return m.handleKey(tea.KeyPressMsg{Text: "m"})
	case "add-general-comment":
		return m.startGeneralComment()
	case "toggle-compact-export":
		m.compactExport = !m.compactExport
		if m.compactExport {
			m.statusMsg = "Export mode: compact (no code snippets)"
		} else {
			m.statusMsg = "Export mode: full (with code snippets)"
		}
		return m, nil
	case "toggle-reviewed":
		return m.toggleCurrentFileReviewed()
	case "copy-comments":
		return m.copyOpenCommentsMarkdown()
	case "clean-comments":
		return m, m.pruneCompletedCommentsCmd()
	case "add-comment":
		return m.startComment()
	case "copy-code":
		return m.copySelectedCode()
	case "search-file":
		m.searchMode = true
		m.searchCursor = runeLen(m.searchQuery)
		m.activePane = focusDiff
		return m, nil
	case "search-repo":
		m.grepMode = true
		m.grepInputFocused = true
		m.grepCursorPos = runeLen(m.grepQuery)
		return m, nil
	case "filter-tree":
		m.filterMode = true
		m.filterCursor = runeLen(m.filterQuery)
		m.showSidebar = true
		m.activePane = focusFiles
		return m, nil
	case "outline":
		return m.handleKey(tea.KeyPressMsg{Text: "o"})
	case "split":
		return m.handleKey(tea.KeyPressMsg{Text: "s"})
	case "full-context":
		return m.handleKey(tea.KeyPressMsg{Text: "f"})
	case "wrap":
		return m.handleKey(tea.KeyPressMsg{Text: "w"})
	case "tree-mode":
		return m.handleKey(tea.KeyPressMsg{Text: "a"})
	case "sidebar":
		return m.handleKey(tea.KeyPressMsg{Text: "b"})
	case "flip-sidebar":
		return m.handleKey(tea.KeyPressMsg{Text: "B"})
	case "copy-loc":
		return m.copyCurrentLocation()
	case "editor":
		return m.openExternalEditor()
	case "revert-hunk":
		return m.revertCurrentHunk()
	case "revert-file":
		return m.revertCurrentFile()
	case "reload":
		return m.handleKey(tea.KeyPressMsg{Text: "r"})
	case "scope-branch":
		return m.switchScope(snapshot.ScopeBranch)
	case "help":
		m.showHelp = true
		m.helpScroll = 0
		return m, nil
	}
	return m, nil
}

// handleOverlayClick maps a left mouse click Y coordinate inside an active list overlay
// to selecting or activating (when clicking the already-selected row) that item.
func (m Model) handleOverlayClick(y int) (tea.Model, tea.Cmd) {
	listTop := 6
	if m.isCompact() {
		listTop = 4
	}
	rel := y - listTop
	if rel < 0 {
		return m, nil
	}

	h := m.contentHeight()
	switch {
	case m.commentsListMode:
		items := m.filteredComments()
		previewH := 0
		if h >= 12 && m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			previewH = 5
		}
		listH := max(1, h-3-previewH)
		start := 0
		if m.commentsCursor >= listH {
			start = m.commentsCursor - listH + 1
		}
		idx := start + rel
		if idx >= 0 && idx < len(items) && rel < listH {
			if idx == m.commentsCursor {
				return m.handleCommentsListKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			m.commentsCursor = idx
		}
	case m.outlineMode:
		items := m.filteredOutlineSymbols()
		listH := max(1, h-3)
		start := 0
		if m.outlineCursor >= listH {
			start = m.outlineCursor - listH + 1
		}
		idx := start + rel
		if idx >= 0 && idx < len(items) && rel < listH {
			if idx == m.outlineCursor {
				return m.handleOutlineKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			m.outlineCursor = idx
		}
	case m.grepMode:
		listH := max(1, h-3)
		start := 0
		if m.grepCursor >= listH {
			start = m.grepCursor - listH + 1
		}
		idx := start + rel
		if idx >= 0 && idx < len(m.grepHits) && rel < listH {
			m.grepInputFocused = false
			if idx == m.grepCursor {
				return m.handleGrepKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			m.grepCursor = idx
		}
	case m.paletteMode:
		items := m.filteredPaletteActions()
		listH := max(1, h-3)
		start := 0
		if m.paletteCursor >= listH {
			start = m.paletteCursor - listH + 1
		}
		idx := start + rel
		if idx >= 0 && idx < len(items) && rel < listH {
			if idx == m.paletteCursor {
				return m.handlePaletteKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			m.paletteCursor = idx
		}
	}
	return m, nil
}

func clampIndex(idx, n int) int {
	if n <= 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func (m Model) renderOutlineOverlay(h int) string {
	items := m.filteredOutlineSymbols()
	innerW := max(20, m.width-4)
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Outline · %s  (type to filter · Enter jump · Esc close)", filepath.Base(m.selectedPath)),
	)
	filterLine := " " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("Filter: ") +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(renderTextWithCursor(m.outlineQuery, m.outlineCursorPos))

	lines := []string{title, filterLine, ""}
	listH := max(1, h-3)
	start := 0
	if m.outlineCursor >= listH {
		start = m.outlineCursor - listH + 1
	}
	end := min(len(items), start+listH)

	for i := start; i < end; i++ {
		s := items[i]
		kind := lipgloss.NewStyle().Foreground(m.theme.HunkHeader).Width(6).Render(s.Kind)
		lineNo := lipgloss.NewStyle().Foreground(m.theme.LineNumFg).Render(fmt.Sprintf(":%d", s.Line))
		row := "  " + kind + " " + s.Name + " " + lineNo
		row = ansi.Truncate(row, innerW, "…")
		if i == m.outlineCursor {
			if vis := ansi.StringWidth(row); vis < innerW {
				row += strings.Repeat(" ", innerW-vis)
			}
			row = lipgloss.NewStyle().Background(m.theme.SelectBg).Foreground(m.theme.TextPrimary).Bold(true).Render(row)
		}
		lines = append(lines, row)
	}
	for len(lines) < h {
		lines = append(lines, "")
	}

	if m.isCompact() {
		return strings.Join(lines[:h], "\n")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.theme.BorderActive).
		Width(max(20, m.width-2)).
		Height(h).
		Render(strings.Join(lines[:h], "\n"))
}

func (m Model) renderGrepOverlay(h int) string {
	innerW := max(20, m.width-4)
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		" Repo Search (Ctrl+G)  (Enter search/open · Tab toggle input/list · j/k move · Esc close)",
	)
	queryRendered := m.grepQuery
	if m.grepInputFocused {
		queryRendered = renderTextWithCursor(m.grepQuery, m.grepCursorPos)
	}
	prompt := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render("Query > ") +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(queryRendered) +
		lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(fmt.Sprintf("   (%d matches)", len(m.grepHits)))

	lines := []string{title, prompt, ""}
	listH := max(1, h-3)
	start := 0
	if m.grepCursor >= listH {
		start = m.grepCursor - listH + 1
	}
	end := min(len(m.grepHits), start+listH)

	for i := start; i < end; i++ {
		hit := m.grepHits[i]
		loc := lipgloss.NewStyle().Foreground(m.theme.Accent).Render(fmt.Sprintf("%s:%d", hit.Path, hit.Line))
		row := "  " + loc + "  " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(hit.Text)
		row = ansi.Truncate(row, innerW, "…")
		if !m.grepInputFocused && i == m.grepCursor {
			if vis := ansi.StringWidth(row); vis < innerW {
				row += strings.Repeat(" ", innerW-vis)
			}
			row = lipgloss.NewStyle().Background(m.theme.SelectBg).Foreground(m.theme.TextPrimary).Bold(true).Render(row)
		}
		lines = append(lines, row)
	}
	for len(lines) < h {
		lines = append(lines, "")
	}

	if m.isCompact() {
		return strings.Join(lines[:h], "\n")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.theme.BorderActive).
		Width(max(20, m.width-2)).
		Height(h).
		Render(strings.Join(lines[:h], "\n"))
}

func formatCommentLoc(c comments.Comment) string {
	if c.Path == "" {
		return "general"
	}
	if c.StartLine <= 0 {
		return c.Path
	}
	if c.EndLine > c.StartLine {
		return fmt.Sprintf("%s:%d-%d", c.Path, c.StartLine, c.EndLine)
	}
	return fmt.Sprintf("%s:%d", c.Path, c.StartLine)
}

func (m Model) renderCommentsOverlay(h int) string {
	items := m.filteredComments()
	innerW := max(20, m.width-4)
	filterLabel := "all"
	if m.commentsOpenOnly {
		filterLabel = "open"
	}
	exportLabel := "full"
	if m.compactExport {
		exportLabel = "compact"
	}

	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Comments · %d open / %d total  ", m.openCommentCount(), len(m.comments)),
	) +
		lipgloss.NewStyle().Background(m.theme.AccentBg).Foreground(m.theme.TextPrimary).Render(fmt.Sprintf(" Filter: %s (f) ", filterLabel)) +
		" " +
		lipgloss.NewStyle().Background(m.theme.AccentBg).Foreground(m.theme.Accent).Render(fmt.Sprintf(" Export: %s (v) ", exportLabel))
	hint := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(
		"  Enter jump · s send · a general · Tab type · e edit · t/D/x manage · Esc",
	)

	// Reserve bottom preview area when terminal height allows.
	previewLines := []string{}
	if h >= 12 && m.commentsCursor >= 0 && m.commentsCursor < len(items) {
		sel := items[m.commentsCursor]
		loc := formatCommentLoc(sel)
		divider := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render(strings.Repeat("─", innerW))
		selKind := comments.NormalizeKind(sel.Kind)
		selKindBadge := lipgloss.NewStyle().Foreground(m.commentKindColor(selKind)).Bold(true).Render("[" + string(selKind) + "]")
		previewHeader := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(loc) +
			" " + selKindBadge + "  " + lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(sel.Body)
		previewLines = append(previewLines, divider, ansi.Truncate(previewHeader, innerW, "…"))

		if strings.TrimSpace(sel.Snippet) != "" {
			if m.compactExport {
				omitted := "   " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Italic(true).Render("(code snippet omitted in compact export — press v for full)")
				previewLines = append(previewLines, ansi.Truncate(omitted, innerW, "…"))
			} else {
				snipLines := strings.Split(sel.Snippet, "\n")
				maxSnip := 3
				if len(snipLines) > maxSnip {
					snipLines = snipLines[:maxSnip]
				}
				for _, sl := range snipLines {
					codeLine := "   " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(sl)
					previewLines = append(previewLines, ansi.Truncate(codeLine, innerW, "…"))
				}
			}
		}
	}

	lines := []string{ansi.Truncate(title, innerW, "…"), ansi.Truncate(hint, innerW, "…"), ""}
	listH := max(1, h-len(lines)-len(previewLines))
	if len(items) == 0 {
		emptyMsg := "No open comments — press 'f' to show all or 'a' to add a general comment"
		if len(m.comments) == 0 {
			emptyMsg = "No comments yet — press 'a' to add a general comment, or 'c' on any code line"
		}
		lines = append(lines, "  "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(emptyMsg))
	} else {
		start := 0
		if m.commentsCursor >= listH {
			start = m.commentsCursor - listH + 1
		}
		end := min(len(items), start+listH)
		for i := start; i < end; i++ {
			c := items[i]
			badgeColor := m.theme.StatusMod
			switch c.Status {
			case comments.StatusSent:
				badgeColor = m.theme.Accent
			case comments.StatusResolved:
				badgeColor = m.theme.StatusAdd
			case comments.StatusStale:
				badgeColor = m.theme.StatusDel
			}
			badge := lipgloss.NewStyle().Foreground(badgeColor).Bold(true).Width(10).Render("[" + string(c.Status) + "]")
			k := comments.NormalizeKind(c.Kind)
			kindBadge := lipgloss.NewStyle().Foreground(m.commentKindColor(k)).Bold(true).Render("[" + string(k) + "]")
			loc := formatCommentLoc(c)
			locStr := lipgloss.NewStyle().Foreground(m.theme.Accent).Render(loc)
			row := "  " + badge + " " + kindBadge + " " + locStr + "  " + c.Body
			row = ansi.Truncate(row, innerW, "…")
			if i == m.commentsCursor {
				if vis := ansi.StringWidth(row); vis < innerW {
					row += strings.Repeat(" ", innerW-vis)
				}
				row = lipgloss.NewStyle().Background(m.theme.SelectBg).Foreground(m.theme.TextPrimary).Bold(true).Render(row)
			}
			lines = append(lines, row)
		}
	}

	targetListEnd := h - len(previewLines)
	for len(lines) < targetListEnd {
		lines = append(lines, "")
	}
	lines = append(lines, previewLines...)
	for len(lines) < h {
		lines = append(lines, "")
	}

	if m.isCompact() {
		return strings.Join(lines[:h], "\n")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.theme.BorderActive).
		Width(max(20, m.width-2)).
		Height(h).
		Render(strings.Join(lines[:h], "\n"))
}

func (m Model) renderPaletteOverlay(h int) string {
	items := m.filteredPaletteActions()
	innerW := max(20, m.width-4)
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		" Command Palette (:)  (type to filter · ↑/↓ move · Enter run · Esc close)",
	)
	prompt := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render("> ") +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(renderTextWithCursor(m.paletteQuery, m.paletteCursorPos))

	lines := []string{ansi.Truncate(title, innerW, "…"), ansi.Truncate(prompt, innerW, "…"), ""}
	listH := max(1, h-3)
	start := 0
	if m.paletteCursor >= listH {
		start = m.paletteCursor - listH + 1
	}
	end := min(len(items), start+listH)

	for i := start; i < end; i++ {
		a := items[i]
		keyBadge := lipgloss.NewStyle().Foreground(m.theme.Accent).Width(13).Render(a.shortcut)
		row := "  " + keyBadge + " " + a.label
		row = ansi.Truncate(row, innerW, "…")
		if i == m.paletteCursor {
			if vis := ansi.StringWidth(row); vis < innerW {
				row += strings.Repeat(" ", innerW-vis)
			}
			row = lipgloss.NewStyle().Background(m.theme.SelectBg).Foreground(m.theme.TextPrimary).Bold(true).Render(row)
		}
		lines = append(lines, row)
	}
	for len(lines) < h {
		lines = append(lines, "")
	}

	if m.isCompact() {
		return strings.Join(lines[:h], "\n")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.theme.BorderActive).
		Width(max(20, m.width-2)).
		Height(h).
		Render(strings.Join(lines[:h], "\n"))
}

func (m Model) helpBodyLines() []string {
	keyStyle := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Width(14)
	descStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)
	secStyle := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Bold(true)

	row := func(k, d string) string {
		return "  " + keyStyle.Render(k) + descStyle.Render(d)
	}

	return []string{
		" " + secStyle.Render("Command Palette & Help"),
		row(": / Ctrl+K", "Open Command Palette (search any action)"),
		row("?", "Toggle this help (j/k or ↑/↓ or wheel to scroll)"),
		row("q", "Quit"),
		"",
		" " + secStyle.Render("Navigation"),
		row("j/k, ↑/↓", "Move cursor / scroll (mouse click selects line)"),
		row("h/l, ←/→", "Fold dir / scroll left & expand / scroll right"),
		row("0", "Reset horizontal scroll"),
		row("d / u", "Half-page down / up (also Ctrl+D/U, PgDn/Up)"),
		row("g / G", "Jump to top / bottom"),
		row("n / N", "Next / prev search match (or hunk when not searching)"),
		row("[ / ]", "Previous / next changed file"),
		row("Tab", "Switch focus (diff ↔ file tree)"),
		row("/ or Ctrl+F", "Search in current file (/ in tree filters files)"),
		row("Ctrl+P", "Filter file tree (Quick Open)"),
		row("Ctrl+G / F", "Search across entire repository (rg / git grep)"),
		row("o", "Jump to function / type in current file (Outline)"),
		row("Ctrl+O", "Jump back to previous file/line"),
		"",
		" " + secStyle.Render("View & Layout"),
		row("1 / 2 / 3 / 4", "Scope: All Changes / Per Turn / Commit Tree / Branch"),
		row(", / .", "Step previous / next Turn or Commit"),
		row("s", "Toggle unified / split diff"),
		row("f", "Toggle full file context / changed hunks only"),
		row("w", "Toggle long-line soft wrap"),
		row("a", "Toggle full repo tree / changed files only"),
		row("b / Ctrl+B", "Toggle sidebar visibility (B flips left ↔ right)"),
		row("r", "Reload diff"),
		"",
		" " + secStyle.Render("Review & Actions"),
		row("v", "Visual multi-line selection (pair with c, y, or Ctrl+Y)"),
		row("Space / R", "Mark/unmark current changed file reviewed ✓"),
		row("c", "Add inline comment (Tab cycles issue/question/suggestion/nit)"),
		row("m / C", "Open comments panel (s send · a general · v full/compact · x clean)"),
		row("t / D", "Toggle comment open↔resolved / delete comment"),
		row("y / Y", "Copy path:line / copy all open comments as Markdown"),
		row("Ctrl+Y", "Copy selected code lines (plain, no gutter/prefixes)"),
		row("x / X", "Revert current hunk / revert entire file (2-step confirm)"),
		row("e", "Edit comment in-place (on comment row) / open $EDITOR (on code)"),
	}
}

func (m Model) maxHelpScroll() int {
	bodyH := max(1, m.contentHeight()-2)
	total := len(m.helpBodyLines())
	if total <= bodyH {
		return 0
	}
	return total - bodyH
}

func (m *Model) scrollHelp(delta int) {
	m.helpScroll += delta
	if m.helpScroll < 0 {
		m.helpScroll = 0
	}
	if maxS := m.maxHelpScroll(); m.helpScroll > maxS {
		m.helpScroll = maxS
	}
}

func (m Model) renderHelpOverlay(h int) string {
	innerW := max(20, m.width-4)
	body := m.helpBodyLines()
	bodyH := max(1, h-2)
	start := min(m.helpScroll, max(0, len(body)-bodyH))
	end := min(len(body), start+bodyH)

	scrollBadge := ""
	if len(body) > bodyH {
		scrollBadge = fmt.Sprintf("  [%d-%d/%d]", start+1, end, len(body))
	}
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		" Shortcuts  (j/k or ↑/↓ scroll · ? or Esc close)" + scrollBadge,
	)

	lines := make([]string, 0, h)
	lines = append(lines, ansi.Truncate(title, innerW, "…"), "")
	for i := start; i < end; i++ {
		lines = append(lines, ansi.Truncate(body[i], innerW, "…"))
	}
	for len(lines) < h {
		lines = append(lines, "")
	}

	if m.isCompact() {
		return strings.Join(lines[:h], "\n")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.theme.BorderActive).
		Width(max(20, m.width-2)).
		Height(h).
		Render(strings.Join(lines[:h], "\n"))
}
