package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexeditor/internal/comments"
	"github.com/lang/rexeditor/internal/snapshot"
)

func (m Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		m.filterMode = false
		m.filterQuery = ""
		m.filterCursor = 0
		m.rebuildTree()
		return m, nil
	case "enter":
		m.filterMode = false
		targetIdx := -1
		if m.treeCursor >= 0 && m.treeCursor < len(m.treeRows) {
			r := m.treeRows[m.treeCursor]
			if !r.isDir && r.groupKind == "" {
				targetIdx = m.treeCursor
			}
		}
		if targetIdx < 0 {
			for i, r := range m.treeRows {
				if !r.isDir && r.groupKind == "" {
					targetIdx = i
					break
				}
			}
		}
		var cmd tea.Cmd
		if targetIdx >= 0 {
			m.treeCursor = targetIdx
			cmd = m.activateTreeRow(targetIdx)
			m.activePane = focusDiff
		}
		m.filterQuery = ""
		m.filterCursor = 0
		m.rebuildTree()
		return m, cmd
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
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		m.outlineMode = false
		m.outlineQuery = ""
		m.outlineCursorPos = 0
		m.outlineLines = nil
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
		m.outlineLines = nil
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
	if key == "ctrl+c" {
		return m, tea.Quit
	}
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
			m.grepSeq++
			seq := m.grepSeq
			repoDir := m.repoDir
			return m, func() tea.Msg {
				searchCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				hits, err := searchRepo(searchCtx, repoDir, q)
				return globalSearchMsg{seq: seq, query: q, hits: hits, err: err}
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
			return m, m.openFileAtLine(hit.Path, hit.Line)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) handleSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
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
	case "ctrl+c":
		return m, tea.Quit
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

func (m Model) selectedCommentsCount() int {
	return len(m.commentsSelected)
}

func (m Model) selectedCommentsList() []comments.Comment {
	if len(m.commentsSelected) == 0 {
		return nil
	}
	out := make([]comments.Comment, 0, len(m.commentsSelected))
	for _, c := range m.comments {
		if m.commentsSelected[c.ID] {
			out = append(out, c)
		}
	}
	return out
}

func (m Model) handleCommentsListKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	items := m.filteredComments()
	switch msg.String() {
	case "esc":
		if m.selectedCommentsCount() > 0 {
			m.commentsSelected = map[string]bool{}
			m.statusMsg = "Cleared comment selection"
			return m, nil
		}
		m.commentsListMode = false
		return m, nil
	case "m", "q":
		m.commentsSelected = map[string]bool{}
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
	case "space", " ":
		if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			if m.commentsSelected == nil {
				m.commentsSelected = map[string]bool{}
			}
			id := items[m.commentsCursor].ID
			if m.commentsSelected[id] {
				delete(m.commentsSelected, id)
			} else {
				m.commentsSelected[id] = true
			}
			if m.commentsCursor < len(items)-1 {
				m.commentsCursor++
			}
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
	case "y":
		if sel := m.selectedCommentsList(); len(sel) > 0 {
			return m.copyCommentsMarkdown(sel, "selected")
		}
		return m.copyOpenCommentsMarkdown()
	case "s":
		if sel := m.selectedCommentsList(); len(sel) > 0 {
			m.commentsSelected = map[string]bool{}
			return m.sendCommentsToPane(sel, "selected")
		}
		return m.sendOpenCommentsToPane()
	case "S":
		if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			target := items[m.commentsCursor]
			delete(m.commentsSelected, target.ID)
			return m.sendCommentsToPane([]comments.Comment{target}, "selected")
		}
		return m, nil
	case "a":
		return m.startGeneralComment()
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
	case "p":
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
			cmd := m.openFileAtLine(c.Path, c.StartLine)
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
			return m, cmd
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

func (m Model) availablePaletteActions() []paletteAction {
	actions := make([]paletteAction, 0, 28)
	if m.canComment() {
		actions = append(actions,
			paletteAction{id: "send-comments", label: "Send Open Comments to Source Pane", shortcut: "m → s", keywords: "send paste agy claude codex pane comments review submit"},
			paletteAction{id: "comments", label: "Open Comments Panel", shortcut: "m", keywords: "comments list review preview jump"},
			paletteAction{id: "add-general-comment", label: "Add General (Overall) Review Comment", shortcut: "m → a", keywords: "general overall architecture review comment"},
			paletteAction{id: "copy-comments", label: "Copy All Open Comments as Markdown", shortcut: "m → y", keywords: "copy export markdown agent send comments"},
			paletteAction{id: "clean-comments", label: "Prune Sent / Resolved / Stale Comments", shortcut: "m → p", keywords: "clean prune clear sent resolved stale comments"},
			paletteAction{id: "add-comment", label: "Add Inline Comment on Current Line", shortcut: "c", keywords: "comment note review"},
		)
	}
	if m.canReviewMark() {
		actions = append(actions,
			paletteAction{id: "toggle-reviewed", label: "Toggle File Reviewed ✓", shortcut: "Space", keywords: "reviewed viewed check mark file done"},
		)
	}
	actions = append(actions,
		paletteAction{id: "copy-code", label: "Copy Selected Code (Plain)", shortcut: "y", keywords: "copy code snippet plain text"},
		paletteAction{id: "search-file", label: "Search in Current File", shortcut: "/", keywords: "find search file"},
	)
	if m.canUseSidebar() {
		actions = append(actions,
			paletteAction{id: "search-repo", label: "Search Across Repository", shortcut: "Ctrl+G", keywords: "grep rg find repo global"},
			paletteAction{id: "filter-tree", label: "Filter File Tree (Quick Open)", shortcut: "Ctrl+P", keywords: "file tree filter quick open"},
		)
	}
	actions = append(actions,
		paletteAction{id: "outline", label: "Jump to Function / Type (Outline)", shortcut: "o", keywords: "outline symbol function struct"},
	)
	if m.canToggleSplit() {
		actions = append(actions,
			paletteAction{id: "split", label: "Toggle Split / Unified Diff", shortcut: "s", keywords: "split unified side view"},
		)
	}
	if m.canToggleFullContext() {
		actions = append(actions,
			paletteAction{id: "full-context", label: "Toggle Full File / Changed Hunks Only", shortcut: "f", keywords: "full context hunks diff"},
		)
	}
	if !m.splitMode {
		actions = append(actions,
			paletteAction{id: "wrap", label: "Toggle Soft Line Wrap", shortcut: "w", keywords: "wrap long lines"},
		)
	}
	if m.canToggleAllFiles() {
		actions = append(actions,
			paletteAction{id: "tree-mode", label: "Toggle Full Repo Tree / Changed Only", shortcut: "a", keywords: "all changed files tree"},
		)
	}
	if m.canUseSidebar() {
		actions = append(actions,
			paletteAction{id: "sidebar", label: "Toggle Sidebar Visibility", shortcut: "b", keywords: "sidebar tree hide show"},
			paletteAction{id: "flip-sidebar", label: "Flip Sidebar Left / Right", shortcut: "B", keywords: "flip sidebar left right"},
		)
	}
	actions = append(actions,
		paletteAction{id: "copy-loc", label: "Copy Current path:line", shortcut: "Y", keywords: "copy path line location"},
	)
	if m.canOpenEditor() {
		actions = append(actions,
			paletteAction{id: "editor", label: "Open Current File in $EDITOR", shortcut: "e", keywords: "edit vim nvim editor"},
		)
	}
	if m.canRevert() {
		actions = append(actions,
			paletteAction{id: "revert-hunk", label: "Revert Current Hunk", shortcut: "x", keywords: "revert discard undo hunk"},
			paletteAction{id: "revert-file", label: "Revert Entire File", shortcut: "X", keywords: "revert discard undo file"},
		)
	}
	actions = append(actions,
		paletteAction{id: "reload", label: "Reload Git Diff", shortcut: "r", keywords: "reload refresh git diff"},
	)
	if m.reviewFile == "" {
		actions = append(actions,
			paletteAction{id: "scope-uncommitted", label: "Switch Scope: Changes", shortcut: "1", keywords: "uncommitted changes working tree scope"},
			paletteAction{id: "scope-commit", label: "Switch Scope: Commits (Read-Only)", shortcut: "2", keywords: "commit history log scope"},
			paletteAction{id: "scope-branch", label: "Switch Scope: Branch Diff (vs main)", shortcut: "3", keywords: "branch main master pr review scope"},
		)
		if len(m.turns) > 0 {
			actions = append(actions,
				paletteAction{id: "scope-last-turn", label: "Switch Scope: Turns", shortcut: "4", keywords: "turn snapshot agent scope"},
			)
		}
	}
	actions = append(actions,
		paletteAction{id: "cycle-diff-theme", label: "Cycle Diff Color Theme", shortcut: ":", keywords: "theme color palette diff github catppuccin tokyo nord minimal"},
		paletteAction{id: "help", label: "Show All Shortcuts", shortcut: "?", keywords: "help shortcuts keys"},
	)
	return actions
}

func (m Model) filteredPaletteActions() []paletteAction {
	all := m.availablePaletteActions()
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
	case "scope-uncommitted":
		return m.switchScope(snapshot.ScopeUncommitted)
	case "scope-last-turn":
		return m.switchScope(snapshot.ScopeLastTurn)
	case "scope-commit":
		return m.switchScope(snapshot.ScopeCommit)
	case "scope-branch":
		return m.switchScope(snapshot.ScopeBranch)
	case "cycle-diff-theme":
		m.themeCfg.DiffTheme = NextDiffTheme(m.themeCfg.DiffTheme)
		m.theme = newThemeWithConfig(m.theme.IsDark, m.themeCfg)
		m.rebuildDiffRows()
		m.statusMsg = fmt.Sprintf("Diff color theme: %s", m.theme.DiffThemeName)
		return m, nil
	case "help":
		m.showHelp = true
		m.helpScroll = 0
		return m, nil
	}
	return m, nil
}

// handleOverlayClick maps a left mouse click inside an active list overlay
// to selecting or activating (when clicking the already-selected row) that item.
func overlayScrollWindow(cursor, total, listH int) (int, int) {
	if total <= 0 || listH <= 0 {
		return 0, 0
	}
	start := 0
	if cursor >= listH {
		start = cursor - listH + 1
	}
	return start, min(total, start+listH)
}

func (m Model) renderOverlayBox(lines []string, h int) string {
	for len(lines) < h {
		lines = append(lines, "")
	}
	content := strings.Join(lines[:h], "\n")
	if m.isCompact() {
		return content
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.theme.BorderActive).
		Width(max(20, m.width-2)).
		Height(h).
		Render(content)
}

func (m Model) handleOverlayClick(x, y int) (tea.Model, tea.Cmd) {
	listTop := 6
	if m.isCompact() {
		listTop = 4
	}
	rel := y - listTop
	if rel < 0 {
		return m, nil
	}

	h := m.contentHeight()
	innerW := max(20, m.width-4)
	switch {
	case m.commentsListMode:
		items := m.filteredComments()
		previewH := 0
		if h >= 12 && m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			previewH = 2
			if snip := strings.TrimSpace(items[m.commentsCursor].Snippet); snip != "" {
				snipLines := len(strings.Split(snip, "\n"))
				previewH += min(3, snipLines)
			}
		}
		listH := max(1, h-3-previewH)
		start, _ := overlayScrollWindow(m.commentsCursor, len(items), listH)
		idx := start + rel
		if idx >= 0 && idx < len(items) && rel < listH {
			if idx == m.commentsCursor {
				return m.handleCommentsListKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			m.commentsCursor = idx
		}
	case m.outlineMode:
		items := m.filteredOutlineSymbols()
		sideBySide, listW, listH, _, _ := outlineLayoutMetrics(innerW, h)
		borderPad := 1
		if m.isCompact() {
			borderPad = 0
		}
		if sideBySide && x >= borderPad+listW+1 {
			return m, nil
		}
		start, _ := overlayScrollWindow(m.outlineCursor, len(items), listH)
		idx := start + rel
		if idx >= 0 && idx < len(items) && rel < listH {
			if idx == m.outlineCursor {
				return m.handleOutlineKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			m.outlineCursor = idx
		}
	case m.grepMode:
		listH := max(1, h-3)
		start, _ := overlayScrollWindow(m.grepCursor, len(m.grepHits), listH)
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
		start, _ := overlayScrollWindow(m.paletteCursor, len(items), listH)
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

func outlineLayoutMetrics(innerW, h int) (sideBySide bool, listW, listH, previewW, previewH int) {
	bodyH := max(1, h-3)
	if innerW >= 78 {
		sideBySide = true
		listW = max(28, min(42, innerW*36/100))
		previewW = max(20, innerW-listW-3)
		listH = bodyH
		previewH = bodyH
		return sideBySide, listW, listH, previewW, previewH
	}
	if bodyH >= 11 {
		previewH = min(8, max(5, bodyH/2))
		listH = max(2, bodyH-previewH-1)
		return false, innerW, listH, innerW, previewH
	}
	return false, innerW, bodyH, 0, 0
}

func isDocCommentLine(trimmed string) bool {
	if trimmed == "" {
		return false
	}
	prefixes := []string{"//", "#", "/*", "*", "*/", "--", `"""`, `'''`}
	for _, p := range prefixes {
		if strings.HasPrefix(trimmed, p) {
			return true
		}
	}
	return false
}

func outlinePreviewStartLine(lines []string, symLine int) int {
	if len(lines) == 0 {
		return 0
	}
	idx := clampIndex(symLine-1, len(lines))
	start := idx
	for step := 1; step <= 3 && idx-step >= 0; step++ {
		if !isDocCommentLine(strings.TrimSpace(lines[idx-step])) {
			break
		}
		start = idx - step
	}
	return start
}

func (m Model) addedLinesForSelectedFile() map[int]bool {
	out := map[int]bool{}
	if m.selectedIdx < 0 || m.selectedIdx >= len(m.summary.Files) {
		return out
	}
	for _, hk := range m.summary.Files[m.selectedIdx].Hunks {
		for _, l := range hk.Lines {
			if l.Kind == snapshot.LineAdd && l.NewLine > 0 {
				out[l.NewLine] = true
			}
		}
	}
	return out
}

func (m Model) renderOutlinePreviewLines(sym SymbolItem, width, height int) []string {
	out := make([]string, 0, height)
	if height <= 0 || width <= 0 {
		return out
	}

	hdr := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf("%s:%d", sanitizeSingleLine(filepath.Base(m.selectedPath)), sym.Line),
	) + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(" · "+sanitizeSingleLine(sym.Kind)+" "+sanitizeSingleLine(sym.Name))
	out = append(out, ansi.Truncate(hdr, width, "…"))

	if len(m.outlineLines) == 0 {
		if len(out) < height {
			out = append(out, ansi.Truncate(" "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("No preview available"), width, "…"))
		}
		for len(out) < height {
			out = append(out, "")
		}
		return out
	}

	addedLines := m.addedLinesForSelectedFile()
	startIdx := outlinePreviewStartLine(m.outlineLines, sym.Line)
	codeW := max(4, width-7)

	for i := startIdx; i < len(m.outlineLines) && len(out) < height; i++ {
		lineNo := i + 1
		rawText := m.outlineLines[i]
		isDef := lineNo == sym.Line
		numStr := fmt.Sprintf("%4d", lineNo)

		if isDef {
			gutterStyle := lipgloss.NewStyle().
				Background(m.theme.SelectBg).
				Foreground(m.theme.Accent).
				Bold(true)
			prefix := gutterStyle.Render("▸ " + numStr + " ")
			code := m.hl.renderSegment(m.selectedPath, rawText, m.theme, m.theme.SelectBg, "")
			code = ansi.Truncate(code, codeW, "…")
			if vis := ansi.StringWidth(code); vis < codeW {
				code += lipgloss.NewStyle().Background(m.theme.SelectBg).Render(strings.Repeat(" ", codeW-vis))
			}
			out = append(out, prefix+code)
			continue
		}

		mark := lipgloss.NewStyle().Foreground(m.theme.LineNumFg).Render("  ")
		if addedLines[lineNo] {
			mark = lipgloss.NewStyle().Foreground(m.theme.AddSignFg).Bold(true).Render("+ ")
		}
		num := lipgloss.NewStyle().Foreground(m.theme.LineNumFg).Render(numStr + " ")
		code := m.hl.renderSegment(m.selectedPath, rawText, m.theme, nil, "")
		code = ansi.Truncate(code, codeW, "…")
		out = append(out, mark+num+code)
	}

	for len(out) < height {
		out = append(out, "")
	}
	return out
}

func (m Model) renderOutlineOverlay(h int) string {
	items := m.filteredOutlineSymbols()
	innerW := max(20, m.width-4)
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Outline · %s  (type to filter · Enter jump · Esc close)", filepath.Base(m.selectedPath)),
	)
	filterLine := " " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("Filter: ") +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(renderTextWithCursor(m.outlineQuery, m.outlineCursorPos))

	lines := []string{ansi.Truncate(title, innerW, "…"), ansi.Truncate(filterLine, innerW, "…"), ""}
	sideBySide, listW, listH, previewW, previewH := outlineLayoutMetrics(innerW, h)

	start, end := overlayScrollWindow(m.outlineCursor, len(items), listH)

	listRows := make([]string, 0, listH)
	for i := start; i < end; i++ {
		s := items[i]
		kind := lipgloss.NewStyle().Foreground(m.theme.HunkHeader).Width(6).Render(sanitizeSingleLine(s.Kind))
		lineNo := lipgloss.NewStyle().Foreground(m.theme.LineNumFg).Render(fmt.Sprintf(":%d", s.Line))
		row := "  " + kind + " " + sanitizeSingleLine(s.Name) + " " + lineNo
		row = ansi.Truncate(row, listW, "…")
		if i == m.outlineCursor {
			if vis := ansi.StringWidth(row); vis < listW {
				row += strings.Repeat(" ", listW-vis)
			}
			row = lipgloss.NewStyle().Background(m.theme.SelectBg).Foreground(m.theme.TextPrimary).Bold(true).Render(row)
		}
		listRows = append(listRows, row)
	}
	for len(listRows) < listH {
		listRows = append(listRows, "")
	}

	var previewRows []string
	if previewH > 0 && m.outlineCursor >= 0 && m.outlineCursor < len(items) {
		previewRows = m.renderOutlinePreviewLines(items[m.outlineCursor], previewW, previewH)
	}

	if sideBySide {
		div := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render("│")
		for i := range listH {
			left := listRows[i]
			if vis := ansi.StringWidth(left); vis < listW {
				left += strings.Repeat(" ", listW-vis)
			}
			right := ""
			if i < len(previewRows) {
				right = previewRows[i]
			}
			lines = append(lines, left+" "+div+" "+right)
		}
	} else {
		lines = append(lines, listRows...)
		if previewH > 0 {
			divider := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render(strings.Repeat("─", innerW))
			lines = append(lines, divider)
			for len(previewRows) < previewH {
				previewRows = append(previewRows, "")
			}
			lines = append(lines, previewRows[:previewH]...)
		}
	}

	return m.renderOverlayBox(lines, h)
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

	lines := []string{ansi.Truncate(title, innerW, "…"), ansi.Truncate(prompt, innerW, "…"), ""}
	listH := max(1, h-3)
	start, end := overlayScrollWindow(m.grepCursor, len(m.grepHits), listH)

	for i := start; i < end; i++ {
		hit := m.grepHits[i]
		loc := lipgloss.NewStyle().Foreground(m.theme.Accent).Render(fmt.Sprintf("%s:%d", sanitizeSingleLine(hit.Path), hit.Line))
		row := "  " + loc + "  " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(sanitizeSingleLine(hit.Text))
		row = ansi.Truncate(row, innerW, "…")
		if !m.grepInputFocused && i == m.grepCursor {
			if vis := ansi.StringWidth(row); vis < innerW {
				row += strings.Repeat(" ", innerW-vis)
			}
			row = lipgloss.NewStyle().Background(m.theme.SelectBg).Foreground(m.theme.TextPrimary).Bold(true).Render(row)
		}
		lines = append(lines, row)
	}
	return m.renderOverlayBox(lines, h)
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

	selCnt := m.selectedCommentsCount()
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Comments · %d open / %d total  ", m.openCommentCount(), len(m.comments)),
	) +
		lipgloss.NewStyle().Background(m.theme.AccentBg).Foreground(m.theme.TextPrimary).Render(fmt.Sprintf(" Filter: %s (f) ", filterLabel))
	if selCnt > 0 {
		title += " " + lipgloss.NewStyle().Background(m.theme.StatusAdd).Foreground(m.theme.TextPrimary).Bold(true).
			Render(fmt.Sprintf(" Selected: %d ", selCnt))
	}
	hintText := "  Enter jump · s send all open · S send one · Space select · a general · Tab type · e edit · t toggle · D del · p prune · y copy · Esc"
	if selCnt > 0 {
		hintText = fmt.Sprintf("  s send %d selected · y copy %d selected · Space toggle · Esc clear · S send one · Enter jump", selCnt, selCnt)
	}
	hint := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(hintText)

	// Reserve bottom preview area when terminal height allows.
	previewLines := []string{}
	if h >= 12 && m.commentsCursor >= 0 && m.commentsCursor < len(items) {
		sel := items[m.commentsCursor]
		loc := formatCommentLoc(sel)
		divider := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render(strings.Repeat("─", innerW))
		selKind := comments.NormalizeKind(sel.Kind)
		selKindBadge := lipgloss.NewStyle().Foreground(m.commentKindColor(selKind)).Bold(true).Render("[" + string(selKind) + "]")
		previewHeader := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(sanitizeSingleLine(loc)) +
			" " + selKindBadge + "  " + lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(sanitizeSingleLine(sel.Body))
		previewLines = append(previewLines, divider, ansi.Truncate(previewHeader, innerW, "…"))

		if strings.TrimSpace(sel.Snippet) != "" {
			snipLines := strings.Split(sel.Snippet, "\n")
			maxSnip := 3
			if len(snipLines) > maxSnip {
				snipLines = snipLines[:maxSnip]
			}
			for _, sl := range snipLines {
				codeLine := "   " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(sanitizeSingleLine(sl))
				previewLines = append(previewLines, ansi.Truncate(codeLine, innerW, "…"))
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
		start, end := overlayScrollWindow(m.commentsCursor, len(items), listH)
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
			checkBox := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("[ ]")
			if m.commentsSelected[c.ID] {
				checkBox = lipgloss.NewStyle().Foreground(m.theme.StatusAdd).Bold(true).Render("[✓]")
			}
			badge := lipgloss.NewStyle().Foreground(badgeColor).Bold(true).Width(10).Render("[" + string(c.Status) + "]")
			k := comments.NormalizeKind(c.Kind)
			kindBadge := lipgloss.NewStyle().Foreground(m.commentKindColor(k)).Bold(true).Render("[" + string(k) + "]")
			loc := sanitizeSingleLine(formatCommentLoc(c))
			locStr := lipgloss.NewStyle().Foreground(m.theme.Accent).Render(loc)
			row := "  " + checkBox + " " + badge + " " + kindBadge + " " + locStr + "  " + sanitizeSingleLine(c.Body)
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
	return m.renderOverlayBox(lines, h)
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
	start, end := overlayScrollWindow(m.paletteCursor, len(items), listH)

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
	return m.renderOverlayBox(lines, h)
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
		row(":", "Open Command Palette (search any action)"),
		row("?", "Toggle this help (j/k or ↑/↓ or wheel to scroll)"),
		row("q", "Quit"),
		"",
		" " + secStyle.Render("Navigation"),
		row("j/k, ↑/↓", "Move cursor / scroll (click or drag to select lines)"),
		row("h/l, ←/→", "Fold dir / scroll left & expand / scroll right"),
		row("0", "Reset horizontal scroll"),
		row("d / u", "Half-page down / up (also Ctrl+D/U, PgDn/Up)"),
		row("g / G", "Jump to top / bottom"),
		row("n / N", "Next / prev search match (or hunk when not searching)"),
		row("[ / ]", "Previous / next changed file"),
		row("Tab", "Switch focus (diff ↔ file tree)"),
		row("/", "Search in current file (/ in tree filters files)"),
		row("Ctrl+P", "Filter file tree (Quick Open)"),
		row("Ctrl+G", "Search across entire repository (rg / git grep)"),
		row("o", "Jump to function / type in current file (Outline)"),
		row("Ctrl+O", "Jump back to previous file/line"),
		row("Enter", "Open file / expand collapsed lockfile"),
		"",
		" " + secStyle.Render("View & Layout"),
		row("1 / 2 / 3", "Scope: Changes / Commits (read-only) / Branch (PR) [4:Turns if hooks active]"),
		row(", / .", "Step previous / next Turn or Commit"),
		row("s", "Toggle unified / split diff"),
		row("f", "Toggle full file context / changed hunks only"),
		row("w", "Toggle long-line soft wrap"),
		row("a", "Toggle full repo tree / changed files only"),
		row("b / B", "Toggle sidebar visibility / flip left ↔ right"),
		row("r", "Reload diff"),
		"",
		" " + secStyle.Render("Review & Actions"),
		row("v", "Visual multi-line selection (s send to agent · c comment · y copy)"),
		row("Space", "Mark/unmark current changed file reviewed ✓"),
		row("c", "Add inline comment (Tab cycles issue/question/suggestion/nit)"),
		row("m", "Open comments panel (s send all/selected · S send one · Space select · a general · p prune)"),
		row("t / D", "Toggle comment open↔resolved / delete comment"),
		row("y / Y", "Copy code lines (plain; or right-click) / copy path:line"),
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
	return m.renderOverlayBox(lines, h)
}
