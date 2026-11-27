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

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func (m Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		m.aborted = true
		return m, tea.Quit
	case "esc":
		m.filterMode = false
		m.filterPersistent = false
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
		if m.filterPersistent && strings.TrimSpace(m.filterQuery) != "" {
			m.statusMsg = fmt.Sprintf("Tree filtered: %q (Esc to clear)", strings.TrimSpace(m.filterQuery))
		} else {
			m.filterPersistent = false
			m.filterQuery = ""
			m.filterCursor = 0
			m.rebuildTree()
		}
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
		m.aborted = true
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
			m.grepLoading = true
			m.grepTruncated = false
			m.grepErr = ""
			m.grepSearchedQuery = q
			m.grepHits = nil
			m.grepCursor = 0
			return m, func() tea.Msg {
				searchCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				hits, truncated, err := searchRepo(searchCtx, repoDir, q)
				return globalSearchMsg{hasSeq: true, seq: seq, query: q, hits: hits, truncated: truncated, err: err}
			}
		}
		editTextCursor(&m.grepQuery, &m.grepCursorPos, msg)
		return m, nil
	}

	if stepListCursor(&m.grepCursor, len(m.grepHits), key, m.keymap, m.contentHeight()/2, true) {
		return m, nil
	}

	switch {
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
		m.aborted = true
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
		m.aborted = true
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

	if m.commentsDeleteConfirmID != "" && !m.keymap.Matches(actCommentsDelete, key) {
		m.commentsDeleteConfirmID = ""
		m.statusMsg = ""
		if key == "esc" {
			return m, nil
		}
	}
	if m.commentsPruneConfirm && !m.keymap.Matches(actCommentsPrune, key) {
		m.commentsPruneConfirm = false
		m.statusMsg = ""
		if key == "esc" {
			return m, nil
		}
	}

	switch key {
	case "esc":
		if m.selectedCommentsCount() > 0 {
			m.commentsSelected = map[string]bool{}
			m.statusMsg = "Cleared comment selection"
			return m, nil
		}
		m.commentsDeleteConfirmID = ""
		m.commentsPruneConfirm = false
		m.commentsListMode = false
		return m, nil
	case "ctrl+c":
		m.aborted = true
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
				target := items[m.commentsCursor]
				if m.commentsDeleteConfirmID != target.ID {
					m.commentsDeleteConfirmID = target.ID
					m.statusMsg = fmt.Sprintf("Press %s again to delete comment, Esc to cancel", m.keymap.Primary(actCommentsDelete))
					return m, nil
				}
				m.commentsDeleteConfirmID = ""
				return m, m.deleteCommentByID(target.ID)
			}
			return m, nil
		case actCommentsPrune:
			prunable := 0
			for _, c := range m.comments {
				if c.Status != comments.StatusOpen {
					prunable++
				}
			}
			if prunable == 0 {
				m.commentsPruneConfirm = false
				m.statusMsg = "No sent, resolved, or stale comments to clean"
				return m, nil
			}
			if !m.commentsPruneConfirm {
				m.commentsPruneConfirm = true
				m.statusMsg = fmt.Sprintf("Press %s again to prune %d sent/resolved/stale comment(s), Esc to cancel", m.keymap.Primary(actCommentsPrune), prunable)
				return m, nil
			}
			m.commentsPruneConfirm = false
			return m, m.pruneCompletedCommentsCmd()
		}
	}

	if stepListCursor(&m.commentsCursor, len(items), key, m.keymap, m.contentHeight()/2, true) {
		return m, nil
	}

	if m.keymap.Matches(actCommentsPanel, key) || m.keymap.Matches(actQuit, key) {
		m.commentsSelected = map[string]bool{}
		m.commentsDeleteConfirmID = ""
		m.commentsPruneConfirm = false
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

type paletteEntry struct {
	action  paletteAction
	enabled func(m Model) bool
	run     func(m Model) (tea.Model, tea.Cmd)
}

func (m Model) paletteEntries() []paletteEntry {
	return []paletteEntry{
		{
			action:  paletteAction{id: "send-comments", label: "Send Open Comments to Source Pane", shortcut: m.keymap.SeqLabel(actCommentsPanel, actCommentsSend), keywords: "send paste agy claude codex pane comments review submit"},
			enabled: func(m Model) bool { return m.canComment() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.sendOpenCommentsToPane() },
		},
		{
			action:  paletteAction{id: "comments", label: "Open Comments Panel", shortcut: m.keymap.Primary(actCommentsPanel), keywords: "comments list review preview jump"},
			enabled: func(m Model) bool { return m.canComment() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actCommentsPanel) },
		},
		{
			action:  paletteAction{id: "add-general-comment", label: "Add General (Overall) Review Comment", shortcut: m.keymap.SeqLabel(actCommentsPanel, actCommentsAddGeneral), keywords: "general overall architecture review comment"},
			enabled: func(m Model) bool { return m.canComment() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.startGeneralComment() },
		},
		{
			action:  paletteAction{id: "copy-comments", label: "Copy All Open Comments as Markdown", shortcut: m.keymap.SeqLabel(actCommentsPanel, actCommentsCopy), keywords: "copy export markdown agent send comments"},
			enabled: func(m Model) bool { return m.canComment() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.copyOpenCommentsMarkdown() },
		},
		{
			action:  paletteAction{id: "clean-comments", label: "Prune Sent / Resolved / Stale Comments", shortcut: m.keymap.SeqLabel(actCommentsPanel, actCommentsPrune), keywords: "clean prune clear sent resolved stale comments"},
			enabled: func(m Model) bool { return m.canComment() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m, m.pruneCompletedCommentsCmd() },
		},
		{
			action:  paletteAction{id: "add-comment", label: "Add Inline Comment on Current Line", shortcut: m.keymap.Primary(actAddComment), keywords: "comment note review"},
			enabled: func(m Model) bool { return m.canComment() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.startComment() },
		},
		{
			action:  paletteAction{id: "toggle-reviewed", label: "Toggle File Reviewed ✓", shortcut: m.keymap.Primary(actToggleReviewed), keywords: "reviewed viewed check mark file done"},
			enabled: func(m Model) bool { return m.canReviewMark() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.toggleCurrentFileReviewed() },
		},
		{
			action:  paletteAction{id: "toggle-hide-reviewed", label: "Toggle Hide Reviewed Files ✓", shortcut: m.keymap.Primary(actToggleHideReviewed), keywords: "hide filter unreviewed pending files"},
			enabled: func(m Model) bool { return m.canReviewMark() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actToggleHideReviewed) },
		},
		{
			action:  paletteAction{id: "cycle-tree-sort", label: "Cycle File Tree Sort (Path / Risk / Churn)", shortcut: m.keymap.Primary(actCycleTreeSort), keywords: "sort order risk churn path sidebar"},
			enabled: func(m Model) bool { return m.canSortTree() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actCycleTreeSort) },
		},
		{
			action: paletteAction{id: "copy-code", label: "Copy Selected Code (Plain)", shortcut: m.keymap.Primary(actCopyCode), keywords: "copy code snippet plain text"},
			run:    func(m Model) (tea.Model, tea.Cmd) { return m.copySelectedCode() },
		},
		{
			action: paletteAction{id: "next-change", label: "Jump to Next Change Block", shortcut: m.keymap.Primary(actNextChange), keywords: "next change hunk diff jump"},
			run:    func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actNextChange) },
		},
		{
			action: paletteAction{id: "prev-change", label: "Jump to Previous Change Block", shortcut: m.keymap.Primary(actPrevChange), keywords: "prev previous change hunk diff jump"},
			run:    func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actPrevChange) },
		},
		{
			action: paletteAction{id: "search-file", label: "Search in Current File", shortcut: m.keymap.Primary(actSearch), keywords: "find search file"},
			run: func(m Model) (tea.Model, tea.Cmd) {
				m.searchMode = true
				m.searchCursor = runeLen(m.searchQuery)
				m.activePane = focusDiff
				return m, nil
			},
		},
		{
			action:  paletteAction{id: "search-repo", label: "Search Across Repository", shortcut: m.keymap.Primary(actRepoSearch), keywords: "grep rg find repo global"},
			enabled: func(m Model) bool { return m.canUseSidebar() },
			run: func(m Model) (tea.Model, tea.Cmd) {
				m.grepMode = true
				m.grepInputFocused = true
				m.grepCursorPos = runeLen(m.grepQuery)
				return m, nil
			},
		},
		{
			action:  paletteAction{id: "filter-tree", label: "Filter File Tree (Quick Open)", shortcut: m.keymap.Primary(actQuickOpen), keywords: "file tree filter quick open"},
			enabled: func(m Model) bool { return m.canUseSidebar() },
			run: func(m Model) (tea.Model, tea.Cmd) {
				m.filterPrevPane = m.activePane
				m.filterPrevSidebar = m.showSidebar
				m.filterHasPrevState = true
				m.filterMode = true
				m.filterPersistent = false
				m.filterCursor = runeLen(m.filterQuery)
				m.showSidebar = true
				m.activePane = focusFiles
				return m, nil
			},
		},
		{
			action:  paletteAction{id: "split", label: "Toggle Split / Unified Diff", shortcut: m.keymap.Primary(actToggleSplit), keywords: "split unified side view"},
			enabled: func(m Model) bool { return m.canToggleSplit() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actToggleSplit) },
		},
		{
			action:  paletteAction{id: "full-context", label: "Toggle Full File / Changed Hunks Only", shortcut: m.keymap.Primary(actToggleFullContext), keywords: "full context hunks diff"},
			enabled: func(m Model) bool { return m.canToggleFullContext() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actToggleFullContext) },
		},
		{
			action:  paletteAction{id: "wrap", label: "Toggle Soft Line Wrap", shortcut: m.keymap.Primary(actToggleWrap), keywords: "wrap long lines"},
			enabled: func(m Model) bool { return !m.isSplitActive() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actToggleWrap) },
		},
		{
			action:  paletteAction{id: "tree-mode", label: "Toggle Full Repo Tree / Changed Only", shortcut: m.keymap.Primary(actToggleAllFiles), keywords: "all changed files tree"},
			enabled: func(m Model) bool { return m.canToggleAllFiles() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actToggleAllFiles) },
		},
		{
			action:  paletteAction{id: "sidebar", label: "Toggle Sidebar Visibility", shortcut: m.keymap.Primary(actToggleSidebar), keywords: "sidebar tree hide show"},
			enabled: func(m Model) bool { return m.canUseSidebar() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actToggleSidebar) },
		},
		{
			action:  paletteAction{id: "flip-sidebar", label: "Flip Sidebar Left / Right", shortcut: m.keymap.Primary(actFlipSidebar), keywords: "flip sidebar left right"},
			enabled: func(m Model) bool { return m.canUseSidebar() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actFlipSidebar) },
		},
		{
			action: paletteAction{id: "copy-loc", label: "Copy Current path:line", shortcut: m.keymap.Primary(actCopyLocation), keywords: "copy path line location"},
			run:    func(m Model) (tea.Model, tea.Cmd) { return m.copyCurrentLocation() },
		},
		{
			action:  paletteAction{id: "editor", label: "Open Current File in $EDITOR", shortcut: m.keymap.Primary(actEdit), keywords: "edit vim nvim editor"},
			enabled: func(m Model) bool { return m.canOpenEditor() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.openExternalEditor() },
		},
		{
			action:  paletteAction{id: "revert-hunk", label: "Revert Current Hunk", shortcut: m.keymap.Primary(actRevertHunk), keywords: "revert discard undo hunk"},
			enabled: func(m Model) bool { return m.canRevert() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.revertCurrentHunk() },
		},
		{
			action:  paletteAction{id: "revert-file", label: "Revert Entire File", shortcut: m.keymap.Primary(actRevertFile), keywords: "revert discard undo file"},
			enabled: func(m Model) bool { return m.canRevert() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.revertCurrentFile() },
		},
		{
			action: paletteAction{id: "reload", label: "Reload Git Diff", shortcut: m.keymap.Primary(actReload), keywords: "reload refresh git diff"},
			run:    func(m Model) (tea.Model, tea.Cmd) { return m.dispatchMainAction(actReload) },
		},
		{
			action:  paletteAction{id: "scope-uncommitted", label: "Switch Scope: Changes", shortcut: m.keymap.Primary(actScopeChanges), keywords: "uncommitted changes working tree scope"},
			enabled: func(m Model) bool { return m.reviewFile == "" && !m.isStaticDiffMode() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.switchScope(snapshot.ScopeUncommitted) },
		},
		{
			action:  paletteAction{id: "scope-commit", label: "Switch Scope: Commits (Read-Only)", shortcut: m.keymap.Primary(actScopeCommits), keywords: "commit history log scope"},
			enabled: func(m Model) bool { return m.reviewFile == "" && !m.isStaticDiffMode() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.switchScope(snapshot.ScopeCommit) },
		},
		{
			action:  paletteAction{id: "scope-branch", label: "Switch Scope: Branch Diff (vs base)", shortcut: m.keymap.Primary(actScopeBranch), keywords: "branch main master pr review scope"},
			enabled: func(m Model) bool { return m.reviewFile == "" && !m.isStaticDiffMode() },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.switchScope(snapshot.ScopeBranch) },
		},
		{
			action:  paletteAction{id: "select-branch-base", label: "Switch Branch Diff Base Ref (3:Branch)", shortcut: "", keywords: "branch base ref develop main origin compare"},
			enabled: func(m Model) bool { return m.reviewFile == "" && !m.isStaticDiffMode() },
			run: func(m Model) (tea.Model, tea.Cmd) {
				m.branchPickerMode = true
				m.branchQuery = ""
				m.branchCursorPos = 0
				m.branchCursor = 0
				m.branchLoading = true
				return m, loadBranchRefsCmd(m.repoDir)
			},
		},
		{
			action:  paletteAction{id: "scope-last-turn", label: "Switch Scope: Turns", shortcut: m.keymap.Primary(actScopeTurns), keywords: "turn snapshot agent scope"},
			enabled: func(m Model) bool { return m.reviewFile == "" && !m.isStaticDiffMode() && len(m.turns) > 0 },
			run:     func(m Model) (tea.Model, tea.Cmd) { return m.switchScope(snapshot.ScopeLastTurn) },
		},
		{
			action: paletteAction{id: "cycle-diff-theme", label: "Cycle Diff Color Theme", shortcut: "", keywords: "theme color palette diff github catppuccin tokyo nord minimal"},
			run: func(m Model) (tea.Model, tea.Cmd) {
				m.themeCfg.DiffTheme = NextDiffTheme(m.themeCfg.DiffTheme)
				m.theme = newThemeWithConfig(m.theme.IsDark, m.themeCfg)
				m.rebuildDiffRows()
				m.statusMsg = fmt.Sprintf("Diff color theme: %s", m.theme.DiffThemeName)
				return m, nil
			},
		},
		{
			action: paletteAction{id: "cycle-icons", label: "Cycle Sidebar Icons (unicode/nerd/none)", keywords: "icons sidebar tree nerd unicode none"},
			run: func(m Model) (tea.Model, tea.Cmd) {
				m.iconMode = NextIconMode(m.iconMode)
				m.statusMsg = fmt.Sprintf("Sidebar icons: %s", m.iconMode)
				return m, nil
			},
		},
		{
			action: paletteAction{id: "help", label: "Show All Shortcuts", shortcut: m.keymap.Primary(actHelp), keywords: "help shortcuts keys"},
			run: func(m Model) (tea.Model, tea.Cmd) {
				m.showHelp = true
				m.helpScroll = 0
				return m, nil
			},
		},
	}
}

func (m Model) availablePaletteActions() []paletteAction {
	entries := m.paletteEntries()
	actions := make([]paletteAction, 0, len(entries))
	for _, entry := range entries {
		if entry.enabled == nil || entry.enabled(m) {
			actions = append(actions, entry.action)
		}
	}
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
	key := msg.String()
	switch key {
	case "esc":
		m.paletteMode = false
		m.paletteQuery = ""
		m.paletteCursorPos = 0
		return m, nil
	case "ctrl+c":
		m.aborted = true
		return m, tea.Quit
	case "enter":
		m.paletteMode = false
		m.paletteQuery = ""
		m.paletteCursorPos = 0
		if m.paletteCursor >= 0 && m.paletteCursor < len(items) {
			return m.executePaletteAction(items[m.paletteCursor].id)
		}
		return m, nil
	}
	if stepListCursor(&m.paletteCursor, len(items), key, m.keymap, m.contentHeight()/2, false) {
		return m, nil
	}
	if editTextCursor(&m.paletteQuery, &m.paletteCursorPos, msg) {
		m.paletteCursor = 0
	}
	return m, nil
}

func (m Model) executePaletteAction(id string) (tea.Model, tea.Cmd) {
	for _, entry := range m.paletteEntries() {
		if entry.action.id == id && entry.run != nil {
			return entry.run(m)
		}
	}
	return m, nil
}

func stepListCursor(cursor *int, count int, key string, km Keymap, halfPage int, allowVim bool) bool {
	switch {
	case key == "down" || key == "ctrl+n" || (allowVim && km.Matches(actDown, key)):
		*cursor = clampIndex(*cursor+1, count)
		return true
	case key == "up" || key == "ctrl+p" || (allowVim && km.Matches(actUp, key)):
		*cursor = clampIndex(*cursor-1, count)
		return true
	case key == "pgdown" || (allowVim && km.Matches(actHalfPageDown, key)):
		*cursor = clampIndex(*cursor+max(1, halfPage), count)
		return true
	case key == "pgup" || (allowVim && km.Matches(actHalfPageUp, key)):
		*cursor = clampIndex(*cursor-max(1, halfPage), count)
		return true
	case allowVim && (key == "home" || km.Matches(actTop, key)):
		*cursor = 0
		return true
	case allowVim && (key == "end" || km.Matches(actBottom, key)):
		*cursor = max(0, count-1)
		return true
	}
	return false
}

func renderSelectableRow(row string, innerW int, selected bool, theme Theme) string {
	row = ansi.Truncate(row, innerW, "…")
	if !selected {
		return row
	}
	if vis := ansi.StringWidth(row); vis < innerW {
		row += strings.Repeat(" ", innerW-vis)
	}
	return lipgloss.NewStyle().Background(theme.SelectBg).Foreground(theme.TextPrimary).Bold(true).Render(row)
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

type modalKind uint8

const (
	modalPalette modalKind = iota
	modalBranchPicker
	modalHelp
	modalComments
	modalGrep
)

type modalRect struct {
	floating bool
	x        int
	y        int
	boxW     int
	boxH     int
	innerW   int
	innerH   int
}

func (m Model) overlayHeaderLines() int {
	if m.isCompact() {
		return 1
	}
	return 2
}

func (m Model) modalBoxRect(kind modalKind, h int) modalRect {
	bodyH := h + 2
	if m.isCompact() {
		bodyH = h
	}
	if m.isCompact() || m.width < 90 || m.height < 20 {
		return modalRect{
			floating: false,
			x:        0,
			y:        0,
			boxW:     max(20, m.width),
			boxH:     bodyH,
			innerW:   max(20, m.width-4),
			innerH:   max(1, h),
		}
	}

	var boxW, boxH int
	switch kind {
	case modalComments, modalGrep:
		boxW = min(132, max(76, (m.width*88)/100))
		boxH = min(38, max(16, (bodyH*84)/100))
	case modalHelp:
		boxW = min(92, max(64, (m.width*80)/100))
		boxH = min(30, max(14, (bodyH*82)/100))
	default:
		boxW = min(84, max(60, (m.width*72)/100))
		boxH = min(22, max(12, (bodyH*75)/100))
	}
	boxW = min(boxW, max(20, m.width))
	boxH = min(boxH, max(6, bodyH))
	innerH := max(4, boxH-2)
	boxH = innerH + 2
	innerW := max(16, boxW-4)

	return modalRect{
		floating: true,
		x:        max(0, (m.width-boxW)/2),
		y:        max(0, (bodyH-boxH)/2),
		boxW:     boxW,
		boxH:     boxH,
		innerW:   innerW,
		innerH:   innerH,
	}
}

func (m Model) isOutsideModal(rect modalRect, x, y int) bool {
	if !rect.floating {
		return false
	}
	topY := m.overlayHeaderLines() + rect.y
	return x < rect.x || x >= rect.x+rect.boxW || y < topY || y >= topY+rect.boxH
}

func (m Model) renderModalBox(lines []string, rect modalRect) string {
	for len(lines) < rect.innerH {
		lines = append(lines, "")
	}
	content := strings.Join(lines[:rect.innerH], "\n")
	if m.isCompact() {
		return content
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.theme.BorderActive).
		Width(rect.boxW).
		Height(rect.innerH).
		Render(content)
}

func (m Model) composeModalOverBase(base, modal string, rect modalRect, bodyH int) string {
	if !rect.floating {
		return modal
	}
	bg := lipgloss.NewLayer(base).X(0).Y(0).Z(0)
	fg := lipgloss.NewLayer(modal).X(rect.x).Y(rect.y).Z(1)
	comp := lipgloss.NewCompositor(bg, fg)
	out := lipgloss.NewCanvas(max(1, m.width), max(1, bodyH)).Compose(comp).Render()
	if lineCount := strings.Count(out, "\n") + 1; lineCount < bodyH {
		out += strings.Repeat("\n", bodyH-lineCount)
	}
	return out
}

func (m Model) handleModalListClick(rect modalRect, x, y, count int, cursor *int) (outside, hit, activate bool) {
	if m.isOutsideModal(rect, x, y) {
		return true, false, false
	}
	borderY := 1
	if m.isCompact() {
		borderY = 0
	}
	listTop := m.overlayHeaderLines() + rect.y + borderY + 3
	rel := y - listTop
	listH := max(1, rect.innerH-3)
	start, _ := overlayScrollWindow(*cursor, count, listH)
	idx := start + rel
	if rel >= 0 && idx >= 0 && idx < count && rel < listH {
		if idx == *cursor {
			return false, true, true
		}
		*cursor = idx
		return false, true, false
	}
	return false, false, false
}

func (m Model) handleOverlayClick(x, y int) (tea.Model, tea.Cmd) {
	h := m.contentHeight()
	if m.paletteMode {
		rect := m.modalBoxRect(modalPalette, h)
		items := m.filteredPaletteActions()
		outside, _, activate := m.handleModalListClick(rect, x, y, len(items), &m.paletteCursor)
		if outside {
			m.paletteMode = false
			m.paletteQuery = ""
			m.paletteCursorPos = 0
			return m, nil
		}
		if activate {
			return m.handlePaletteKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
		return m, nil
	}
	if m.branchPickerMode {
		rect := m.modalBoxRect(modalBranchPicker, h)
		items := m.filteredBranchRefs()
		outside, _, activate := m.handleModalListClick(rect, x, y, len(items), &m.branchCursor)
		if outside {
			m.branchPickerMode = false
			m.branchQuery = ""
			m.branchCursorPos = 0
			return m, nil
		}
		if activate {
			return m.handleBranchPickerKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
		return m, nil
	}
	if m.grepMode {
		rect := m.modalBoxRect(modalGrep, h)
		outside, hit, activate := m.handleModalListClick(rect, x, y, len(m.grepHits), &m.grepCursor)
		if outside {
			m.grepMode = false
			m.grepInputFocused = false
			return m, nil
		}
		if hit {
			m.grepInputFocused = false
			if activate {
				return m.handleGrepKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
		}
		return m, nil
	}
	if m.commentsListMode {
		rect := m.modalBoxRect(modalComments, h)
		if m.isOutsideModal(rect, x, y) {
			m.commentsSelected = map[string]bool{}
			m.commentsDeleteConfirmID = ""
			m.commentsPruneConfirm = false
			m.commentsListMode = false
			return m, nil
		}
		borderY := 1
		if m.isCompact() {
			borderY = 0
		}
		items := m.filteredComments()
		hdrCount := len(m.commentsOverlayHeaderLines(rect.innerW))
		previewH := len(m.commentsPreviewLines(items, rect.innerH, rect.innerW))
		listTop := m.overlayHeaderLines() + rect.y + borderY + hdrCount
		listH := max(1, rect.innerH-hdrCount-previewH)
		rel := y - listTop
		if rel < 0 || rel >= listH {
			return m, nil
		}
		start, _ := overlayScrollWindow(m.commentsCursor, len(items), listH)
		idx := start + rel
		if idx >= 0 && idx < len(items) {
			if idx == m.commentsCursor {
				return m.handleCommentsListKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
			m.commentsCursor = idx
		}
		return m, nil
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
	rect := m.modalBoxRect(modalGrep, h)
	innerW := rect.innerW
	closeHint := "Esc close"
	if m.keymap.IsEnabled(actQuit) {
		closeHint = fmt.Sprintf("Esc/%s close", m.keymap.Primary(actQuit))
	}
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Repo Search (%s)  (Enter search/open · Tab toggle input/list · ↑/↓/%s move · %s)", m.keymap.Primary(actRepoSearch), m.keymap.PairSlash(actDown, actUp), closeHint),
	)
	countSuffix := fmt.Sprintf("   (%d matches)", len(m.grepHits))
	switch {
	case m.grepLoading:
		countSuffix = "   (searching…)"
	case m.grepTruncated:
		countSuffix = fmt.Sprintf("   (%d+ matches, truncated)", len(m.grepHits))
	}
	promptPrefix := " Query > "
	availQueryW := max(8, innerW-ansi.StringWidth(promptPrefix)-ansi.StringWidth(countSuffix))
	queryRendered := ansi.Truncate(m.grepQuery, availQueryW, "…")
	var cursor *tea.Cursor
	if m.grepInputFocused {
		visible, cursorCol := sliceTextWindow(m.grepQuery, m.grepCursorPos, availQueryW)
		queryRendered = visible
		borderX, borderY := 1, 1
		if m.isCompact() {
			borderX, borderY = 0, 0
		}
		x := rect.x + borderX + ansi.StringWidth(promptPrefix) + cursorCol
		if m.width > 0 {
			x = min(max(0, m.width-1), x)
		}
		cursor = newBarCursor(x, rect.y+borderY+1)
	}
	prompt := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render("Query > ") +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(queryRendered) +
		lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(countSuffix)

	lines := []string{ansi.Truncate(title, innerW, "…"), ansi.Truncate(prompt, innerW, "…"), ""}
	listH := max(1, rect.innerH-3)
	switch {
	case m.grepLoading:
		lines = append(lines, "  "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("Searching repository..."))
	case m.grepErr != "":
		lines = append(lines, ansi.Truncate("  "+lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render("Search error: "+m.grepErr), innerW, "…"))
	case len(m.grepHits) == 0 && m.grepSearchedQuery != "" && m.grepSearchedQuery == strings.TrimSpace(m.grepQuery):
		lines = append(lines, "  "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("No matches found"))
	default:
		start, end := overlayScrollWindow(m.grepCursor, len(m.grepHits), listH)

		for i := start; i < end; i++ {
			hit := m.grepHits[i]
			loc := lipgloss.NewStyle().Foreground(m.theme.Accent).Render(fmt.Sprintf("%s:%d", sanitizeSingleLine(hit.Path), hit.Line))
			row := "  " + loc + "  " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(sanitizeSingleLine(hit.Text))
			lines = append(lines, renderSelectableRow(row, innerW, !m.grepInputFocused && i == m.grepCursor, m.theme))
		}
	}
	return m.renderModalBox(lines, rect), cursor
}

func formatCommentLoc(c comments.Comment) string {
	if c.Path == "" {
		return "general"
	}
	if c.StartLine <= 0 {
		return c.Path
	}
	if c.Side == comments.SideOld {
		if c.EndLine > c.StartLine {
			return fmt.Sprintf("%s:old L%d-%d", c.Path, c.StartLine, c.EndLine)
		}
		return fmt.Sprintf("%s:old L%d", c.Path, c.StartLine)
	}
	if c.EndLine > c.StartLine {
		return fmt.Sprintf("%s:%d-%d", c.Path, c.StartLine, c.EndLine)
	}
	return fmt.Sprintf("%s:%d", c.Path, c.StartLine)
}

func (m Model) commentsOverlayHeaderLines(innerW int) []string {
	filterLabel := "all"
	if m.commentsOpenOnly {
		filterLabel = "open"
	}

	selCnt := m.selectedCommentsCount()
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Comments · %d open / %d total  ", m.openCommentCount(), len(m.comments)),
	) +
		lipgloss.NewStyle().Background(m.theme.AccentBg).Foreground(m.theme.TextPrimary).Render(fmt.Sprintf(" Filter: %s (%s) ", filterLabel, m.keymap.Label(actCommentsFilter)))
	if selCnt > 0 {
		title += " " + lipgloss.NewStyle().Background(m.theme.StatusAdd).Foreground(m.theme.TextPrimary).Bold(true).
			Render(fmt.Sprintf(" Selected: %d ", selCnt))
	}
	rawHints := joinEnabledHints(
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
		rawHints = joinEnabledHints(
			footerHintPart{m.keymap.IsEnabled(actCommentsSend), fmt.Sprintf("%s send %d selected", m.keymap.Primary(actCommentsSend), selCnt)},
			footerHintPart{m.keymap.IsEnabled(actCommentsCopy), fmt.Sprintf("%s copy %d selected", m.keymap.Primary(actCommentsCopy), selCnt)},
			footerHintPart{m.keymap.IsEnabled(actCommentsSelect), m.keymap.Primary(actCommentsSelect) + " toggle"},
			footerHintPart{true, "Esc clear"},
			footerHintPart{m.keymap.IsEnabled(actCommentsSendOne), m.keymap.Primary(actCommentsSendOne) + " send one"},
			footerHintPart{true, "Enter jump"},
		)
	}

	out := []string{ansi.Truncate(title, innerW, "…")}
	hintStyle := lipgloss.NewStyle().Foreground(m.theme.TextMuted)
	if ansi.StringWidth(rawHints)+2 <= innerW {
		out = append(out, hintStyle.Render("  "+rawHints))
	} else {
		wrapped := ansi.Wordwrap(rawHints, max(16, innerW-2), "")
		parts := strings.Split(wrapped, "\n")
		if len(parts) > 2 {
			parts = append(parts[:1], ansi.Truncate(strings.Join(parts[1:], " "), max(16, innerW-2), "…"))
		}
		for _, p := range parts {
			out = append(out, hintStyle.Render("  "+strings.TrimSpace(p)))
		}
	}
	out = append(out, "")
	return out
}

func (m Model) commentsPreviewLines(items []comments.Comment, h, innerW int) []string {
	if h < 12 || m.commentsCursor < 0 || m.commentsCursor >= len(items) {
		return nil
	}
	sel := items[m.commentsCursor]
	loc := formatCommentLoc(sel)
	divider := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render(strings.Repeat("─", innerW))
	selKind := comments.NormalizeKind(sel.Kind)
	selKindBadge := lipgloss.NewStyle().Foreground(m.commentKindColor(selKind)).Bold(true).Render("[" + string(selKind) + "]")
	previewHeader := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(sanitizeSingleLine(loc)) +
		" " + selKindBadge

	bodyW := max(12, innerW-3)
	sanBody := sanitizeSingleLine(sel.Body)
	bodyWrapped := strings.Split(ansi.Wordwrap(sanBody, bodyW, ""), "\n")
	if len(bodyWrapped) > 3 {
		tail := strings.Join(bodyWrapped[2:], " ")
		bodyWrapped = append(bodyWrapped[:2], ansi.Truncate(tail, bodyW, "…"))
	}

	previewLines := []string{divider, ansi.Truncate(previewHeader, innerW, "…")}
	bodyStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)
	for _, bl := range bodyWrapped {
		previewLines = append(previewLines, ansi.Truncate("   "+bodyStyle.Render(bl), innerW, "…"))
	}

	if strings.TrimSpace(sel.Snippet) != "" {
		snipLines := strings.Split(sel.Snippet, "\n")
		maxSnip := 3
		if len(bodyWrapped) > 1 {
			maxSnip = 2
		}
		if len(snipLines) > maxSnip {
			snipLines = snipLines[:maxSnip]
		}
		for _, sl := range snipLines {
			codeLine := "   " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(sanitizeSingleLine(sl))
			previewLines = append(previewLines, ansi.Truncate(codeLine, innerW, "…"))
		}
	}
	return previewLines
}

func (m Model) renderCommentsOverlay(h int) string {
	items := m.filteredComments()
	rect := m.modalBoxRect(modalComments, h)
	innerW := rect.innerW
	lines := m.commentsOverlayHeaderLines(innerW)
	previewLines := m.commentsPreviewLines(items, rect.innerH, innerW)
	listH := max(1, rect.innerH-len(lines)-len(previewLines))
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
			lines = append(lines, renderSelectableRow(row, innerW, i == m.commentsCursor, m.theme))
		}
	}

	targetListEnd := rect.innerH - len(previewLines)
	for len(lines) < targetListEnd {
		lines = append(lines, "")
	}
	lines = append(lines, previewLines...)
	return m.renderModalBox(lines, rect)
}

func (m Model) renderPaletteOverlay(h int) (string, *tea.Cursor) {
	items := m.filteredPaletteActions()
	rect := m.modalBoxRect(modalPalette, h)
	innerW := rect.innerW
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
	x := rect.x + borderX + 3 + cursorCol
	if m.width > 0 {
		x = min(max(0, m.width-1), x)
	}
	cursor := newBarCursor(x, rect.y+borderY+1)

	lines := []string{ansi.Truncate(title, innerW, "…"), ansi.Truncate(prompt, innerW, "…"), ""}
	listH := max(1, rect.innerH-3)
	start, end := overlayScrollWindow(m.paletteCursor, len(items), listH)

	for i := start; i < end; i++ {
		a := items[i]
		keyBadge := lipgloss.NewStyle().Foreground(m.theme.Accent).Width(13).Render(a.shortcut)
		row := "  " + keyBadge + " " + a.label
		lines = append(lines, renderSelectableRow(row, innerW, i == m.paletteCursor, m.theme))
	}
	return m.renderModalBox(lines, rect), cursor
}

const autoBranchBaseEntry = "(auto-detect default base)"

func (m Model) filteredBranchRefs() []string {
	q := strings.ToLower(strings.TrimSpace(m.branchQuery))
	all := make([]string, 0, len(m.branchRefs)+1)
	if m.branchBase != "" {
		all = append(all, autoBranchBaseEntry)
	}
	all = append(all, m.branchRefs...)
	if q == "" {
		return all
	}
	out := make([]string, 0, len(all))
	for _, ref := range all {
		if strings.Contains(strings.ToLower(ref), q) || fuzzyMatch(strings.ToLower(ref), q) {
			out = append(out, ref)
		}
	}
	return out
}

func (m Model) applyBranchBaseSelection(chosen string) (tea.Model, tea.Cmd) {
	m.branchPickerMode = false
	m.branchQuery = ""
	m.branchCursorPos = 0

	if chosen == autoBranchBaseEntry {
		m.branchBase = ""
		m.statusMsg = "Branch base: auto-detect"
	} else {
		m.branchBase = strings.TrimSpace(chosen)
		m.statusMsg = "Branch base: " + m.branchBase
	}
	if m.scope != snapshot.ScopeBranch {
		return m.switchScope(snapshot.ScopeBranch)
	}
	m.clearVisualSelection()
	m.pendingJumpLine = 0
	m.hScroll = 0
	m.loading = true
	return m, m.reloadCmd(false)
}

func (m Model) handleBranchPickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	items := m.filteredBranchRefs()
	key := msg.String()
	switch key {
	case "esc":
		m.branchPickerMode = false
		m.branchQuery = ""
		m.branchCursorPos = 0
		return m, nil
	case "ctrl+c":
		m.aborted = true
		return m, tea.Quit
	case "enter":
		if m.branchCursor >= 0 && m.branchCursor < len(items) {
			return m.applyBranchBaseSelection(items[m.branchCursor])
		}
		if q := strings.TrimSpace(m.branchQuery); q != "" {
			return m.applyBranchBaseSelection(q)
		}
		m.branchPickerMode = false
		return m, nil
	}
	if stepListCursor(&m.branchCursor, len(items), key, m.keymap, m.contentHeight()/2, false) {
		return m, nil
	}
	if editTextCursor(&m.branchQuery, &m.branchCursorPos, msg) {
		m.branchCursor = 0
	}
	return m, nil
}

func (m Model) renderBranchPickerOverlay(h int) (string, *tea.Cursor) {
	items := m.filteredBranchRefs()
	rect := m.modalBoxRect(modalBranchPicker, h)
	innerW := rect.innerW
	curLabel := "auto"
	if m.branchBase != "" {
		curLabel = m.branchBase
	}
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Switch Branch Base (current: %s)  (type ref · ↑/↓ move · Enter apply · Esc close)", sanitizeSingleLine(curLabel)),
	)
	availPromptW := max(8, innerW-8)
	visible, cursorCol := sliceTextWindow(m.branchQuery, m.branchCursorPos, availPromptW)
	prompt := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render("Base > ") +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(visible)

	borderX, borderY := 1, 1
	if m.isCompact() {
		borderX, borderY = 0, 0
	}
	x := rect.x + borderX + 8 + cursorCol
	if m.width > 0 {
		x = min(max(0, m.width-1), x)
	}
	cursor := newBarCursor(x, rect.y+borderY+1)

	lines := []string{ansi.Truncate(title, innerW, "…"), ansi.Truncate(prompt, innerW, "…"), ""}
	listH := max(1, rect.innerH-3)
	switch {
	case m.branchLoading && len(items) == 0:
		lines = append(lines, "  "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("Loading branch refs..."))
	case len(items) == 0:
		if q := strings.TrimSpace(m.branchQuery); q != "" {
			lines = append(lines, "  "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(fmt.Sprintf("Press Enter to compare against %q", q)))
		} else {
			lines = append(lines, "  "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("No other branch refs found"))
		}
	default:
		start, end := overlayScrollWindow(m.branchCursor, len(items), listH)
		for i := start; i < end; i++ {
			ref := items[i]
			marker := "  "
			if ref == m.branchBase || (m.branchBase == "" && ref == autoBranchBaseEntry) {
				marker = "* "
			}
			row := "  " + marker + sanitizeSingleLine(ref)
			lines = append(lines, renderSelectableRow(row, innerW, i == m.branchCursor, m.theme))
		}
	}
	return m.renderModalBox(lines, rect), cursor
}

func (m Model) helpBodyLines() []string {
	keyStyle := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Width(14)
	descStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)
	secStyle := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Bold(true)
	km := m.keymap

	row := func(k, d string) string {
		return "  " + keyStyle.Render(k) + descStyle.Render(d)
	}

	lines := []string{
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
		row(km.Label(actToggleSplit), "Toggle unified / split diff"),
		row(km.Primary(actToggleFullContext), "Toggle full file context / changed hunks only"),
		row(km.Primary(actToggleWrap), "Toggle long-line soft wrap"),
		row(km.Primary(actToggleAllFiles), "Toggle full repo tree / changed files only"),
		row(km.Primary(actToggleHideReviewed), "Hide / show already-reviewed ✓ files"),
		row(km.Primary(actCycleTreeSort), "Cycle file tree sort: path → risk → churn"),
		row("! C T G", "Risk badges: ! secret · C config/CI · T test del · G generated"),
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
	if isInsideRex() {
		lines = append(lines, row("Rex dock", "Toggle float ↔ right split (Rex action: rexlens_toggle_dock)"))
	}
	return lines
}

func (m Model) helpVisibleHeight() int {
	return max(1, m.modalBoxRect(modalHelp, m.contentHeight()).innerH-2)
}

func (m Model) maxHelpScroll() int {
	bodyH := m.helpVisibleHeight()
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
	rect := m.modalBoxRect(modalHelp, h)
	innerW := rect.innerW
	body := m.helpBodyLines()
	bodyH := max(1, rect.innerH-2)
	start := min(m.helpScroll, max(0, len(body)-bodyH))
	end := min(len(body), start+bodyH)

	scrollBadge := ""
	if len(body) > bodyH {
		scrollBadge = fmt.Sprintf("  [%d-%d/%d]", start+1, end, len(body))
	}
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(
		fmt.Sprintf(" Shortcuts  (%s or ↑/↓ scroll · %s or Esc close)", m.keymap.PairSlash(actDown, actUp), m.keymap.Primary(actHelp)) + scrollBadge,
	)

	lines := make([]string, 0, rect.innerH)
	lines = append(lines, ansi.Truncate(title, innerW, "…"), "")
	for i := start; i < end; i++ {
		lines = append(lines, ansi.Truncate(body[i], innerW, "…"))
	}
	return m.renderModalBox(lines, rect)
}
