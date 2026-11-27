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
		m.syncTreeCursorToSelected()
		if m.filterHasPrevState {
			prevVis := m.sidebarVisible()
			m.activePane = m.filterPrevPane
			m.showSidebar = m.filterPrevSidebar
			m.filterHasPrevState = false
			if prevVis != m.sidebarVisible() {
				m.rebuildDiffRows()
			}
		}
		return m, nil
	case "down", "ctrl+n":
		m.moveTreeCursor(1)
		return m, nil
	case "up", "ctrl+p":
		m.moveTreeCursor(-1)
		return m, nil
	case "pgdown":
		m.moveTreeCursor(max(1, m.contentHeight()/2))
		return m, nil
	case "pgup":
		m.moveTreeCursor(-max(1, m.contentHeight()/2))
		return m, nil
	case "enter":
		m.filterMode = false
		m.filterHasPrevState = false
		targetIdx := -1
		if m.treeCursor >= 0 && m.treeCursor < len(m.treeRows) {
			r := m.treeRows[m.treeCursor]
			if !r.isDir || r.groupKind == "commit" || r.groupKind == "turn" {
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
		if targetIdx < 0 && len(m.treeRows) > 0 {
			targetIdx = clampIndex(m.treeCursor, len(m.treeRows))
		}
		var cmd tea.Cmd
		isFile := false
		if targetIdx >= 0 && targetIdx < len(m.treeRows) {
			r := m.treeRows[targetIdx]
			isFile = !r.isDir && r.groupKind == ""
			m.treeCursor = targetIdx
			cmd = m.activateTreeRow(targetIdx)
			if isFile {
				m.activePane = focusDiff
			}
		}
		m.filterQuery = ""
		m.filterCursor = 0
		m.rebuildTree()
		if isFile {
			m.syncTreeCursorToSelected()
		}
		return m, cmd
	}
	if editTextCursor(&m.filterQuery, &m.filterCursor, msg) {
		m.rebuildTree()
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
		if len(m.grepHits) > 0 {
			switch key {
			case "down", "ctrl+n":
				m.grepInputFocused = false
				m.grepCursor = clampIndex(m.grepCursor, len(m.grepHits))
				return m, nil
			case "up", "ctrl+p":
				m.grepInputFocused = false
				if m.grepCursor > 0 {
					m.grepCursor--
				}
				return m, nil
			}
		}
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
				return globalSearchMsg{hasSeq: true, seq: seq, query: q, hits: hits, err: err}
			}
		}
		editTextCursor(&m.grepQuery, &m.grepCursorPos, msg)
		return m, nil
	}

	switch {
	case key == "down" || key == "ctrl+n" || m.keymap.Matches(actDown, key):
		if m.grepCursor < len(m.grepHits)-1 {
			m.grepCursor++
		}
		return m, nil
	case key == "up" || key == "ctrl+p" || m.keymap.Matches(actUp, key):
		if m.grepCursor > 0 {
			m.grepCursor--
		}
		return m, nil
	case key == "pgdown" || m.keymap.Matches(actHalfPageDown, key):
		m.grepCursor = clampIndex(m.grepCursor+max(1, m.contentHeight()/2), len(m.grepHits))
		return m, nil
	case key == "pgup" || m.keymap.Matches(actHalfPageUp, key):
		m.grepCursor = clampIndex(m.grepCursor-max(1, m.contentHeight()/2), len(m.grepHits))
		return m, nil
	case key == "home" || m.keymap.Matches(actTop, key):
		m.grepCursor = 0
		return m, nil
	case key == "end" || m.keymap.Matches(actBottom, key):
		m.grepCursor = max(0, len(m.grepHits)-1)
		return m, nil
	case key == "i" || m.keymap.Matches(actSearch, key):
		m.grepInputFocused = true
		return m, nil
	case m.keymap.Matches(actQuit, key):
		m.grepMode = false
		m.grepInputFocused = false
		return m, nil
	case key == "enter":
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
		contextAbove := min(4, max(1, m.contentHeight()/4))
		m.diffScroll = max(0, m.cursorRow-contextAbove)
		m.clampCursor()
		m.statusMsg = fmt.Sprintf(
			"Match 1/%d for %q (%s/Enter next · %s prev · Esc clear)",
			len(m.searchMatches), m.searchQuery, m.keymap.Primary(actNextMatch), m.keymap.Primary(actPrevMatch),
		)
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
		if r.lazy != nil && r.lazy.chunkIdx > 0 {
			continue
		}
		if r.lazy != nil && r.lazy.kind == lazyRowSplit {
			if (r.lazy.line != nil && strings.Contains(strings.ToLower(r.lazy.line.Text), q)) ||
				(r.lazy.rightLine != nil && strings.Contains(strings.ToLower(r.lazy.rightLine.Text), q)) {
				m.searchMatches = append(m.searchMatches, i)
			}
			continue
		}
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
	contextAbove := min(4, max(1, m.contentHeight()/4))
	m.diffScroll = max(0, m.cursorRow-contextAbove)
	m.clampCursor()
	m.statusMsg = fmt.Sprintf(
		"Match %d/%d for %q (%s/Enter next · %s prev · Esc clear)",
		m.searchMatchIdx+1, len(m.searchMatches), m.searchQuery, m.keymap.Primary(actNextMatch), m.keymap.Primary(actPrevMatch),
	)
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
	key := msg.String()
	switch key {
	case "esc":
		if m.selectedCommentsCount() > 0 {
			m.commentsSelected = map[string]bool{}
			m.statusMsg = "Cleared comment selection"
			return m, nil
		}
		m.commentsListMode = false
		return m, nil
	case "ctrl+c":
		return m, tea.Quit
	case "enter":
		if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
			c := items[m.commentsCursor]
			if c.Path == "" {
				m.statusMsg = fmt.Sprintf(
					"General comment has no file location — press %s to edit or %s to send",
					m.keymap.Primary(actCommentsEdit),
					m.keymap.Primary(actCommentsSend),
				)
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
			m.statusMsg = fmt.Sprintf("Jumped to comment on %s:%d (%s to return)", filepath.Base(c.Path), c.StartLine, m.keymap.Primary(actJumpBack))
			return m, cmd
		}
		return m, nil
	}

	if act, ok := m.keymap.ResolveComments(key); ok {
		switch act {
		case actCommentsSelect:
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
		case actCommentsFilter:
			m.commentsOpenOnly = !m.commentsOpenOnly
			nextItems := m.filteredComments()
			if m.commentsCursor >= len(nextItems) {
				m.commentsCursor = max(0, len(nextItems)-1)
			}
			return m, nil
		case actCommentsCycleKind:
			if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
				c := items[m.commentsCursor]
				return m, m.updateCommentBodyCmd(c.ID, comments.NextKind(c.Kind), c.Body)
			}
			return m, nil
		case actCommentsCopy:
			if sel := m.selectedCommentsList(); len(sel) > 0 {
				return m.copyCommentsMarkdown(sel, "selected")
			}
			return m.copyOpenCommentsMarkdown()
		case actCommentsSend:
			if sel := m.selectedCommentsList(); len(sel) > 0 {
				m.commentsSelected = map[string]bool{}
				return m.sendCommentsToPane(sel, "selected")
			}
			return m.sendOpenCommentsToPane()
		case actCommentsSendOne:
			if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
				target := items[m.commentsCursor]
				delete(m.commentsSelected, target.ID)
				return m.sendCommentsToPane([]comments.Comment{target}, "selected")
			}
			return m, nil
		case actCommentsAddGeneral:
			return m.startGeneralComment()
		case actCommentsEdit:
			if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
				return m.startEditComment(items[m.commentsCursor].ID)
			}
			return m, nil
		case actCommentsToggleStatus:
			if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
				return m, m.toggleCommentStatusByID(items[m.commentsCursor].ID)
			}
			return m, nil
		case actCommentsDelete:
			if m.commentsCursor >= 0 && m.commentsCursor < len(items) {
				return m, m.deleteCommentByID(items[m.commentsCursor].ID)
			}
			return m, nil
		case actCommentsPrune:
			return m, m.pruneCompletedCommentsCmd()
		}
	}

	switch {
	case key == "down" || key == "ctrl+n" || m.keymap.Matches(actDown, key):
		if m.commentsCursor < len(items)-1 {
			m.commentsCursor++
		}
		return m, nil
	case key == "up" || key == "ctrl+p" || m.keymap.Matches(actUp, key):
		if m.commentsCursor > 0 {
			m.commentsCursor--
		}
		return m, nil
	case key == "pgdown" || m.keymap.Matches(actHalfPageDown, key):
		m.commentsCursor = clampIndex(m.commentsCursor+max(1, m.contentHeight()/2), len(items))
		return m, nil
	case key == "pgup" || m.keymap.Matches(actHalfPageUp, key):
		m.commentsCursor = clampIndex(m.commentsCursor-max(1, m.contentHeight()/2), len(items))
		return m, nil
	case key == "home" || m.keymap.Matches(actTop, key):
		m.commentsCursor = 0
		return m, nil
	case key == "end" || m.keymap.Matches(actBottom, key):
		m.commentsCursor = max(0, len(items)-1)
		return m, nil
	case m.keymap.Matches(actCommentsPanel, key) || m.keymap.Matches(actQuit, key):
		m.commentsSelected = map[string]bool{}
		m.commentsListMode = false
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
			paletteAction{id: "send-comments", label: "Send Open Comments to Source Pane", shortcut: m.keymap.SeqLabel(actCommentsPanel, actCommentsSend), keywords: "send paste agy claude codex pane comments review submit"},
			paletteAction{id: "comments", label: "Open Comments Panel", shortcut: m.keymap.Primary(actCommentsPanel), keywords: "comments list review preview jump"},
			paletteAction{id: "add-general-comment", label: "Add General (Overall) Review Comment", shortcut: m.keymap.SeqLabel(actCommentsPanel, actCommentsAddGeneral), keywords: "general overall architecture review comment"},
			paletteAction{id: "copy-comments", label: "Copy All Open Comments as Markdown", shortcut: m.keymap.SeqLabel(actCommentsPanel, actCommentsCopy), keywords: "copy export markdown agent send comments"},
			paletteAction{id: "clean-comments", label: "Prune Sent / Resolved / Stale Comments", shortcut: m.keymap.SeqLabel(actCommentsPanel, actCommentsPrune), keywords: "clean prune clear sent resolved stale comments"},
			paletteAction{id: "add-comment", label: "Add Inline Comment on Current Line", shortcut: m.keymap.Primary(actAddComment), keywords: "comment note review"},
		)
	}
	if m.canReviewMark() {
		actions = append(actions,
			paletteAction{id: "toggle-reviewed", label: "Toggle File Reviewed ✓", shortcut: m.keymap.Primary(actToggleReviewed), keywords: "reviewed viewed check mark file done"},
		)
	}
	actions = append(actions,
		paletteAction{id: "copy-code", label: "Copy Selected Code (Plain)", shortcut: m.keymap.Primary(actCopyCode), keywords: "copy code snippet plain text"},
		paletteAction{id: "next-change", label: "Jump to Next Change Block", shortcut: m.keymap.Primary(actNextChange), keywords: "next change hunk diff jump"},
		paletteAction{id: "prev-change", label: "Jump to Previous Change Block", shortcut: m.keymap.Primary(actPrevChange), keywords: "prev previous change hunk diff jump"},
		paletteAction{id: "search-file", label: "Search in Current File", shortcut: m.keymap.Primary(actSearch), keywords: "find search file"},
	)
	if m.canUseSidebar() {
		actions = append(actions,
			paletteAction{id: "search-repo", label: "Search Across Repository", shortcut: m.keymap.Primary(actRepoSearch), keywords: "grep rg find repo global"},
			paletteAction{id: "filter-tree", label: "Filter File Tree (Quick Open)", shortcut: m.keymap.Primary(actQuickOpen), keywords: "file tree filter quick open"},
		)
	}
	if m.canToggleSplit() {
		actions = append(actions,
			paletteAction{id: "split", label: "Toggle Split / Unified Diff", shortcut: m.keymap.Primary(actToggleSplit), keywords: "split unified side view"},
		)
	}
	if m.canToggleFullContext() {
		actions = append(actions,
			paletteAction{id: "full-context", label: "Toggle Full File / Changed Hunks Only", shortcut: m.keymap.Primary(actToggleFullContext), keywords: "full context hunks diff"},
		)
	}
	if !m.isSplitActive() {
		actions = append(actions,
			paletteAction{id: "wrap", label: "Toggle Soft Line Wrap", shortcut: m.keymap.Primary(actToggleWrap), keywords: "wrap long lines"},
		)
	}
	if m.canToggleAllFiles() {
		actions = append(actions,
			paletteAction{id: "tree-mode", label: "Toggle Full Repo Tree / Changed Only", shortcut: m.keymap.Primary(actToggleAllFiles), keywords: "all changed files tree"},
		)
	}
	if m.canUseSidebar() {
		actions = append(actions,
			paletteAction{id: "sidebar", label: "Toggle Sidebar Visibility", shortcut: m.keymap.Primary(actToggleSidebar), keywords: "sidebar tree hide show"},
			paletteAction{id: "flip-sidebar", label: "Flip Sidebar Left / Right", shortcut: m.keymap.Primary(actFlipSidebar), keywords: "flip sidebar left right"},
		)
	}
	actions = append(actions,
		paletteAction{id: "copy-loc", label: "Copy Current path:line", shortcut: m.keymap.Primary(actCopyLocation), keywords: "copy path line location"},
	)
	if m.canOpenEditor() {
		actions = append(actions,
			paletteAction{id: "editor", label: "Open Current File in $EDITOR", shortcut: m.keymap.Primary(actEdit), keywords: "edit vim nvim editor"},
		)
	}
	if m.canRevert() {
		actions = append(actions,
			paletteAction{id: "revert-hunk", label: "Revert Current Hunk", shortcut: m.keymap.Primary(actRevertHunk), keywords: "revert discard undo hunk"},
			paletteAction{id: "revert-file", label: "Revert Entire File", shortcut: m.keymap.Primary(actRevertFile), keywords: "revert discard undo file"},
		)
	}
	actions = append(actions,
		paletteAction{id: "reload", label: "Reload Git Diff", shortcut: m.keymap.Primary(actReload), keywords: "reload refresh git diff"},
	)
	if m.reviewFile == "" {
		actions = append(actions,
			paletteAction{id: "scope-uncommitted", label: "Switch Scope: Changes", shortcut: m.keymap.Primary(actScopeChanges), keywords: "uncommitted changes working tree scope"},
			paletteAction{id: "scope-commit", label: "Switch Scope: Commits (Read-Only)", shortcut: m.keymap.Primary(actScopeCommits), keywords: "commit history log scope"},
			paletteAction{id: "scope-branch", label: "Switch Scope: Branch Diff (vs main)", shortcut: m.keymap.Primary(actScopeBranch), keywords: "branch main master pr review scope"},
		)
		if len(m.turns) > 0 {
			actions = append(actions,
				paletteAction{id: "scope-last-turn", label: "Switch Scope: Turns", shortcut: m.keymap.Primary(actScopeTurns), keywords: "turn snapshot agent scope"},
			)
		}
	}
	actions = append(actions,
		paletteAction{id: "cycle-diff-theme", label: "Cycle Diff Color Theme", shortcut: m.keymap.Primary(actCommandPalette), keywords: "theme color palette diff github catppuccin tokyo nord minimal"},
		paletteAction{id: "cycle-icons", label: "Cycle Sidebar Icons (unicode/nerd/none)", keywords: "icons sidebar tree nerd unicode none"},
		paletteAction{id: "help", label: "Show All Shortcuts", shortcut: m.keymap.Primary(actHelp), keywords: "help shortcuts keys"},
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
	case "pgdown":
		m.paletteCursor = clampIndex(m.paletteCursor+max(1, m.contentHeight()/2), len(items))
		return m, nil
	case "pgup":
		m.paletteCursor = clampIndex(m.paletteCursor-max(1, m.contentHeight()/2), len(items))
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
		return m.dispatchMainAction(actCommentsPanel)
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
	case "next-change":
		return m.dispatchMainAction(actNextChange)
	case "prev-change":
		return m.dispatchMainAction(actPrevChange)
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
		m.filterPrevPane = m.activePane
		m.filterPrevSidebar = m.showSidebar
		m.filterHasPrevState = true
		m.filterMode = true
		m.filterCursor = runeLen(m.filterQuery)
		m.showSidebar = true
		m.activePane = focusFiles
		return m, nil
	case "split":
		return m.dispatchMainAction(actToggleSplit)
	case "full-context":
		return m.dispatchMainAction(actToggleFullContext)
	case "wrap":
		return m.dispatchMainAction(actToggleWrap)
	case "tree-mode":
		return m.dispatchMainAction(actToggleAllFiles)
	case "sidebar":
		return m.dispatchMainAction(actToggleSidebar)
	case "flip-sidebar":
		return m.dispatchMainAction(actFlipSidebar)
	case "copy-loc":
		return m.copyCurrentLocation()
	case "editor":
		return m.openExternalEditor()
	case "revert-hunk":
		return m.revertCurrentHunk()
	case "revert-file":
		return m.revertCurrentFile()
	case "reload":
		return m.dispatchMainAction(actReload)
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
	case "cycle-icons":
		m.iconMode = NextIconMode(m.iconMode)
		m.statusMsg = fmt.Sprintf("Sidebar icons: %s", m.iconMode)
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
		Width(max(20, m.width)).
		Height(h).
		Render(content)
}

func (m Model) handleOverlayClick(_, y int) (tea.Model, tea.Cmd) {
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

func (m Model) renderGrepOverlay(h int) (string, *tea.Cursor) {
	innerW := max(20, m.width-4)
	closeHint := "Esc close"
	if m.keymap.IsEnabled(actQuit) {
		closeHint = fmt.Sprintf("Esc/%s close", m.keymap.Primary(actQuit))
	}
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Repo Search (%s)  (Enter search/open · Tab toggle input/list · ↑/↓/%s move · %s)", m.keymap.Primary(actRepoSearch), m.keymap.PairSlash(actDown, actUp), closeHint),
	)
	countSuffix := fmt.Sprintf("   (%d matches)", len(m.grepHits))
	promptPrefix := " Query > "
	availQueryW := max(8, innerW-ansi.StringWidth(promptPrefix)-ansi.StringWidth(countSuffix))
	queryRendered := m.grepQuery
	var cursor *tea.Cursor
	if m.grepInputFocused {
		visible, cursorCol := sliceTextWindow(m.grepQuery, m.grepCursorPos, availQueryW)
		queryRendered = visible
		borderX, borderY := 1, 1
		if m.isCompact() {
			borderX, borderY = 0, 0
		}
		x := borderX + ansi.StringWidth(promptPrefix) + cursorCol
		if m.width > 0 {
			x = min(max(0, m.width-1), x)
		}
		cursor = newBarCursor(x, borderY+1)
	}
	prompt := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render("Query > ") +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(queryRendered) +
		lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(countSuffix)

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
	return m.renderOverlayBox(lines, h), cursor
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
		lipgloss.NewStyle().Background(m.theme.AccentBg).Foreground(m.theme.TextPrimary).Render(fmt.Sprintf(" Filter: %s (%s) ", filterLabel, m.keymap.Primary(actCommentsFilter)))
	if selCnt > 0 {
		title += " " + lipgloss.NewStyle().Background(m.theme.StatusAdd).Foreground(m.theme.TextPrimary).Bold(true).
			Render(fmt.Sprintf(" Selected: %d ", selCnt))
	}
	hintText := "  " + joinEnabledHints(
		footerHintPart{true, "Enter jump"},
		footerHintPart{m.keymap.IsEnabled(actCommentsSend), m.keymap.Primary(actCommentsSend) + " send all open"},
		footerHintPart{m.keymap.IsEnabled(actCommentsSendOne), m.keymap.Primary(actCommentsSendOne) + " send one"},
		footerHintPart{m.keymap.IsEnabled(actCommentsSelect), m.keymap.Primary(actCommentsSelect) + " select"},
		footerHintPart{m.keymap.IsEnabled(actCommentsAddGeneral), m.keymap.Primary(actCommentsAddGeneral) + " general"},
		footerHintPart{m.keymap.IsEnabled(actCommentsCycleKind), m.keymap.Primary(actCommentsCycleKind) + " type"},
		footerHintPart{m.keymap.IsEnabled(actCommentsEdit), m.keymap.Primary(actCommentsEdit) + " edit"},
		footerHintPart{m.keymap.IsEnabled(actCommentsToggleStatus), m.keymap.Primary(actCommentsToggleStatus) + " toggle"},
		footerHintPart{m.keymap.IsEnabled(actCommentsDelete), m.keymap.Primary(actCommentsDelete) + " del"},
		footerHintPart{m.keymap.IsEnabled(actCommentsPrune), m.keymap.Primary(actCommentsPrune) + " prune"},
		footerHintPart{m.keymap.IsEnabled(actCommentsCopy), m.keymap.Primary(actCommentsCopy) + " copy"},
		footerHintPart{true, "Esc"},
	)
	if selCnt > 0 {
		hintText = "  " + joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actCommentsSend), fmt.Sprintf("%s send %d selected", m.keymap.Primary(actCommentsSend), selCnt)},
			footerHintPart{m.keymap.IsEnabled(actCommentsCopy), fmt.Sprintf("%s copy %d selected", m.keymap.Primary(actCommentsCopy), selCnt)},
			footerHintPart{m.keymap.IsEnabled(actCommentsSelect), m.keymap.Primary(actCommentsSelect) + " toggle"},
			footerHintPart{true, "Esc clear"},
			footerHintPart{m.keymap.IsEnabled(actCommentsSendOne), m.keymap.Primary(actCommentsSendOne) + " send one"},
			footerHintPart{true, "Enter jump"},
		)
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
		emptyMsg := fmt.Sprintf("No open comments — press '%s' to show all or '%s' to add a general comment", m.keymap.Primary(actCommentsFilter), m.keymap.Primary(actCommentsAddGeneral))
		if len(m.comments) == 0 {
			emptyMsg = fmt.Sprintf("No comments yet — press '%s' to add a general comment, or '%s' on any code line", m.keymap.Primary(actCommentsAddGeneral), m.keymap.Primary(actAddComment))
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

func (m Model) renderPaletteOverlay(h int) (string, *tea.Cursor) {
	items := m.filteredPaletteActions()
	innerW := max(20, m.width-4)
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Command Palette (%s)  (type to filter · ↑/↓ move · Enter run · Esc close)", m.keymap.Primary(actCommandPalette)),
	)
	availPromptW := max(8, innerW-3)
	visible, cursorCol := sliceTextWindow(m.paletteQuery, m.paletteCursorPos, availPromptW)
	prompt := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render("> ") +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(visible)

	borderX, borderY := 1, 1
	if m.isCompact() {
		borderX, borderY = 0, 0
	}
	x := borderX + 3 + cursorCol
	if m.width > 0 {
		x = min(max(0, m.width-1), x)
	}
	cursor := newBarCursor(x, borderY+1)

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
	return m.renderOverlayBox(lines, h), cursor
}

func (m Model) helpBodyLines() []string {
	keyStyle := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Width(14)
	descStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)
	secStyle := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Bold(true)
	km := m.keymap

	row := func(k, d string) string {
		return "  " + keyStyle.Render(k) + descStyle.Render(d)
	}

	return []string{
		" " + secStyle.Render("Command Palette & Help"),
		row(km.Primary(actCommandPalette), "Open Command Palette (search any action)"),
		row(km.Primary(actHelp), fmt.Sprintf("Toggle this help (%s or ↑/↓ or wheel to scroll)", km.PairSlash(actDown, actUp))),
		row(km.Primary(actQuit), "Quit (Ctrl+C always force-quits)"),
		"",
		" " + secStyle.Render("Navigation"),
		row(km.PairSlash(actDown, actUp)+", ↑/↓", "Move cursor / scroll (click or drag to select lines)"),
		row(km.PairSlash(actLeft, actRight)+", ←/→", "Fold/parent or scroll left · expand/open or scroll right"),
		row(km.Primary(actResetHScroll), "Reset horizontal scroll"),
		row(km.PairSpaced(actHalfPageDown, actHalfPageUp), fmt.Sprintf("Half-page down / up (%s · %s · PgDn/Up)", km.Label(actHalfPageDown), km.Label(actHalfPageUp))),
		row(km.PairSpaced(actTop, actBottom), "Jump to top / bottom (or Home / End)"),
		row(km.PairSpaced(actNextMatch, actPrevMatch), "Next / prev search match (or change when not searching)"),
		row(km.PairSpaced(actPrevChange, actNextChange), "Previous / next change block in current file"),
		row(km.PairSpaced(actPrevFile, actNextFile), "Previous / next changed file"),
		row(km.Primary(actSwitchPane), "Switch focus (diff ↔ file tree)"),
		row(km.Primary(actSearch), fmt.Sprintf("Search in current file (%s in tree filters files)", km.Primary(actSearch))),
		row(km.Primary(actQuickOpen), "Filter file tree (Quick Open)"),
		row(km.Primary(actRepoSearch), "Search across entire repository (rg / git grep)"),
		row(km.Primary(actJumpBack), "Jump back to previous file/line"),
		row("Enter", "Open file / expand collapsed lockfile"),
		"",
		" " + secStyle.Render("View & Layout"),
		row(fmt.Sprintf("%s / %s / %s", km.Primary(actScopeChanges), km.Primary(actScopeCommits), km.Primary(actScopeBranch)), fmt.Sprintf("Scope: Changes / Commits (read-only) / Branch [%s:Turns if hooks active]", km.Primary(actScopeTurns))),
		row(km.PairSpaced(actPrevHistory, actNextHistory), "Step previous / next Turn or Commit"),
		row(km.Primary(actToggleSplit), "Toggle unified / split diff"),
		row(km.Primary(actToggleFullContext), "Toggle full file context / changed hunks only"),
		row(km.Primary(actToggleWrap), "Toggle long-line soft wrap"),
		row(km.Primary(actToggleAllFiles), "Toggle full repo tree / changed files only"),
		row(km.Label(actToggleSidebar)+" / "+km.Primary(actFlipSidebar), "Hide/show sidebar / flip left ↔ right"),
		row(km.Primary(actReload), "Reload diff"),
		"",
		" " + secStyle.Render("Review & Actions"),
		row(km.Primary(actVisualSelect), fmt.Sprintf("Visual multi-line selection (%s send to agent · %s comment · %s copy)", km.Primary(actVisualSend), km.Primary(actAddComment), km.Primary(actCopyCode))),
		row(km.Primary(actToggleReviewed), "Mark/unmark current changed file reviewed ✓"),
		row(km.Primary(actAddComment), "Add inline comment (Tab cycles issue/question/suggestion/nit)"),
		row(km.Primary(actCommentsPanel), fmt.Sprintf("Open comments panel (%s send open · %s send one · %s select · %s general · %s prune)", km.Primary(actCommentsSend), km.Primary(actCommentsSendOne), km.Primary(actCommentsSelect), km.Primary(actCommentsAddGeneral), km.Primary(actCommentsPrune))),
		row(km.PairSpaced(actToggleCommentStatus, actDeleteComment), "Toggle comment open↔resolved / delete comment"),
		row(km.PairSpaced(actCopyCode, actCopyLocation), "Copy code lines (plain; or right-click) / copy path:line"),
		row(km.PairSpaced(actRevertHunk, actRevertFile), "Revert current hunk / revert entire file (2-step confirm)"),
		row(km.Primary(actEdit), "Edit comment in-place (on comment row) / open $EDITOR (on code)"),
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
		fmt.Sprintf(" Shortcuts  (%s or ↑/↓ scroll · %s or Esc close)", m.keymap.PairSlash(actDown, actUp), m.keymap.Primary(actHelp)) + scrollBadge,
	)

	lines := make([]string, 0, h)
	lines = append(lines, ansi.Truncate(title, innerW, "…"), "")
	for i := start; i < end; i++ {
		lines = append(lines, ansi.Truncate(body[i], innerW, "…"))
	}
	return m.renderOverlayBox(lines, h)
}
