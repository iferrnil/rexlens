package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func (m *Model) commitFilterRow(targetIdx int) tea.Cmd {
	m.mode = modeNone
	m.filterHasPrevState = false
	var cmd tea.Cmd
	isFile := false
	if targetIdx >= 0 && targetIdx < len(m.treeRows) {
		r := m.treeRows[targetIdx]
		isFile = !r.isDir && r.groupKind == ""
		m.treeCursor = targetIdx
		cmd = m.activateTreeRow(targetIdx)
		if isFile {
			m.activePane = focusDiff
		} else {
			m.activePane = focusFiles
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
	return cmd
}

func (m Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m.quitCmd(true)
	case "esc":
		m.cancelFilterMode()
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
		return m, m.commitFilterRow(targetIdx)
	}
	prevQuery := m.filterQuery
	if editTextCursor(&m.filterQuery, &m.filterCursor, msg) && m.filterQuery != prevQuery {
		m.treeCursor = 0
		m.fileScroll = 0
		m.rebuildTree()
	}
	return m, nil
}

func (m Model) handleGrepKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m.quitCmd(true)
	}
	if key == "esc" {
		m.mode = modeNone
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
	case key == "backspace":
		m.grepInputFocused = true
		editTextCursor(&m.grepQuery, &m.grepCursorPos, msg)
		return m, nil
	case key == "i" || m.keymap.Matches(actSearch, key):
		m.grepInputFocused = true
		return m, nil
	case m.keymap.Matches(actQuit, key):
		m.mode = modeNone
		m.grepInputFocused = false
		return m, nil
	case key == "enter":
		if m.grepCursor >= 0 && m.grepCursor < len(m.grepHits) {
			hit := m.grepHits[m.grepCursor]
			if m.isReadOnlyScope() && !m.isStaticDiffMode() {
				if _, err := snapshot.ValidateRelPath(hit.Path); err != nil {
					m.mode = modeNone
					m.statusMsg = "Invalid repository-relative path"
					return m, nil
				}
				m.mode = modeNone
				m.pushJumpPoint()
				next, cmd := m.switchScope(snapshot.ScopeUncommitted)
				nm := next.(Model)
				nm.pendingJumpPath = hit.Path
				nm.pendingJumpLine = hit.Line
				nm.statusMsg = fmt.Sprintf("Switched to %s:Changes — opening %s:%d", nm.keymap.Primary(actScopeChanges), filepath.Base(hit.Path), hit.Line)
				return nm, cmd
			}
			m.mode = modeNone
			m.pushJumpPoint()
			return m, m.openFileAtLine(hit.Path, hit.Line)
		}
		return m, nil
	}
	return m, nil
}

func (m *Model) openDiffSearch() {
	m.searchSavedAnchor = m.captureCursorAnchor()
	m.searchHasSavedAnchor = true
	m.mode = modeSearch
	m.searchCursor = utf8.RuneCountInString(m.searchQuery)
	m.activePane = focusDiff
	m.computeSearchMatches()
}

func (m *Model) previewSearchMatch(idx int) {
	if len(m.searchMatches) == 0 {
		m.searchMatchIdx = 0
		return
	}
	n := len(m.searchMatches)
	m.searchMatchIdx = ((idx % n) + n) % n
	m.cursorRow = m.searchMatches[m.searchMatchIdx]
	contextAbove := min(4, max(1, m.contentHeight()/4))
	m.diffScroll = max(0, m.cursorRow-contextAbove)
	m.clampCursor()
}

func (m Model) handleSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m.quitCmd(true)
	case "esc":
		m.mode = modeNone
		m.searchQuery = ""
		m.searchCursor = 0
		m.searchMatches = nil
		m.searchMatchIdx = 0
		m.statusMsg = ""
		m.rebuildDiffRows()
		if m.searchHasSavedAnchor {
			m.restoreCursorAnchor(m.searchSavedAnchor)
			m.searchHasSavedAnchor = false
		}
		return m, nil
	case "down", "ctrl+n":
		if len(m.searchMatches) > 0 {
			m.previewSearchMatch(m.searchMatchIdx + 1)
		}
		return m, nil
	case "up", "ctrl+p":
		if len(m.searchMatches) > 0 {
			m.previewSearchMatch(m.searchMatchIdx - 1)
		}
		return m, nil
	case "enter":
		if strings.TrimSpace(m.searchQuery) == "" {
			m.mode = modeNone
			m.searchHasSavedAnchor = false
			m.rebuildDiffRows()
			return m, nil
		}
		m.computeSearchMatches()
		if len(m.searchMatches) == 0 {
			return m, nil
		}
		m.mode = modeNone
		m.searchHasSavedAnchor = false
		m.rebuildDiffRows()
		m.jumpSearchMatch(0)
		return m, nil
	}
	prevQuery := m.searchQuery
	if editTextCursor(&m.searchQuery, &m.searchCursor, msg) && m.searchQuery != prevQuery {
		m.computeSearchMatches()
		if len(m.searchMatches) > 0 {
			m.previewSearchMatch(0)
		} else {
			m.searchMatchIdx = 0
			if strings.TrimSpace(m.searchQuery) == "" && m.searchHasSavedAnchor {
				m.restoreCursorAnchor(m.searchSavedAnchor)
			}
		}
	}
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

func (m *Model) resetCommentComposer() {
	m.mode = modeNone
	m.commentGeneral = false
	m.commentEditID = ""
	m.commentKind = comments.KindIssue
	m.commentInput = ""
	m.commentCursor = 0
	m.commentTarget = nil
	m.commentEndLine = 0
	m.commentRangeSnippet = ""
	m.visualMode = false
}

func (m *Model) closeCommentsOverlay() {
	m.commentsSelected = map[string]bool{}
	m.commentsDeleteConfirmID = ""
	m.commentsPruneConfirm = false
	m.mode = modeNone
}

func (m *Model) closePaletteOverlay() {
	m.mode = modeNone
	m.paletteQuery = ""
	m.paletteCursorPos = 0
}

func (m *Model) closeBranchPickerOverlay() {
	m.mode = modeNone
	m.branchQuery = ""
	m.branchCursorPos = 0
}

func (m Model) handleCommentKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m.quitCmd(true)
	case "tab":
		m.commentKind = comments.NextKind(m.commentKind)
		return m, nil
	case "esc":
		m.resetCommentComposer()
		m.statusMsg = "Comment cancelled"
		return m, nil
	case "shift+enter", "alt+enter", "ctrl+j":
		if m.isCompact() {
			insertTextAtCursor(&m.commentInput, &m.commentCursor, " ")
			return m, nil
		}
		insertNewlineAtCursor(&m.commentInput, &m.commentCursor)
		return m, nil
	case "up":
		if !m.isCompact() {
			m.commentCursor = moveCursorVertical(m.commentInput, m.commentCursor, -1)
			return m, nil
		}
		return m, nil
	case "down":
		if !m.isCompact() {
			m.commentCursor = moveCursorVertical(m.commentInput, m.commentCursor, 1)
			return m, nil
		}
		return m, nil
	case "enter":
		body := strings.TrimSpace(m.commentInput)
		editID := m.commentEditID
		isGeneral := m.commentGeneral
		kind := comments.NormalizeKind(m.commentKind)
		target := m.commentTarget
		endLine := m.commentEndLine
		snippet := m.commentRangeSnippet
		m.resetCommentComposer()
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
	return len(m.selectedCommentsList())
}

func (m Model) selectedCommentsList() []comments.Comment {
	if len(m.commentsSelected) == 0 {
		return nil
	}
	visible := m.filteredComments()
	out := make([]comments.Comment, 0, min(len(m.commentsSelected), len(visible)))
	for _, c := range visible {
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
		m.closeCommentsOverlay()
		return m, nil
	case "ctrl+c":
		return m.quitCmd(true)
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
			m.closeCommentsOverlay()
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
				nextModel, cmd := m.sendCommentsToPane(sel, "selected")
				if nm, ok := nextModel.(Model); ok && cmd != nil {
					nm.commentsSelected = map[string]bool{}
					return nm, cmd
				}
				return nextModel, cmd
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
		m.closeCommentsOverlay()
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

type paletteSpec struct {
	id       string
	label    string
	keywords string
	act      KeyAction // primary shortcut & default dispatchMainAction when run == nil
	seqAct   KeyAction // optional second action for SeqLabel(act, seqAct)
	scope    snapshot.Scope
	enabled  func(Model) bool
	run      func(Model) (tea.Model, tea.Cmd)
}

func canSwitchScope(m Model) bool {
	return m.reviewFile == "" && !m.isStaticDiffMode()
}

var paletteSpecs = []paletteSpec{
	{id: "send-comments", label: "Send Open Comments to Source Pane", keywords: "send paste agy claude codex pane comments review submit", act: actCommentsPanel, seqAct: actCommentsSend, enabled: Model.canComment, run: Model.sendOpenCommentsToPane},
	{id: "comments", label: "Open Comments Panel", keywords: "comments list review preview jump", act: actCommentsPanel, enabled: Model.canComment},
	{id: "add-general-comment", label: "Add General (Overall) Review Comment", keywords: "general overall architecture review comment", act: actCommentsPanel, seqAct: actCommentsAddGeneral, enabled: Model.canComment, run: Model.startGeneralComment},
	{id: "copy-comments", label: "Copy All Open Comments as Markdown", keywords: "copy export markdown agent send comments", act: actCommentsPanel, seqAct: actCommentsCopy, enabled: Model.canComment, run: Model.copyOpenCommentsMarkdown},
	{id: "clean-comments", label: "Prune Sent / Resolved / Stale Comments", keywords: "clean prune clear sent resolved stale comments", act: actCommentsPanel, seqAct: actCommentsPrune, enabled: Model.canComment, run: func(m Model) (tea.Model, tea.Cmd) { return m, m.pruneCompletedCommentsCmd() }},
	{id: "add-comment", label: "Add Inline Comment on Current Line", keywords: "comment note review", act: actAddComment, enabled: Model.canComment, run: Model.startComment},
	{id: "toggle-reviewed", label: "Toggle File Reviewed ✓", keywords: "reviewed viewed check mark file done", act: actToggleReviewed, enabled: Model.canReviewMark, run: Model.toggleCurrentFileReviewed},
	{id: "toggle-hide-reviewed", label: "Toggle Hide Reviewed Files ✓", keywords: "hide filter unreviewed pending files", act: actToggleHideReviewed, enabled: Model.canReviewMark},
	{id: "cycle-tree-sort", label: "Cycle File Tree Sort (Path / Risk / Churn)", keywords: "sort order risk churn path sidebar", act: actCycleTreeSort, enabled: Model.canSortTree},
	{id: "copy-code", label: "Copy Selected Code (Plain)", keywords: "copy code snippet plain text", act: actCopyCode, run: Model.copySelectedCode},
	{id: "next-change", label: "Jump to Next Change Block", keywords: "next change hunk diff jump", act: actNextChange},
	{id: "prev-change", label: "Jump to Previous Change Block", keywords: "prev previous change hunk diff jump", act: actPrevChange},
	{id: "search-file", label: "Search in Current File", keywords: "find search file", act: actSearch, run: func(m Model) (tea.Model, tea.Cmd) {
		m.openDiffSearch()
		return m, nil
	}},
	{id: "search-repo", label: "Search Across Repository", keywords: "grep rg find repo global", act: actRepoSearch, enabled: Model.canUseSidebar, run: func(m Model) (tea.Model, tea.Cmd) {
		m.mode = modeGrep
		m.grepInputFocused = true
		m.grepCursorPos = utf8.RuneCountInString(m.grepQuery)
		return m, nil
	}},
	{id: "filter-tree", label: "Filter File Tree (Quick Open)", keywords: "file tree filter quick open", act: actQuickOpen, enabled: Model.canUseSidebar, run: func(m Model) (tea.Model, tea.Cmd) {
		m.openQuickOpen()
		return m, nil
	}},
	{id: "split", label: "Toggle Split / Unified Diff", keywords: "split unified side view", act: actToggleSplit, enabled: Model.canToggleSplit},
	{id: "full-context", label: "Toggle Full File / Changed Hunks Only", keywords: "full context hunks diff", act: actToggleFullContext, enabled: Model.canToggleFullContext},
	{id: "wrap", label: "Toggle Soft Line Wrap", keywords: "wrap long lines", act: actToggleWrap, enabled: func(m Model) bool { return !m.isSplitActive() }},
	{id: "tree-mode", label: "Toggle Full Repo Tree / Changed Only", keywords: "all changed files tree", act: actToggleAllFiles, enabled: Model.canToggleAllFiles},
	{id: "sidebar", label: "Toggle Sidebar Visibility", keywords: "sidebar tree hide show", act: actToggleSidebar, enabled: Model.canUseSidebar},
	{id: "flip-sidebar", label: "Flip Sidebar Left / Right", keywords: "flip sidebar left right", act: actFlipSidebar, enabled: Model.canUseSidebar},
	{id: "copy-loc", label: "Copy Current path:line", keywords: "copy path line location", act: actCopyLocation, run: Model.copyCurrentLocation},
	{id: "editor", label: "Open Current File in $EDITOR", keywords: "edit vim nvim editor", act: actEdit, enabled: Model.canOpenEditor, run: Model.openExternalEditor},
	{id: "revert-hunk", label: "Revert Current Hunk", keywords: "revert discard undo hunk", act: actRevertHunk, enabled: Model.canRevert, run: Model.revertCurrentHunk},
	{id: "revert-file", label: "Revert Entire File", keywords: "revert discard undo file", act: actRevertFile, enabled: Model.canRevert, run: Model.revertCurrentFile},
	{id: "reload", label: "Reload Git Diff", keywords: "reload refresh git diff", act: actReload},
	{id: "scope-uncommitted", label: "Switch Scope: Changes", keywords: "uncommitted changes working tree scope", act: actScopeChanges, scope: snapshot.ScopeUncommitted, enabled: canSwitchScope},
	{id: "cycle-changes-filter", label: "Cycle Changes Filter (All / Staged / Unstaged)", keywords: "staged unstaged index cached changes filter", act: actCycleChangesFilter, enabled: func(m Model) bool { return canSwitchScope(m) && m.scope == snapshot.ScopeUncommitted }},
	{id: "changes-staged", label: "Show Staged Changes Only (HEAD → Index)", keywords: "staged index cached changes commit", enabled: canSwitchScope, run: func(m Model) (tea.Model, tea.Cmd) { return m.setChangesFilter(snapshot.ChangesStaged) }},
	{id: "changes-unstaged", label: "Show Unstaged Changes Only (Index → Worktree)", keywords: "unstaged worktree dirty changes", enabled: canSwitchScope, run: func(m Model) (tea.Model, tea.Cmd) { return m.setChangesFilter(snapshot.ChangesUnstaged) }},
	{id: "changes-all", label: "Show All Uncommitted Changes (HEAD → Worktree)", keywords: "all uncommitted changes reset filter", enabled: func(m Model) bool { return canSwitchScope(m) && m.changesFilter != snapshot.ChangesAll }, run: func(m Model) (tea.Model, tea.Cmd) { return m.setChangesFilter(snapshot.ChangesAll) }},
	{id: "scope-commit", label: "Switch Scope: Commits (Read-Only)", keywords: "commit history log scope", act: actScopeCommits, scope: snapshot.ScopeCommit, enabled: canSwitchScope},
	{id: "scope-branch", label: "Switch Scope: Branch Diff (vs base)", keywords: "branch main master pr review scope", act: actScopeBranch, scope: snapshot.ScopeBranch, enabled: canSwitchScope},
	{id: "select-branch-base", label: "Switch Branch Diff Base Ref (3:Branch)", keywords: "branch base ref develop main origin compare", enabled: canSwitchScope, run: func(m Model) (tea.Model, tea.Cmd) {
		m.mode = modeBranchPicker
		m.branchQuery = ""
		m.branchCursorPos = 0
		m.branchCursor = 0
		m.branchLoading = true
		return m, loadBranchRefsCmd(m.repoDir)
	}},
	{id: "scope-last-turn", label: "Switch Scope: Turns", keywords: "turn snapshot agent scope", act: actScopeTurns, scope: snapshot.ScopeLastTurn, enabled: func(m Model) bool { return canSwitchScope(m) && len(m.turns) > 0 }},
	{id: "cycle-diff-theme", label: "Cycle Diff Color Theme", keywords: "theme color palette diff github catppuccin tokyo nord minimal", run: func(m Model) (tea.Model, tea.Cmd) {
		m.themeCfg.DiffTheme = NextDiffTheme(m.themeCfg.DiffTheme)
		m.theme = newThemeWithConfig(m.theme.IsDark, m.themeCfg)
		m.rebuildDiffRows()
		m.statusMsg = fmt.Sprintf("Diff color theme: %s", m.theme.DiffThemeName)
		return m, nil
	}},
	{id: "cycle-icons", label: "Cycle Sidebar Icons (unicode/nerd/none)", keywords: "icons sidebar tree nerd unicode none", run: func(m Model) (tea.Model, tea.Cmd) {
		m.iconMode = NextIconMode(m.iconMode)
		m.statusMsg = fmt.Sprintf("Sidebar icons: %s", m.iconMode)
		return m, nil
	}},
	{id: "help", label: "Show All Shortcuts", keywords: "help shortcuts keys", act: actHelp, run: func(m Model) (tea.Model, tea.Cmd) {
		m.mode = modeHelp
		m.helpScroll = 0
		return m, nil
	}},
}

func (s paletteSpec) shortcut(km Keymap) string {
	if s.seqAct != actNone {
		return km.SeqLabel(s.act, s.seqAct)
	}
	if s.act != actNone {
		return km.Primary(s.act)
	}
	return ""
}

func (m Model) availablePaletteActions() []paletteAction {
	actions := make([]paletteAction, 0, len(paletteSpecs))
	for i := range paletteSpecs {
		s := &paletteSpecs[i]
		if s.enabled == nil || s.enabled(m) {
			actions = append(actions, paletteAction{
				id:       s.id,
				label:    s.label,
				shortcut: s.shortcut(m.keymap),
				keywords: s.keywords,
			})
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
		} else if fuzzyMatchFold(a.label, q) {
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
		m.closePaletteOverlay()
		return m, nil
	case "ctrl+c":
		return m.quitCmd(true)
	case "enter":
		m.closePaletteOverlay()
		if m.paletteCursor >= 0 && m.paletteCursor < len(items) {
			return m.executePaletteAction(items[m.paletteCursor].id)
		}
		return m, nil
	}
	if stepListCursor(&m.paletteCursor, len(items), key, m.keymap, m.contentHeight()/2, false) {
		return m, nil
	}
	prevQuery := m.paletteQuery
	if editTextCursor(&m.paletteQuery, &m.paletteCursorPos, msg) && m.paletteQuery != prevQuery {
		m.paletteCursor = 0
	}
	return m, nil
}

func (m Model) executePaletteAction(id string) (tea.Model, tea.Cmd) {
	for i := range paletteSpecs {
		s := &paletteSpecs[i]
		if s.id != id {
			continue
		}
		if s.run != nil {
			return s.run(m)
		}
		if s.scope != "" {
			return m.switchScope(s.scope)
		}
		if s.act != actNone {
			return m.dispatchMainAction(s.act)
		}
		return m, nil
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
	modalComment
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
	if m.isCompact() || (kind != modalComment && (m.width < 90 || m.height < 20)) {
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
	case modalComment:
		boxW = min(92, max(56, (m.width*74)/100))
		boxH = min(11, max(8, bodyH-2))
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

func (m Model) handleModalListClick(rect modalRect, x, y, hdrLines, footerLines, count int, cursor *int) (outside, hit, activate bool) {
	if m.isOutsideModal(rect, x, y) {
		return true, false, false
	}
	borderY := 1
	if m.isCompact() {
		borderY = 0
	}
	listTop := m.overlayHeaderLines() + rect.y + borderY + hdrLines
	rel := y - listTop
	listH := max(1, rect.innerH-hdrLines-footerLines)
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

// handleOverlayClick maps a left mouse click inside an active list overlay
// to selecting or activating (when clicking the already-selected row) that item.
func (m Model) handleOverlayClick(x, y int) (tea.Model, tea.Cmd) {
	h := m.contentHeight()
	switch m.mode {
	case modePalette:
		rect := m.modalBoxRect(modalPalette, h)
		items := m.filteredPaletteActions()
		outside, _, activate := m.handleModalListClick(rect, x, y, 3, 0, len(items), &m.paletteCursor)
		if outside {
			m.closePaletteOverlay()
			return m, nil
		}
		if activate {
			return m.handlePaletteKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
		return m, nil
	case modeBranchPicker:
		rect := m.modalBoxRect(modalBranchPicker, h)
		items := m.filteredBranchRefs()
		outside, _, activate := m.handleModalListClick(rect, x, y, 3, 0, len(items), &m.branchCursor)
		if outside {
			m.closeBranchPickerOverlay()
			return m, nil
		}
		if activate {
			return m.handleBranchPickerKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
		return m, nil
	case modeGrep:
		rect := m.modalBoxRect(modalGrep, h)
		wasInputFocused := m.grepInputFocused
		outside, hit, activate := m.handleModalListClick(rect, x, y, 3, 0, len(m.grepHits), &m.grepCursor)
		if outside {
			m.mode = modeNone
			m.grepInputFocused = false
			return m, nil
		}
		borderY := 1
		if m.isCompact() {
			borderY = 0
		}
		promptY := m.overlayHeaderLines() + rect.y + borderY + 1
		if y == promptY {
			m.grepInputFocused = true
			m.grepCursorPos = utf8.RuneCountInString(m.grepQuery)
			return m, nil
		}
		if hit {
			m.grepInputFocused = false
			if activate && !wasInputFocused {
				return m.handleGrepKey(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
		}
		return m, nil
	case modeCommentsList:
		rect := m.modalBoxRect(modalComments, h)
		items := m.filteredComments()
		hdrCount := len(m.commentsOverlayHeaderLines(rect.innerW))
		previewH := len(m.commentsPreviewLines(items, rect.innerH, rect.innerW))
		outside, hit, activate := m.handleModalListClick(rect, x, y, hdrCount, previewH, len(items), &m.commentsCursor)
		if outside {
			m.closeCommentsOverlay()
			return m, nil
		}
		borderX := 1
		if m.isCompact() {
			borderX = 0
		}
		onCheckbox := x >= rect.x+borderX+1 && x <= rect.x+borderX+5
		if hit {
			if m.commentsDeleteConfirmID != "" || m.commentsPruneConfirm {
				m.commentsDeleteConfirmID = ""
				m.commentsPruneConfirm = false
				m.statusMsg = ""
			}
			if onCheckbox && m.commentsCursor >= 0 && m.commentsCursor < len(items) {
				if m.commentsSelected == nil {
					m.commentsSelected = map[string]bool{}
				}
				id := items[m.commentsCursor].ID
				if m.commentsSelected[id] {
					delete(m.commentsSelected, id)
				} else {
					m.commentsSelected[id] = true
				}
				return m, nil
			}
		}
		if activate {
			return m.handleCommentsListKey(tea.KeyPressMsg{Code: tea.KeyEnter})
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

func (m Model) renderModalPromptHeader(rect modalRect, titleText, promptLabel, query string, cursorPos int, showCursor bool, suffix string) ([]string, *tea.Cursor) {
	innerW := rect.innerW
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(titleText)
	prefixW := 1 + ansi.StringWidth(promptLabel)
	availW := max(8, innerW-prefixW-ansi.StringWidth(suffix))
	queryRendered := ansi.Truncate(query, availW, "…")
	var cursor *tea.Cursor
	if showCursor {
		visible, cursorCol := sliceTextWindow(query, cursorPos, availW)
		queryRendered = visible
		borderX, borderY := 1, 1
		if m.isCompact() {
			borderX, borderY = 0, 0
		}
		x := rect.x + borderX + prefixW + cursorCol
		if m.width > 0 {
			x = min(max(0, m.width-1), x)
		}
		cursor = newBarCursor(x, rect.y+borderY+1)
	}
	prompt := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(promptLabel) +
		lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(queryRendered)
	if suffix != "" {
		prompt += lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(suffix)
	}
	return []string{ansi.Truncate(title, innerW, "…"), ansi.Truncate(prompt, innerW, "…"), ""}, cursor
}

func (m Model) commentComposerTitle(includeFile bool) string {
	switch {
	case m.commentGeneral:
		if includeFile {
			return " General Review Comment "
		}
		return " General "
	case m.commentEditID != "":
		if includeFile {
			return " Edit Comment "
		}
		return " Edit "
	case m.commentTarget != nil:
		lineNo := m.commentTarget.NewLine
		if m.commentTarget.Kind == snapshot.LineDel {
			lineNo = m.commentTarget.OldLine
		}
		loc := fmt.Sprintf(":%d", lineNo)
		if m.commentEndLine > lineNo {
			loc = fmt.Sprintf(":%d-%d", lineNo, m.commentEndLine)
		}
		if includeFile && m.selectedPath != "" {
			return fmt.Sprintf(" Comment %s%s ", sanitizeSingleLine(filepath.Base(m.selectedPath)), loc)
		}
		return fmt.Sprintf(" Comment %s ", loc)
	default:
		return " Comment "
	}
}

func (m Model) commentKindAtX(rect modalRect, x, y int) (comments.Kind, bool) {
	if !rect.floating {
		return "", false
	}
	kindY := m.overlayHeaderLines() + rect.y + 1 + 1
	if y != kindY {
		return "", false
	}
	if rect.innerW < 44 {
		if x >= rect.x+2 && x <= rect.x+14 {
			return comments.NextKind(m.commentKind), true
		}
		return "", false
	}
	kinds := []comments.Kind{
		comments.KindIssue,
		comments.KindQuestion,
		comments.KindSuggestion,
		comments.KindNit,
	}
	curX := rect.x + 2
	for _, k := range kinds {
		w := len(k) + 2
		if x >= curX && x < curX+w {
			return k, true
		}
		curX += w
	}
	return "", false
}

func (m Model) renderCommentOverlay(rect modalRect) (string, *tea.Cursor) {
	innerW := rect.innerW
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(m.commentComposerTitle(true))
	hint := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  Enter save · Shift+Enter ↵ · Esc")
	line0 := ansi.Truncate(title+hint, innerW, "…")

	line1 := " " + m.renderKindSelector(m.commentKind, innerW >= 44) +
		"  " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("(Tab/click)")
	line1 = ansi.Truncate(line1, innerW, "…")

	line2 := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render(strings.Repeat("─", innerW))
	if strings.TrimSpace(m.commentRangeSnippet) != "" {
		firstLine := ""
		for _, sl := range strings.Split(m.commentRangeSnippet, "\n") {
			if tr := strings.TrimSpace(sl); tr != "" {
				firstLine = tr
				break
			}
		}
		if firstLine == "" {
			firstLine = strings.Split(m.commentRangeSnippet, "\n")[0]
		}
		line2 = ansi.Truncate(" "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("│ "+sanitizeSingleLine(firstLine)), innerW, "…")
	}

	inputH := max(2, rect.innerH-3)
	textW := max(8, innerW-2)
	wrapped, curRow, curCol := wrapTextWithCursor(m.commentInput, m.commentCursor, textW, inputH)

	lines := make([]string, 0, rect.innerH)
	lines = append(lines, line0, line1, line2)
	textStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)
	if m.commentInput == "" {
		lines = append(lines, ansi.Truncate(" "+lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("Write review comment…"), innerW, "…"))
	} else {
		for _, wl := range wrapped {
			lines = append(lines, ansi.Truncate(" "+textStyle.Render(wl), innerW, "…"))
		}
	}

	borderX, borderY := 1, 1
	if m.isCompact() {
		borderX, borderY = 0, 0
	}
	cx := rect.x + borderX + 1 + curCol
	if m.width > 0 {
		cx = min(max(0, m.width-1), cx)
	}
	cy := rect.y + borderY + 3 + curRow
	return m.renderModalBox(lines, rect), newBarCursor(cx, cy)
}

func (m Model) renderGrepOverlay(h int) (string, *tea.Cursor) {
	return m.renderGrepOverlayRect(m.modalBoxRect(modalGrep, h))
}

func (m Model) renderGrepOverlayRect(rect modalRect) (string, *tea.Cursor) {
	innerW := rect.innerW
	closeHint := "Esc close"
	if m.keymap.IsEnabled(actQuit) {
		closeHint = fmt.Sprintf("Esc/%s close", m.keymap.Primary(actQuit))
	}
	titleText := fmt.Sprintf(" Repo Search (%s)  (Enter search/open · Tab toggle input/list · ↑/↓/%s move · %s)", m.keymap.Primary(actRepoSearch), m.keymap.PairSlash(actDown, actUp), closeHint)
	countSuffix := fmt.Sprintf("   (%d matches)", len(m.grepHits))
	switch {
	case m.grepLoading:
		countSuffix = "   (searching…)"
	case m.grepTruncated:
		countSuffix = fmt.Sprintf("   (%d+ matches, truncated)", len(m.grepHits))
	}
	lines, cursor := m.renderModalPromptHeader(rect, titleText, "Query > ", m.grepQuery, m.grepCursorPos, m.grepInputFocused, countSuffix)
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
	openSummary := fmt.Sprintf(" Comments · %d open / %d total  ", m.openCommentCount(), len(m.comments))
	if agentOpen := m.openAgentCommentCount(); agentOpen > 0 {
		openSummary = fmt.Sprintf(" Comments · %d open (%d agent) / %d total  ", m.openCommentCount(), agentOpen, len(m.comments))
	}
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(openSummary) +
		lipgloss.NewStyle().Background(m.theme.AccentBg).Foreground(m.theme.TextPrimary).Render(fmt.Sprintf(" Filter: %s (%s) ", filterLabel, m.keymap.Label(actCommentsFilter)))
	if selCnt > 0 {
		title += " " + lipgloss.NewStyle().Background(m.theme.StatusAdd).Foreground(m.theme.TextPrimary).Bold(true).
			Render(fmt.Sprintf(" Selected: %d ", selCnt))
	}
	rawHints := joinEnabledHints(
		footerHintPart{true, "Enter jump"},
		footerHintPart{m.keymap.IsEnabled(actCommentsSend), m.keymap.Primary(actCommentsSend) + " send open"},
		footerHintPart{m.keymap.IsEnabled(actCommentsSelect), m.keymap.Primary(actCommentsSelect) + " select"},
		footerHintPart{m.keymap.IsEnabled(actCommentsAddGeneral), m.keymap.Primary(actCommentsAddGeneral) + " general"},
		footerHintPart{m.keymap.IsEnabled(actCommentsEdit), m.keymap.Primary(actCommentsEdit) + " edit"},
		footerHintPart{m.keymap.IsEnabled(actCommentsDelete), m.keymap.Primary(actCommentsDelete) + " del"},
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
		for _, p := range wrapClampedLines(rawHints, max(16, innerW-2), 2) {
			out = append(out, hintStyle.Render("  "+strings.TrimSpace(p)))
		}
	}
	out = append(out, "")
	return out
}

func compactReviewContext(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if line, _, ok := strings.Cut(s, "\n"); ok {
		s = line
	}
	s = strings.TrimSpace(strings.TrimPrefix(s, "Review Context:"))
	s = strings.ReplaceAll(s, "`", "")
	return sanitizeSingleLine(s)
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
	authorTag := ""
	if ab := m.renderCommentAuthorBadge(sel); ab != "" {
		authorTag = " " + ab
	}
	previewHeader := " " + lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(sanitizeSingleLine(loc)) +
		authorTag + " " + selKindBadge
	if ctxTag := compactReviewContext(sel.ReviewContext); ctxTag != "" {
		previewHeader += "  " + lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("· "+ctxTag)
	}

	bodyW := max(12, innerW-3)
	bodyWrapped := wrapClampedLines(sanitizeSingleLine(sel.Body), bodyW, 3)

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
	return m.renderCommentsOverlayRect(m.modalBoxRect(modalComments, h))
}

func (m Model) renderCommentsOverlayRect(rect modalRect) string {
	items := m.filteredComments()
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
			checkBox := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("[ ]")
			if m.commentsSelected[c.ID] {
				checkBox = lipgloss.NewStyle().Foreground(m.theme.StatusAdd).Bold(true).Render("[✓]")
			}
			badge := lipgloss.NewStyle().Foreground(m.commentStatusColor(c.Status)).Bold(true).Width(10).Render("[" + string(c.Status) + "]")
			authorTag := ""
			if ab := m.renderCommentAuthorBadge(c); ab != "" {
				authorTag = ab + " "
			}
			k := comments.NormalizeKind(c.Kind)
			kindBadge := lipgloss.NewStyle().Foreground(m.commentKindColor(k)).Bold(true).Render("[" + string(k) + "]")
			loc := sanitizeSingleLine(formatCommentLoc(c))
			locStr := lipgloss.NewStyle().Foreground(m.theme.Accent).Render(loc)
			row := "  " + checkBox + " " + badge + " " + authorTag + kindBadge + " " + locStr + "  " + sanitizeSingleLine(c.Body)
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

func (m Model) renderPaletteOverlay(rect modalRect) (string, *tea.Cursor) {
	items := m.filteredPaletteActions()
	innerW := rect.innerW
	titleText := fmt.Sprintf(" Command Palette (%s)  (type to filter · ↑/↓ move · Enter run · Esc close)", m.keymap.Primary(actCommandPalette))
	lines, cursor := m.renderModalPromptHeader(rect, titleText, "> ", m.paletteQuery, m.paletteCursorPos, true, "")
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
		if fuzzyMatchFold(ref, q) {
			out = append(out, ref)
		}
	}
	return out
}

func (m Model) applyBranchBaseSelection(chosen string) (tea.Model, tea.Cmd) {
	m.closeBranchPickerOverlay()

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
		m.closeBranchPickerOverlay()
		return m, nil
	case "ctrl+c":
		return m.quitCmd(true)
	case "enter":
		if m.branchCursor >= 0 && m.branchCursor < len(items) {
			return m.applyBranchBaseSelection(items[m.branchCursor])
		}
		if q := strings.TrimSpace(m.branchQuery); q != "" {
			return m.applyBranchBaseSelection(q)
		}
		m.mode = modeNone
		return m, nil
	}
	if stepListCursor(&m.branchCursor, len(items), key, m.keymap, m.contentHeight()/2, false) {
		return m, nil
	}
	prevQuery := m.branchQuery
	if editTextCursor(&m.branchQuery, &m.branchCursorPos, msg) && m.branchQuery != prevQuery {
		m.branchCursor = 0
	}
	return m, nil
}

func (m Model) renderBranchPickerOverlay(rect modalRect) (string, *tea.Cursor) {
	items := m.filteredBranchRefs()
	innerW := rect.innerW
	curLabel := "auto"
	if m.branchBase != "" {
		curLabel = m.branchBase
	}
	titleText := fmt.Sprintf(" Switch Branch Base (current: %s)  (type ref · ↑/↓ move · Enter apply · Esc close)", sanitizeSingleLine(curLabel))
	lines, cursor := m.renderModalPromptHeader(rect, titleText, "Base > ", m.branchQuery, m.branchCursorPos, true, "")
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
		row(km.Primary(actCycleChangesFilter), "Cycle 1:Changes filter: all → staged → unstaged"),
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

func (m Model) renderHelpOverlay(rect modalRect) string {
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
