package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

func (m Model) rowLineForAction(r renderedRow) *snapshot.DiffLine {
	if m.isSplitActive() && r.lazy != nil && r.lazy.kind == lazyRowSplit {
		if m.visualMode {
			if m.splitSelectLeft {
				return r.lazy.line
			}
			return r.lazy.rightLine
		}
		if m.splitSelectLeft && r.lazy.line != nil {
			return r.lazy.line
		}
		if r.lazy.rightLine != nil {
			return r.lazy.rightLine
		}
		return r.line
	}
	return r.line
}

func (m Model) startComment() (tea.Model, tea.Cmd) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return m, nil
	}

	lo, hi := m.selectedRowBounds()
	selected := make([]*snapshot.DiffLine, 0, hi-lo+1)
	var prevLine *snapshot.DiffLine

	for i := lo; i <= hi && i < len(m.rows); i++ {
		l := m.rowLineForAction(m.rows[i])
		if l == nil || l == prevLine {
			continue
		}
		prevLine = l
		selected = append(selected, l)
	}

	if len(selected) == 0 {
		m.statusMsg = "Move cursor to a code line to add a comment"
		return m, nil
	}

	lc := *selected[0]
	firstLine := &lc
	lastLineNo := 0
	snippetLines := make([]string, 0, len(selected))
	for _, l := range selected {
		if firstLine.Kind == snapshot.LineDel {
			if l.Kind == snapshot.LineAdd {
				continue
			}
		} else if l.Kind == snapshot.LineDel {
			continue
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
	if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor >= 0 && m.treeCursor < len(m.treeRows) {
		tr := m.treeRows[m.treeCursor]
		if tr.groupKind == "" && tr.path != "" {
			return m, copyAsyncCmd(tr.path, "Copied "+tr.path)
		}
		m.statusMsg = "Select a file or directory to copy its path"
		return m, nil
	}
	if m.selectedPath == "" || len(m.rows) == 0 {
		return m, nil
	}

	lo, hi := m.selectedRowBounds()
	startNo, endNo := 0, 0
	for i := lo; i <= hi && i < len(m.rows); i++ {
		l := m.rowLineForAction(m.rows[i])
		if l == nil {
			continue
		}
		ln := l.NewLine
		if m.isSplitActive() && m.splitSelectLeft && l.OldLine > 0 {
			ln = l.OldLine
		} else if ln == 0 {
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

	m.clearVisualSelection()
	return m, copyAsyncCmd(loc, "Copied "+loc)
}

func (m Model) extractSelectedCode() (string, int) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return "", 0
	}
	lo, hi := m.selectedRowBounds()
	selected := make([]*snapshot.DiffLine, 0, hi-lo+1)
	var prevLine *snapshot.DiffLine
	hasNonDel := false
	for i := lo; i <= hi && i < len(m.rows); i++ {
		l := m.rowLineForAction(m.rows[i])
		if l == nil || l == prevLine {
			continue
		}
		prevLine = l
		if l.Kind != snapshot.LineDel {
			hasNonDel = true
		}
		selected = append(selected, l)
	}
	lines := make([]string, 0, len(selected))
	skipDel := hasNonDel && (!m.isSplitActive() || !m.splitSelectLeft)
	for _, l := range selected {
		if skipDel && l.Kind == snapshot.LineDel {
			continue
		}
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
	m.clearVisualSelection()
	return m, copyAsyncCmd(code, fmt.Sprintf("Copied %d line(s) of code to clipboard", count))
}

func copyAsyncCmd(text, successMsg string) tea.Cmd {
	if text == "" {
		return func() tea.Msg {
			return actionDoneMsg{status: "Nothing to copy"}
		}
	}
	localCmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := copyToClipboard(ctx, text); err != nil {
			if supportsOSC52Clipboard() {
				return actionDoneMsg{status: successMsg}
			}
			return actionDoneMsg{status: "Copy failed: " + err.Error()}
		}
		return actionDoneMsg{status: successMsg}
	}
	return tea.Batch(tea.SetClipboard(text), localCmd)
}

func (m Model) commentsStore() *comments.Store {
	if m.commentStore != nil {
		return m.commentStore
	}
	return comments.NewStore(m.repoDir)
}

func (m Model) copyOpenCommentsMarkdown() (tea.Model, tea.Cmd) {
	open := make([]comments.Comment, 0, len(m.comments))
	for _, c := range m.comments {
		if c.Status == comments.StatusOpen {
			open = append(open, c)
		}
	}
	return m.copyCommentsMarkdown(open, "open")
}

func (m Model) copyCommentsMarkdown(targets []comments.Comment, label string) (tea.Model, tea.Cmd) {
	md := comments.FormatSelectedMarkdown(targets)
	if md == "" {
		m.statusMsg = fmt.Sprintf("No %s comments to copy", label)
		return m, nil
	}
	return m, copyAsyncCmd(md, fmt.Sprintf("Copied %d %s comment(s) as Markdown to clipboard", len(targets), label))
}

func (m Model) sendOpenCommentsToPane() (tea.Model, tea.Cmd) {
	open := make([]comments.Comment, 0, len(m.comments))
	for _, c := range m.comments {
		if c.Status == comments.StatusOpen {
			open = append(open, c)
		}
	}
	if len(open) == 0 {
		if len(m.comments) > 0 {
			m.statusMsg = fmt.Sprintf(
				"No unsent open comments (press %s to re-open, %s to select, or %s to send current)",
				m.keymap.Primary(actCommentsToggleStatus),
				m.keymap.Primary(actCommentsSelect),
				m.keymap.Primary(actCommentsSendOne),
			)
		} else {
			m.statusMsg = "No open comments to send"
		}
		return m, nil
	}
	return m.sendCommentsToPane(open, "open")
}

func codeFenceLangForFile(path, firstLine string) string {
	baseLower := strings.ToLower(filepath.Base(path))
	switch {
	case baseLower == "dockerfile" || strings.HasPrefix(baseLower, "dockerfile.") || strings.HasSuffix(baseLower, ".dockerfile"):
		return "dockerfile"
	case baseLower == "makefile" || baseLower == "gnumakefile" || strings.HasPrefix(baseLower, "makefile.") || strings.HasSuffix(baseLower, ".mk"):
		return "makefile"
	case baseLower == ".env" || strings.HasPrefix(baseLower, ".env."):
		return "dotenv"
	case baseLower == "jenkinsfile" || strings.HasPrefix(baseLower, "jenkinsfile."):
		return "groovy"
	case baseLower == ".zshrc" || baseLower == ".zprofile" || baseLower == ".zshenv" ||
		baseLower == ".bashrc" || baseLower == ".bash_profile" || baseLower == ".profile":
		return "bash"
	case baseLower == "podfile" || baseLower == "fastfile" || baseLower == "gemfile" ||
		baseLower == "rakefile" || baseLower == "vagrantfile" || baseLower == "brewfile":
		return "ruby"
	}

	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		return "go"
	case ".ts":
		return "ts"
	case ".tsx":
		return "tsx"
	case ".js", ".mjs", ".cjs":
		return "js"
	case ".jsx":
		return "jsx"
	case ".py", ".pyi":
		return "python"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".kt", ".kts":
		return "kotlin"
	case ".swift":
		return "swift"
	case ".c", ".h":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp"
	case ".cs":
		return "csharp"
	case ".rb":
		return "ruby"
	case ".php":
		return "php"
	case ".lua":
		return "lua"
	case ".sh", ".zsh", ".bash":
		return "bash"
	case ".json", ".jsonc":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".md", ".markdown":
		return "markdown"
	case ".sql":
		return "sql"
	case ".css":
		return "css"
	case ".scss":
		return "scss"
	case ".less":
		return "less"
	case ".html", ".htm":
		return "html"
	case ".xml":
		return "xml"
	case ".vue":
		return "vue"
	case ".svelte":
		return "svelte"
	case ".toml":
		return "toml"
	case ".proto":
		return "protobuf"
	case ".graphql", ".gql":
		return "graphql"
	case ".tf", ".hcl":
		return "hcl"
	case ".dart":
		return "dart"
	case ".zig":
		return "zig"
	case ".ex", ".exs":
		return "elixir"
	case ".scala":
		return "scala"
	}

	if lex := matchLexerByPath(path, firstLine); lex != nil {
		if cfg := lex.Config(); cfg != nil && len(cfg.Aliases) > 0 {
			return strings.ToLower(cfg.Aliases[0])
		}
	}
	return ""
}

func (m Model) formatSelectedCodeForAgent() (string, int) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return "", 0
	}
	lo, hi := m.selectedRowBounds()
	selected := make([]*snapshot.DiffLine, 0, hi-lo+1)
	var prevLine *snapshot.DiffLine
	minNew, maxNew := 0, 0
	minOld, maxOld := 0, 0
	allDeleted := true
	hasDel, hasAdd := false, false

	for i := lo; i <= hi && i < len(m.rows); i++ {
		l := m.rowLineForAction(m.rows[i])
		if l == nil || l == prevLine {
			continue
		}
		prevLine = l
		selected = append(selected, l)
		switch l.Kind {
		case snapshot.LineDel:
			hasDel = true
		case snapshot.LineAdd:
			hasAdd = true
			allDeleted = false
		default:
			allDeleted = false
		}
		if l.NewLine > 0 {
			if minNew == 0 || l.NewLine < minNew {
				minNew = l.NewLine
			}
			if l.NewLine > maxNew {
				maxNew = l.NewLine
			}
		}
		if l.OldLine > 0 {
			if minOld == 0 || l.OldLine < minOld {
				minOld = l.OldLine
			}
			if l.OldLine > maxOld {
				maxOld = l.OldLine
			}
		}
	}
	if len(selected) == 0 {
		return "", 0
	}

	isMixedDiff := hasDel && hasAdd
	lines := make([]string, 0, len(selected))
	for _, l := range selected {
		if !isMixedDiff {
			lines = append(lines, l.Text)
			continue
		}
		prefix := " "
		switch l.Kind {
		case snapshot.LineDel:
			prefix = "-"
		case snapshot.LineAdd:
			prefix = "+"
		}
		lines = append(lines, prefix+l.Text)
	}

	loc := m.selectedPath
	switch {
	case allDeleted && minOld > 0:
		if maxOld > minOld {
			loc = fmt.Sprintf("%s:old L%d-%d (deleted)", m.selectedPath, minOld, maxOld)
		} else {
			loc = fmt.Sprintf("%s:old L%d (deleted)", m.selectedPath, minOld)
		}
	case m.isSplitActive() && m.splitSelectLeft && !isMixedDiff && minOld > 0:
		if maxOld > minOld {
			loc = fmt.Sprintf("%s:old L%d-%d", m.selectedPath, minOld, maxOld)
		} else {
			loc = fmt.Sprintf("%s:old L%d", m.selectedPath, minOld)
		}
	case minNew > 0:
		if maxNew > minNew {
			loc = fmt.Sprintf("%s:%d-%d", m.selectedPath, minNew, maxNew)
		} else {
			loc = fmt.Sprintf("%s:%d", m.selectedPath, minNew)
		}
	case minOld > 0:
		if maxOld > minOld {
			loc = fmt.Sprintf("%s:old L%d-%d", m.selectedPath, minOld, maxOld)
		} else {
			loc = fmt.Sprintf("%s:old L%d", m.selectedPath, minOld)
		}
	}

	const maxLines = 30
	const previewKeep = 25
	bodyLines := lines
	truncatedExtra := 0
	if len(lines) > maxLines {
		bodyLines = lines[:previewKeep]
		truncatedExtra = len(lines) - previewKeep
	}

	firstLine := ""
	if m.hl != nil {
		firstLine = m.hl.cachedFirstLine(m.selectedPath)
	}
	lang := codeFenceLangForFile(m.selectedPath, firstLine)
	if isMixedDiff {
		lang = "diff"
	}
	fence := safeCodeFence(strings.Join(bodyLines, "\n"))
	var sb strings.Builder
	if loc != "" {
		fmt.Fprintf(&sb, "`%s`\n", loc)
	}
	sb.WriteString(fence)
	sb.WriteString(lang)
	sb.WriteByte('\n')
	for _, line := range bodyLines {
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	if truncatedExtra > 0 {
		fmt.Fprintf(&sb, "... (+%d more lines)\n", truncatedExtra)
	}
	sb.WriteString(fence)
	sb.WriteByte('\n')
	return sb.String(), len(lines)
}

type pasteDeliveryRequest struct {
	repoDir         string
	fallbackSession string
	fallbackBlock   string
	fallbackTmux    string
	text            string
	itemDesc        string
	afterPaste      func(status string) tea.Msg
}

func deliverTextToSourcePane(ctx context.Context, req pasteDeliveryRequest) tea.Msg {
	// Always keep a bounded-timeout backup in the system clipboard.
	clipCtx, clipCancel := context.WithTimeout(ctx, 2*time.Second)
	clipErr := copyToClipboard(clipCtx, req.text)
	clipCancel()

	// 1. Prefer Rex native terminal block.
	sessionID, blockID := loadSourcePane(ctx, req.repoDir, req.fallbackSession, req.fallbackBlock)
	if sessionID != "" && blockID != "" {
		var (
			shellName  string
			idle       bool
			bpEnabled  = true
			bpKnown    bool
			progState  string
			progApp    string
			progStatus bool
		)
		probeCtx, probeCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			shellName, idle = isRexPaneIdleShell(probeCtx, sessionID, blockID)
		}()
		go func() {
			defer wg.Done()
			bpEnabled, bpKnown = rexPaneBracketedPaste(probeCtx, sessionID, blockID)
		}()
		go func() {
			defer wg.Done()
			progState, progApp, progStatus = rexPaneProgramStatus(probeCtx, sessionID, blockID)
		}()
		wg.Wait()
		probeCancel()

		if idle {
			if clipErr == nil {
				return actionDoneMsg{
					status:   fmt.Sprintf("Source pane is at idle %s prompt — copied %s to clipboard instead", shellName, req.itemDesc),
					fromSend: true,
				}
			}
			return actionDoneMsg{
				err:      fmt.Errorf("source pane is at idle %s prompt and clipboard copy failed: %w", shellName, clipErr),
				fromSend: true,
			}
		}

		useBP := true
		if bpKnown && !bpEnabled {
			useBP = false
		}
		if err := sendToRexPaneWithMode(ctx, sessionID, blockID, req.text, useBP); err != nil {
			if clipErr == nil {
				return actionDoneMsg{
					status:   fmt.Sprintf("Rex send failed (%v) — copied %s to clipboard instead", err, req.itemDesc),
					fromSend: true,
				}
			}
			return actionDoneMsg{err: err, fromSend: true}
		}

		minimized := minimizeSelfAndFocusSource(ctx, sessionID, blockID)
		status := fmt.Sprintf("Pasted %s into source pane — press Cmd+Shift+F & Enter", req.itemDesc)
		switch {
		case progStatus && progState == "working" && progApp != "":
			status = fmt.Sprintf("Pasted %s into busy %s pane (working) — wait or press Enter", req.itemDesc, progApp)
		case progStatus && progState == "working":
			status = fmt.Sprintf("Pasted %s into busy source pane (working) — wait or press Enter", req.itemDesc)
		case minimized:
			status = fmt.Sprintf("Pasted %s into source pane — press Enter to send", req.itemDesc)
		}
		if req.afterPaste != nil {
			return req.afterPaste(status)
		}
		return actionDoneMsg{status: status, fromSend: true}
	}

	// 2. Fallback to tmux pane if running in a tmux popup or split.
	if tmuxPane := resolveTmuxTargetPane(ctx, req.fallbackTmux); tmuxPane != "" {
		if shellName, idle := isTmuxPaneIdleShell(ctx, tmuxPane); idle {
			if clipErr == nil {
				return actionDoneMsg{
					status:   fmt.Sprintf("tmux pane %s is at idle %s prompt — copied %s to clipboard instead", tmuxPane, shellName, req.itemDesc),
					fromSend: true,
				}
			}
			return actionDoneMsg{
				err:      fmt.Errorf("tmux pane %s is at idle %s prompt and clipboard copy failed: %w", tmuxPane, shellName, clipErr),
				fromSend: true,
			}
		}
		if err := sendToTmuxPane(ctx, tmuxPane, req.text); err != nil {
			if clipErr == nil {
				return actionDoneMsg{
					status:   fmt.Sprintf("tmux send failed (%v) — copied %s to clipboard instead", err, req.itemDesc),
					fromSend: true,
				}
			}
			return actionDoneMsg{err: err, fromSend: true}
		}
		status := fmt.Sprintf("Pasted %s into tmux pane %s — press Enter to send", req.itemDesc, tmuxPane)
		if req.afterPaste != nil {
			return req.afterPaste(status)
		}
		return actionDoneMsg{status: status, fromSend: true}
	}

	// 3. Plain terminal fallback: clipboard.
	if clipErr != nil {
		return actionDoneMsg{err: clipErr, fromSend: true}
	}
	return actionDoneMsg{
		status:   fmt.Sprintf("Copied %s to clipboard (no Rex/tmux source pane)", req.itemDesc),
		fromSend: true,
	}
}

func (m Model) sendSelectedCodeToPane() (tea.Model, tea.Cmd) {
	if m.sending {
		m.statusMsg = "Already sending to source pane..."
		return m, nil
	}
	payload, count := m.formatSelectedCodeForAgent()
	if count == 0 {
		m.statusMsg = "Move cursor to a code line to send to agent"
		return m, nil
	}
	m.clearVisualSelection()
	m.sending = true

	req := pasteDeliveryRequest{
		repoDir:         m.repoDir,
		fallbackSession: m.sourceSession,
		fallbackBlock:   m.sourceBlock,
		fallbackTmux:    m.sourceTmuxPane,
		text:            payload,
		itemDesc:        fmt.Sprintf("%d line(s) of code", count),
	}
	m.statusMsg = fmt.Sprintf("Sending %d line(s) of code to source pane...", count)
	deliverCmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return deliverTextToSourcePane(ctx, req)
	}
	return m, tea.Batch(tea.SetClipboard(payload), deliverCmd)
}

func (m Model) sendCommentsToPane(targets []comments.Comment, label string) (tea.Model, tea.Cmd) {
	if m.sending {
		m.statusMsg = "Already sending to source pane..."
		return m, nil
	}
	md := comments.FormatSelectedMarkdown(targets)
	if md == "" {
		m.statusMsg = fmt.Sprintf("No %s comments to send", label)
		return m, nil
	}
	sentIDs := make([]string, 0, len(targets))
	for _, c := range targets {
		sentIDs = append(sentIDs, c.ID)
	}
	cnt := len(sentIDs)
	m.sending = true
	store := m.commentsStore()
	req := pasteDeliveryRequest{
		repoDir:         m.repoDir,
		fallbackSession: m.sourceSession,
		fallbackBlock:   m.sourceBlock,
		fallbackTmux:    m.sourceTmuxPane,
		text:            md,
		itemDesc:        fmt.Sprintf("%d %s comment(s)", cnt, label),
		afterPaste: func(status string) tea.Msg {
			return markCommentsSent(store, sentIDs, status)
		},
	}

	m.statusMsg = fmt.Sprintf("Sending %d %s comment(s) to source pane...", cnt, label)
	deliverCmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return deliverTextToSourcePane(ctx, req)
	}
	return m, tea.Batch(tea.SetClipboard(md), deliverCmd)
}

func markCommentsSent(store *comments.Store, sentIDs []string, status string) tea.Msg {
	sentSet := make(map[string]bool, len(sentIDs))
	for _, id := range sentIDs {
		sentSet[id] = true
	}
	now := time.Now().UTC()
	if err := store.Update(func(list []comments.Comment) ([]comments.Comment, bool, error) {
		changed := false
		for i := range list {
			if sentSet[list[i].ID] {
				if list[i].Status != comments.StatusSent {
					list[i].Status = comments.StatusSent
					list[i].UpdatedAt = now
					changed = true
				}
			}
		}
		return list, changed, nil
	}); err != nil {
		return actionDoneMsg{status: fmt.Sprintf("%s (warn: failed to mark sent: %v)", status, err), fromSend: true}
	}
	return actionDoneMsg{status: status, reload: true, keepCursor: true, fromSend: true}
}

func (m Model) saveGeneralCommentCmd(kind comments.Kind, body string) tea.Cmd {
	store := m.commentsStore()
	normKind := comments.NormalizeKind(kind)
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
	store := m.commentsStore()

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
	store := m.commentsStore()
	normKind := comments.NormalizeKind(kind)
	return func() tea.Msg {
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
	store := m.commentsStore()
	return func() tea.Msg {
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
	store := m.commentsStore()
	return func() tea.Msg {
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
	store := m.commentsStore()
	return func() tea.Msg {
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
	changesKey := m.keymap.Primary(actScopeChanges)
	if m.scope == snapshot.ScopeCommit {
		m.statusMsg = fmt.Sprintf("Commits view is read-only — switch to %s:Changes to revert", changesKey)
		return m, nil
	}
	if m.scope == snapshot.ScopeBranch {
		m.statusMsg = fmt.Sprintf("Branch diff is read-only — switch to %s:Changes to revert", changesKey)
		return m, nil
	}
	if !m.canRevert() {
		m.statusMsg = fmt.Sprintf("Historical turn is read-only — switch to %s:Changes to revert", changesKey)
		return m, nil
	}
	if m.selectedIdx < 0 || m.selectedIdx >= len(m.summary.Files) || len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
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
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := snapshot.RevertHunk(ctx, repoDir, file, hunkIdx); err != nil {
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
	changesKey := m.keymap.Primary(actScopeChanges)
	if m.scope == snapshot.ScopeCommit {
		m.statusMsg = fmt.Sprintf("Commits view is read-only — switch to %s:Changes to revert", changesKey)
		return m, nil
	}
	if m.scope == snapshot.ScopeBranch {
		m.statusMsg = fmt.Sprintf("Branch diff is read-only — switch to %s:Changes to revert", changesKey)
		return m, nil
	}
	if !m.canRevert() {
		m.statusMsg = fmt.Sprintf("Historical turn is read-only — switch to %s:Changes to revert", changesKey)
		return m, nil
	}
	if m.selectedIdx < 0 || m.selectedIdx >= len(m.summary.Files) {
		return m, nil
	}
	file := m.summary.Files[m.selectedIdx]
	if m.revertConfirmPath != file.Path {
		m.revertConfirmPath = file.Path
		m.statusMsg = fmt.Sprintf("Press %s again to revert entire file %s, Esc to cancel", m.keymap.Primary(actRevertFile), filepath.Base(file.Path))
		return m, nil
	}
	m.revertConfirmPath = ""
	repoDir := m.repoDir
	baseRef := m.summary.BaseRef

	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := snapshot.RevertFile(ctx, repoDir, baseRef, file); err != nil {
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
	absRepo, err := filepath.Abs(m.repoDir)
	if err != nil {
		m.statusMsg = fmt.Sprintf("Cannot resolve repository path: %v", err)
		return m, nil
	}
	var absPath string
	if m.reviewFile != "" && m.selectedPath == m.reviewFile {
		absPath = filepath.Join(absRepo, filepath.FromSlash(m.selectedPath))
		if evalPath, evalErr := filepath.EvalSymlinks(absPath); evalErr == nil {
			absPath = evalPath
		}
	} else {
		var resolveErr error
		absPath, resolveErr = snapshot.ResolveSafeRepoPath(absRepo, m.selectedPath, true)
		if resolveErr != nil {
			m.statusMsg = fmt.Sprintf("Cannot edit %s: %v", filepath.Base(m.selectedPath), resolveErr)
			return m, nil
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		m.statusMsg = fmt.Sprintf("Cannot edit %s: file does not exist in working tree", filepath.Base(m.selectedPath))
		return m, nil
	}
	if info.IsDir() {
		m.statusMsg = fmt.Sprintf("Cannot edit %s: path is a directory", filepath.Base(m.selectedPath))
		return m, nil
	}
	if !info.Mode().IsRegular() {
		m.statusMsg = fmt.Sprintf("Cannot edit %s: not a regular file", filepath.Base(m.selectedPath))
		return m, nil
	}

	rawEditor := strings.TrimSpace(os.Getenv("VISUAL"))
	if rawEditor == "" {
		rawEditor = strings.TrimSpace(os.Getenv("EDITOR"))
	}

	lineNo := 1
	if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].line != nil {
		if l := m.rows[m.cursorRow].line.NewLine; l > 0 {
			lineNo = l
		}
	}

	editorBin, args := parseEditorCommand(rawEditor, absPath, lineNo)
	cmd := exec.Command(editorBin, args...)
	cmd.Dir = absRepo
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

func splitShellWords(raw string) []string {
	var words []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false
	escaped := false

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if escaped {
			cur.WriteByte(c)
			inToken = true
			escaped = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
				inToken = true
			}
			continue
		}
		if inDouble {
			switch c {
			case '\\':
				escaped = true
			case '"':
				inDouble = false
			default:
				cur.WriteByte(c)
				inToken = true
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
			inToken = true
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case ' ', '\t', '\n', '\r':
			if inToken {
				words = append(words, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(c)
			inToken = true
		}
	}
	if escaped {
		cur.WriteByte('\\')
		inToken = true
	}
	if inToken {
		words = append(words, cur.String())
	}
	return words
}

func parseEditorCommand(raw, path string, lineNo int) (string, []string) {
	parts := splitShellWords(raw)
	if len(parts) == 0 {
		return "vi", buildEditorArgs("vi", nil, path, lineNo)
	}
	bin := parts[0]
	extra := parts[1:]
	return bin, buildEditorArgs(bin, extra, path, lineNo)
}

func buildEditorArgs(editorBin string, extraArgs []string, path string, lineNo int) []string {
	base := filepath.Base(editorBin)
	args := make([]string, 0, len(extraArgs)+5)
	args = append(args, extraArgs...)

	switch base {
	case "vi", "vim", "nvim", "nano":
		return append(args, fmt.Sprintf("+%d", lineNo), "--", path)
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
		return append(args, "--", path)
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

func (m Model) fileDigestFor(path string) string {
	if m.fileDigests != nil {
		if d, ok := m.fileDigests[path]; ok {
			return d
		}
	}
	for _, f := range m.summary.Files {
		if f.Path == path {
			return fileChangeDigest(f)
		}
	}
	return ""
}

func (m Model) isFileReviewed(path string) bool {
	if len(m.reviewedFiles) == 0 {
		return false
	}
	saved, ok := m.reviewedFiles[path]
	if !ok || saved == "" {
		return false
	}
	digest := m.fileDigestFor(path)
	return digest != "" && saved == digest
}

func (m Model) reviewedCount() int {
	if m.fileDigests != nil {
		return m.reviewedTotal
	}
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
	if !m.canReviewMark() {
		return m, nil
	}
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
	digest := m.fileDigestFor(f.Path)
	if m.reviewedFiles == nil {
		m.reviewedFiles = map[string]string{}
	}

	if m.reviewedFiles[f.Path] == digest {
		delete(m.reviewedFiles, f.Path)
		m.recomputeDerivedCaches()
		m.statusMsg = fmt.Sprintf("Unmarked %s reviewed (%d/%d)", filepath.Base(f.Path), m.reviewedCount(), len(m.summary.Files))
		return m, nil
	}

	m.reviewedFiles[f.Path] = digest
	m.recomputeDerivedCaches()
	total := len(m.summary.Files)
	done := m.reviewedCount()
	if done == total {
		m.statusMsg = fmt.Sprintf("All %d changed file(s) reviewed ✓", total)
		return m, nil
	}

	// Auto-advance to the next unreviewed changed file.
	var cmd tea.Cmd
	for offset := 1; offset < total; offset++ {
		nextIdx := (idx + offset) % total
		candidate := m.summary.Files[nextIdx]
		if !m.isFileReviewed(candidate.Path) {
			m.selectedIdx = nextIdx
			m.selectedPath = candidate.Path
			m.diffScroll = 0
			m.cursorRow = 0
			m.syncTreeCursorToSelected()
			m.rebuildDiffRows()
			m.jumpToFirstChange()
			cmd = m.ensureActiveFilePreviewCmd()
			break
		}
	}
	m.statusMsg = fmt.Sprintf("Marked %s reviewed (%d/%d)", filepath.Base(f.Path), done, total)
	return m, cmd
}
