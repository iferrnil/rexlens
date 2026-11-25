package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexeditor/internal/comments"
	"github.com/lang/rexeditor/internal/fsatomic"
	"github.com/lang/rexeditor/internal/snapshot"
)

func (m Model) selectedRowBounds() (int, int) {
	if !m.visualMode {
		return m.cursorRow, m.cursorRow
	}
	if m.visualAnchor <= m.cursorRow {
		return m.visualAnchor, m.cursorRow
	}
	return m.cursorRow, m.visualAnchor
}

func (m Model) startComment() (tea.Model, tea.Cmd) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return m, nil
	}

	lo, hi := m.selectedRowBounds()
	var firstLine *snapshot.DiffLine
	lastLineNo := 0
	var snippetLines []string
	var prevLine *snapshot.DiffLine

	for i := lo; i <= hi && i < len(m.rows); i++ {
		l := m.rows[i].line
		if l == nil || l == prevLine {
			continue
		}
		prevLine = l
		if firstLine == nil {
			lc := *l
			firstLine = &lc
		}
		ln := l.NewLine
		if firstLine.Kind == snapshot.LineDel {
			ln = l.OldLine
		}
		if ln > lastLineNo {
			lastLineNo = ln
		}
		snippetLines = append(snippetLines, l.Text)
	}

	if firstLine == nil {
		m.statusMsg = "Move cursor to a code line to add a comment"
		return m, nil
	}

	startNo := firstLine.NewLine
	if firstLine.Kind == snapshot.LineDel {
		startNo = firstLine.OldLine
	}
	if lastLineNo < startNo {
		lastLineNo = startNo
	}

	m.commentMode = true
	m.commentGeneral = false
	m.commentEditID = ""
	m.commentKind = comments.KindIssue
	m.commentInput = ""
	m.commentCursor = 0
	m.commentTarget = firstLine
	m.commentEndLine = lastLineNo
	m.commentRangeSnippet = strings.Join(snippetLines, "\n")
	m.statusMsg = ""
	return m, nil
}

func (m Model) startGeneralComment() (tea.Model, tea.Cmd) {
	m.commentsListMode = false
	m.commentMode = true
	m.commentGeneral = true
	m.commentEditID = ""
	m.commentKind = comments.KindIssue
	m.commentInput = ""
	m.commentCursor = 0
	m.commentTarget = nil
	m.commentEndLine = 0
	m.commentRangeSnippet = ""
	m.statusMsg = ""
	return m, nil
}

func (m Model) startEditComment(id string) (tea.Model, tea.Cmd) {
	for _, c := range m.comments {
		if c.ID == id {
			m.commentsListMode = false
			m.commentMode = true
			m.commentGeneral = false
			m.commentEditID = id
			m.commentKind = comments.NormalizeKind(c.Kind)
			m.commentInput = c.Body
			m.commentCursor = runeLen(c.Body)
			m.commentTarget = nil
			m.statusMsg = ""
			return m, nil
		}
	}
	return m, nil
}

func (m Model) copyCurrentLocation() (tea.Model, tea.Cmd) {
	if m.selectedPath == "" || len(m.rows) == 0 {
		return m, nil
	}

	lo, hi := m.selectedRowBounds()
	startNo, endNo := 0, 0
	for i := lo; i <= hi && i < len(m.rows); i++ {
		l := m.rows[i].line
		if l == nil {
			continue
		}
		ln := l.NewLine
		if ln == 0 {
			ln = l.OldLine
		}
		if ln > 0 {
			if startNo == 0 || ln < startNo {
				startNo = ln
			}
			if ln > endNo {
				endNo = ln
			}
		}
	}

	loc := m.selectedPath
	if startNo > 0 && endNo > startNo {
		loc = fmt.Sprintf("%s:%d-%d", m.selectedPath, startNo, endNo)
	} else if startNo > 0 {
		loc = fmt.Sprintf("%s:%d", m.selectedPath, startNo)
	}

	m.visualMode = false
	if err := copyToClipboard(loc); err != nil {
		m.statusMsg = "Copy failed: " + err.Error()
		return m, nil
	}
	m.statusMsg = "Copied " + loc
	return m, nil
}

func (m Model) extractSelectedCode() (string, int) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return "", 0
	}
	lo, hi := m.selectedRowBounds()
	lines := make([]string, 0, hi-lo+1)
	var prevLine *snapshot.DiffLine
	for i := lo; i <= hi && i < len(m.rows); i++ {
		l := m.rows[i].line
		if l == nil || l == prevLine {
			continue
		}
		prevLine = l
		lines = append(lines, l.Text)
	}
	return strings.Join(lines, "\n"), len(lines)
}

func (m Model) copySelectedCode() (tea.Model, tea.Cmd) {
	code, count := m.extractSelectedCode()
	if count == 0 {
		m.statusMsg = "Move cursor to a code line to copy code"
		return m, nil
	}
	m.visualMode = false
	if err := copyToClipboard(code); err != nil {
		m.statusMsg = "Copy failed: " + err.Error()
		return m, nil
	}
	m.statusMsg = fmt.Sprintf("Copied %d line(s) of code to clipboard", count)
	return m, nil
}

func (m Model) copyOpenCommentsMarkdown() (tea.Model, tea.Cmd) {
	md := comments.FormatMarkdownWithOptions(m.comments, comments.FormatOptions{Compact: m.compactExport})
	if md == "" {
		m.statusMsg = "No open comments to copy"
		return m, nil
	}
	if err := copyToClipboard(md); err != nil {
		m.statusMsg = "Copy failed: " + err.Error()
		return m, nil
	}
	modeTag := ""
	if m.compactExport {
		modeTag = " (compact)"
	}
	m.statusMsg = fmt.Sprintf("Copied %d open comment(s)%s as Markdown to clipboard", m.openCommentCount(), modeTag)
	return m, nil
}

func (m Model) sendOpenCommentsToPane() (tea.Model, tea.Cmd) {
	md := comments.FormatMarkdownWithOptions(m.comments, comments.FormatOptions{Compact: m.compactExport})
	if md == "" {
		if len(m.comments) > 0 {
			m.statusMsg = "No unsent open comments (press t on a [sent] comment to re-open)"
		} else {
			m.statusMsg = "No open comments to send"
		}
		return m, nil
	}
	sentIDs := make([]string, 0, len(m.comments))
	for _, c := range m.comments {
		if c.Status == comments.StatusOpen {
			sentIDs = append(sentIDs, c.ID)
		}
	}
	openCnt := len(sentIDs)
	repoDir := m.repoDir
	memoryOnly := m.memoryComments
	existingMem := slices.Clone(m.comments)
	fallbackSession := m.sourceSession
	fallbackBlock := m.sourceBlock
	fallbackTmux := m.sourceTmuxPane
	modeTag := ""
	if m.compactExport {
		modeTag = " (compact)"
	}

	m.statusMsg = fmt.Sprintf("Sending %d open comment(s)%s to source pane...", openCnt, modeTag)
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Always keep a backup in the system clipboard.
		clipErr := copyToClipboard(md)

		// 1. Prefer Rex native terminal block.
		sessionID, blockID := loadSourcePane(ctx, repoDir, fallbackSession, fallbackBlock)
		if sessionID != "" && blockID != "" {
			if shellName, idle := isRexPaneIdleShell(ctx, sessionID, blockID); idle {
				if clipErr == nil {
					return actionDoneMsg{
						status: fmt.Sprintf("Source pane is at idle %s prompt — copied %d comment(s)%s to clipboard instead", shellName, openCnt, modeTag),
					}
				}
				return actionDoneMsg{
					err: fmt.Errorf("source pane is at idle %s prompt and clipboard copy failed: %w", shellName, clipErr),
				}
			}
			if err := sendToRexPane(ctx, sessionID, blockID, md); err != nil {
				if clipErr == nil {
					return actionDoneMsg{
						status: fmt.Sprintf("Rex send failed (%v) — copied %d comment(s)%s to clipboard instead", err, openCnt, modeTag),
					}
				}
				return actionDoneMsg{err: err}
			}

			minimized := minimizeSelfAndFocusSource(ctx, sessionID, blockID)
			status := fmt.Sprintf("Pasted %d open comment(s)%s into source pane — press Cmd+Shift+F & Enter", openCnt, modeTag)
			if minimized {
				status = fmt.Sprintf("Pasted %d open comment(s)%s into source pane — press Enter to send", openCnt, modeTag)
			}
			return markCommentsSent(repoDir, memoryOnly, existingMem, sentIDs, status)
		}

		// 2. Fallback to tmux pane if running in a tmux popup or split.
		if tmuxPane := resolveTmuxTargetPane(ctx, fallbackTmux); tmuxPane != "" {
			if err := sendToTmuxPane(ctx, tmuxPane, md); err != nil {
				if clipErr == nil {
					return actionDoneMsg{
						status: fmt.Sprintf("tmux send failed (%v) — copied %d comment(s)%s to clipboard instead", err, openCnt, modeTag),
					}
				}
				return actionDoneMsg{err: err}
			}
			status := fmt.Sprintf("Pasted %d open comment(s)%s into tmux pane %s — press Enter to send", openCnt, modeTag, tmuxPane)
			return markCommentsSent(repoDir, memoryOnly, existingMem, sentIDs, status)
		}

		// 3. Plain terminal fallback: clipboard.
		if clipErr != nil {
			return actionDoneMsg{err: clipErr}
		}
		return actionDoneMsg{
			status: fmt.Sprintf("Copied %d open comment(s)%s to clipboard (no Rex/tmux source pane)", openCnt, modeTag),
		}
	}
}

func markCommentsSent(repoDir string, memoryOnly bool, existingMem []comments.Comment, sentIDs []string, status string) tea.Msg {
	sentSet := make(map[string]bool, len(sentIDs))
	for _, id := range sentIDs {
		sentSet[id] = true
	}
	now := time.Now().UTC()
	if memoryOnly {
		for i := range existingMem {
			if sentSet[existingMem[i].ID] && existingMem[i].Status == comments.StatusOpen {
				existingMem[i].Status = comments.StatusSent
				existingMem[i].UpdatedAt = now
			}
		}
		return memoryCommentsMsg{comments: existingMem, status: status}
	}
	store := comments.NewStore(repoDir)
	if err := store.Update(func(list []comments.Comment) ([]comments.Comment, bool, error) {
		changed := false
		for i := range list {
			if sentSet[list[i].ID] && list[i].Status == comments.StatusOpen {
				list[i].Status = comments.StatusSent
				list[i].UpdatedAt = now
				changed = true
			}
		}
		return list, changed, nil
	}); err != nil {
		return actionDoneMsg{status: fmt.Sprintf("%s (warn: failed to mark sent: %v)", status, err)}
	}
	return actionDoneMsg{status: status, reload: true, keepCursor: true}
}

func (m Model) saveGeneralCommentCmd(kind comments.Kind, body string) tea.Cmd {
	repoDir := m.repoDir
	normKind := comments.NormalizeKind(kind)
	memoryOnly := m.memoryComments
	existingMem := slices.Clone(m.comments)
	return func() tea.Msg {
		now := time.Now().UTC()
		item := comments.Comment{
			ID:        fmt.Sprintf("c-%d", now.UnixNano()),
			Path:      "",
			Side:      comments.SideNew,
			StartLine: 0,
			EndLine:   0,
			Kind:      normKind,
			Body:      body,
			Status:    comments.StatusOpen,
			Author:    "human",
			CreatedAt: now,
			UpdatedAt: now,
		}
		if memoryOnly {
			return memoryCommentsMsg{
				comments: append(existingMem, item),
				status:   "Saved general review comment (in-memory)",
			}
		}
		store := comments.NewStore(repoDir)
		if err := store.Update(func(existing []comments.Comment) ([]comments.Comment, bool, error) {
			return append(existing, item), true, nil
		}); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			status:     "Saved general review comment",
			reload:     true,
			keepCursor: true,
		}
	}
}

func (m Model) saveCommentCmd(target *snapshot.DiffLine, endLine int, kind comments.Kind, snippet, body string) tea.Cmd {
	filePath := m.selectedPath
	if filePath == "" {
		return nil
	}
	repoDir := m.repoDir
	memoryOnly := m.memoryComments
	existingMem := slices.Clone(m.comments)

	side := comments.SideNew
	startLine := target.NewLine
	if target.Kind == snapshot.LineDel {
		side = comments.SideOld
		startLine = target.OldLine
	}
	if endLine < startLine {
		endLine = startLine
	}
	if snippet == "" {
		snippet = target.Text
	}

	return func() tea.Msg {
		now := time.Now().UTC()
		item := comments.Comment{
			ID:          fmt.Sprintf("c-%d", now.UnixNano()),
			Path:        filePath,
			Side:        side,
			StartLine:   startLine,
			EndLine:     endLine,
			Kind:        comments.NormalizeKind(kind),
			Snippet:     snippet,
			ContextHash: comments.HashContext(snippet),
			Body:        body,
			Status:      comments.StatusOpen,
			Author:      "human",
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		loc := fmt.Sprintf("%s:%d", filepath.Base(filePath), startLine)
		if endLine > startLine {
			loc = fmt.Sprintf("%s:%d-%d", filepath.Base(filePath), startLine, endLine)
		}
		if memoryOnly {
			return memoryCommentsMsg{
				comments: append(existingMem, item),
				status:   "Saved comment on " + loc + " (in-memory)",
			}
		}
		store := comments.NewStore(repoDir)
		if err := store.Update(func(existing []comments.Comment) ([]comments.Comment, bool, error) {
			return append(existing, item), true, nil
		}); err != nil {
			return actionDoneMsg{err: err}
		}

		return actionDoneMsg{
			status:     "Saved comment on " + loc,
			reload:     true,
			keepCursor: true,
		}
	}
}

func (m Model) updateCommentBodyCmd(id string, kind comments.Kind, body string) tea.Cmd {
	repoDir := m.repoDir
	normKind := comments.NormalizeKind(kind)
	memoryOnly := m.memoryComments
	existingMem := slices.Clone(m.comments)
	return func() tea.Msg {
		if memoryOnly {
			updated := false
			for i := range existingMem {
				if existingMem[i].ID == id {
					existingMem[i].Kind = normKind
					existingMem[i].Body = body
					existingMem[i].UpdatedAt = time.Now().UTC()
					updated = true
					break
				}
			}
			status := "Updated comment"
			if !updated {
				status = "Comment not found"
			}
			return memoryCommentsMsg{comments: existingMem, status: status}
		}
		store := comments.NewStore(repoDir)
		updated := false
		if err := store.Update(func(list []comments.Comment) ([]comments.Comment, bool, error) {
			for i := range list {
				if list[i].ID == id {
					list[i].Kind = normKind
					list[i].Body = body
					list[i].UpdatedAt = time.Now().UTC()
					updated = true
					return list, true, nil
				}
			}
			return list, false, nil
		}); err != nil {
			return actionDoneMsg{err: err}
		}
		if !updated {
			return actionDoneMsg{status: "Comment not found"}
		}
		return actionDoneMsg{
			status:     "Updated comment",
			reload:     true,
			keepCursor: true,
		}
	}
}

func (m Model) toggleCurrentCommentStatus() (tea.Model, tea.Cmd) {
	if m.cursorRow < 0 || m.cursorRow >= len(m.rows) || !m.rows[m.cursorRow].isComment {
		m.statusMsg = "Move cursor onto a comment row to toggle open/resolved"
		return m, nil
	}
	return m, m.toggleCommentStatusByID(m.rows[m.cursorRow].commentID)
}

func (m Model) toggleCommentStatusByID(id string) tea.Cmd {
	repoDir := m.repoDir
	memoryOnly := m.memoryComments
	existingMem := slices.Clone(m.comments)
	return func() tea.Msg {
		if memoryOnly {
			var newStatus comments.Status
			for i := range existingMem {
				if existingMem[i].ID == id {
					if existingMem[i].Status == comments.StatusOpen {
						existingMem[i].Status = comments.StatusResolved
					} else {
						existingMem[i].Status = comments.StatusOpen
					}
					existingMem[i].UpdatedAt = time.Now().UTC()
					newStatus = existingMem[i].Status
					break
				}
			}
			return memoryCommentsMsg{
				comments: existingMem,
				status:   fmt.Sprintf("Comment marked %s", newStatus),
			}
		}
		store := comments.NewStore(repoDir)
		var newStatus comments.Status
		if err := store.Update(func(list []comments.Comment) ([]comments.Comment, bool, error) {
			for i := range list {
				if list[i].ID == id {
					if list[i].Status == comments.StatusOpen {
						list[i].Status = comments.StatusResolved
					} else {
						list[i].Status = comments.StatusOpen
					}
					list[i].UpdatedAt = time.Now().UTC()
					newStatus = list[i].Status
					return list, true, nil
				}
			}
			return list, false, nil
		}); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			status:     fmt.Sprintf("Comment marked %s", newStatus),
			reload:     true,
			keepCursor: true,
		}
	}
}

func (m Model) deleteCurrentComment() (tea.Model, tea.Cmd) {
	if m.cursorRow < 0 || m.cursorRow >= len(m.rows) || !m.rows[m.cursorRow].isComment {
		m.statusMsg = "Move cursor onto a comment row to delete it"
		return m, nil
	}
	return m, m.deleteCommentByID(m.rows[m.cursorRow].commentID)
}

func (m Model) deleteCommentByID(id string) tea.Cmd {
	repoDir := m.repoDir
	memoryOnly := m.memoryComments
	existingMem := slices.Clone(m.comments)
	return func() tea.Msg {
		if memoryOnly {
			filtered := make([]comments.Comment, 0, len(existingMem))
			for _, c := range existingMem {
				if c.ID != id {
					filtered = append(filtered, c)
				}
			}
			return memoryCommentsMsg{comments: filtered, status: "Deleted comment"}
		}
		store := comments.NewStore(repoDir)
		if err := store.Update(func(list []comments.Comment) ([]comments.Comment, bool, error) {
			filtered := make([]comments.Comment, 0, len(list))
			for _, c := range list {
				if c.ID != id {
					filtered = append(filtered, c)
				}
			}
			return filtered, len(filtered) != len(list), nil
		}); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			status:     "Deleted comment",
			reload:     true,
			keepCursor: true,
		}
	}
}

func (m Model) pruneCompletedCommentsCmd() tea.Cmd {
	repoDir := m.repoDir
	memoryOnly := m.memoryComments
	existingMem := slices.Clone(m.comments)
	return func() tea.Msg {
		if memoryOnly {
			kept := make([]comments.Comment, 0, len(existingMem))
			removed := 0
			for _, c := range existingMem {
				if c.Status == comments.StatusOpen {
					kept = append(kept, c)
				} else {
					removed++
				}
			}
			if removed == 0 {
				return memoryCommentsMsg{comments: existingMem, status: "No sent, resolved, or stale comments to clean"}
			}
			return memoryCommentsMsg{
				comments: kept,
				status:   fmt.Sprintf("Cleaned %d sent/resolved/stale comment(s)", removed),
			}
		}
		store := comments.NewStore(repoDir)
		removed := 0
		if err := store.Update(func(list []comments.Comment) ([]comments.Comment, bool, error) {
			kept := make([]comments.Comment, 0, len(list))
			for _, c := range list {
				if c.Status == comments.StatusOpen {
					kept = append(kept, c)
				} else {
					removed++
				}
			}
			return kept, removed > 0, nil
		}); err != nil {
			return actionDoneMsg{err: err}
		}
		if removed == 0 {
			return actionDoneMsg{status: "No sent, resolved, or stale comments to clean"}
		}
		return actionDoneMsg{
			status:     fmt.Sprintf("Cleaned %d sent/resolved/stale comment(s)", removed),
			reload:     true,
			keepCursor: true,
		}
	}
}

func (m Model) revertCurrentHunk() (tea.Model, tea.Cmd) {
	if m.reviewFile != "" {
		m.statusMsg = "Revert is unavailable in single-file review mode"
		return m, nil
	}
	if m.scope == snapshot.ScopeCommit {
		m.statusMsg = "Commit history is read-only — switch to 1:All Changes to revert"
		return m, nil
	}
	if m.scope == snapshot.ScopeBranch {
		m.statusMsg = "Branch diff is read-only — switch to 1:All Changes to revert"
		return m, nil
	}
	if m.selectedIdx < 0 || m.selectedIdx >= len(m.summary.Files) || len(m.rows) == 0 {
		return m, nil
	}
	file := m.summary.Files[m.selectedIdx]
	hunkIdx := m.rows[m.cursorRow].hunkIdx
	if hunkIdx < 0 || hunkIdx >= len(file.Hunks) {
		m.statusMsg = "Move cursor inside a hunk to revert it"
		return m, nil
	}
	repoDir := m.repoDir

	return m, func() tea.Msg {
		if err := snapshot.RevertHunk(context.Background(), repoDir, file, hunkIdx); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			status: fmt.Sprintf("Reverted hunk #%d of %s", hunkIdx+1, filepath.Base(file.Path)),
			reload: true,
		}
	}
}

func (m Model) revertCurrentFile() (tea.Model, tea.Cmd) {
	if m.reviewFile != "" {
		m.statusMsg = "Revert is unavailable in single-file review mode"
		return m, nil
	}
	if m.scope == snapshot.ScopeCommit {
		m.statusMsg = "Commit history is read-only — switch to 1:All Changes to revert"
		return m, nil
	}
	if m.scope == snapshot.ScopeBranch {
		m.statusMsg = "Branch diff is read-only — switch to 1:All Changes to revert"
		return m, nil
	}
	if m.selectedIdx < 0 || m.selectedIdx >= len(m.summary.Files) {
		return m, nil
	}
	file := m.summary.Files[m.selectedIdx]
	if m.revertConfirmPath != file.Path {
		m.revertConfirmPath = file.Path
		m.statusMsg = fmt.Sprintf("Press X again to revert entire file %s, Esc to cancel", filepath.Base(file.Path))
		return m, nil
	}
	m.revertConfirmPath = ""
	repoDir := m.repoDir
	baseRef := m.summary.BaseRef

	return m, func() tea.Msg {
		if err := snapshot.RevertFile(context.Background(), repoDir, baseRef, file); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			status: fmt.Sprintf("Reverted file %s", filepath.Base(file.Path)),
			reload: true,
		}
	}
}

func (m Model) openExternalEditor() (tea.Model, tea.Cmd) {
	if m.selectedPath == "" {
		return m, nil
	}
	absPath := filepath.Join(m.repoDir, m.selectedPath)
	info, err := os.Stat(absPath)
	if err != nil {
		m.statusMsg = fmt.Sprintf("Cannot edit %s: file does not exist in working tree", filepath.Base(m.selectedPath))
		return m, nil
	}
	if info.IsDir() {
		m.statusMsg = fmt.Sprintf("Cannot edit %s: path is a directory", filepath.Base(m.selectedPath))
		return m, nil
	}

	rawEditor := os.Getenv("VISUAL")
	if rawEditor == "" {
		rawEditor = os.Getenv("EDITOR")
	}

	lineNo := 1
	if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].line != nil {
		if l := m.rows[m.cursorRow].line.NewLine; l > 0 {
			lineNo = l
		}
	}

	editorBin, args := parseEditorCommand(rawEditor, absPath, lineNo)
	cmd := exec.Command(editorBin, args...)
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return actionDoneMsg{
				err:        err,
				reload:     true,
				keepCursor: true,
			}
		}
		return actionDoneMsg{
			status:     fmt.Sprintf("Returned from %s", filepath.Base(editorBin)),
			reload:     true,
			keepCursor: true,
		}
	})
}

func parseEditorCommand(raw, path string, lineNo int) (string, []string) {
	parts := strings.Fields(raw)
	if len(parts) == 0 {
		return "vi", buildEditorArgs("vi", nil, path, lineNo)
	}
	bin := parts[0]
	extra := parts[1:]
	return bin, buildEditorArgs(bin, extra, path, lineNo)
}

func buildEditorArgs(editorBin string, extraArgs []string, path string, lineNo int) []string {
	base := filepath.Base(editorBin)
	args := make([]string, 0, len(extraArgs)+4)
	args = append(args, extraArgs...)

	switch base {
	case "vi", "vim", "nvim", "nano":
		return append(args, fmt.Sprintf("+%d", lineNo), path)
	case "hx", "helix":
		return append(args, fmt.Sprintf("%s:%d", path, lineNo))
	case "code", "cursor":
		hasWait := false
		for _, a := range extraArgs {
			if a == "--wait" || a == "-w" {
				hasWait = true
				break
			}
		}
		if !hasWait {
			args = append(args, "--wait")
		}
		return append(args, "--goto", fmt.Sprintf("%s:%d", path, lineNo))
	default:
		return append(args, path)
	}
}

func fileChangeDigest(f snapshot.FileChange) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s|%d|%d|", f.Status, f.Additions, f.Deletions)
	for _, h := range f.Hunks {
		sb.WriteString(h.Header)
		sb.WriteByte('\n')
		for _, l := range h.Lines {
			fmt.Fprintf(&sb, "%s:%s\n", l.Kind, l.Text)
		}
	}
	return fsatomic.HashBytes([]byte(sb.String()))
}

func (m Model) isFileReviewed(path string) bool {
	if len(m.reviewedFiles) == 0 {
		return false
	}
	saved, ok := m.reviewedFiles[path]
	if !ok || saved == "" {
		return false
	}
	for _, f := range m.summary.Files {
		if f.Path == path {
			return saved == fileChangeDigest(f)
		}
	}
	return false
}

func (m Model) reviewedCount() int {
	if len(m.reviewedFiles) == 0 {
		return 0
	}
	count := 0
	for _, f := range m.summary.Files {
		if m.isFileReviewed(f.Path) {
			count++
		}
	}
	return count
}

func (m Model) toggleCurrentFileReviewed() (tea.Model, tea.Cmd) {
	idx := m.selectedIdx
	if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor < len(m.treeRows) {
		if fIdx := m.treeRows[m.treeCursor].fileIdx; fIdx >= 0 {
			idx = fIdx
		}
	}
	if idx < 0 || idx >= len(m.summary.Files) {
		m.statusMsg = "Select a changed file to mark reviewed"
		return m, nil
	}

	f := m.summary.Files[idx]
	digest := fileChangeDigest(f)
	if m.reviewedFiles == nil {
		m.reviewedFiles = map[string]string{}
	}

	if m.reviewedFiles[f.Path] == digest {
		delete(m.reviewedFiles, f.Path)
		m.statusMsg = fmt.Sprintf("Unmarked %s reviewed (%d/%d)", filepath.Base(f.Path), m.reviewedCount(), len(m.summary.Files))
		return m, nil
	}

	m.reviewedFiles[f.Path] = digest
	total := len(m.summary.Files)
	done := m.reviewedCount()
	if done == total {
		m.statusMsg = fmt.Sprintf("All %d changed file(s) reviewed ✓", total)
		return m, nil
	}

	// Auto-advance to the next unreviewed changed file.
	for offset := 1; offset < total; offset++ {
		nextIdx := (idx + offset) % total
		candidate := m.summary.Files[nextIdx]
		if !m.isFileReviewed(candidate.Path) {
			m.selectedIdx = nextIdx
			m.selectedPath = candidate.Path
			m.diffScroll = 0
			m.cursorRow = 0
			m.rebuildTree()
			m.rebuildDiffRows()
			m.jumpToFirstChange()
			break
		}
	}
	m.statusMsg = fmt.Sprintf("Marked %s reviewed (%d/%d)", filepath.Base(f.Path), done, total)
	return m, nil
}
