package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/fsatomic"
	"github.com/lang/rexlens/internal/snapshot"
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

func (m Model) selectedDiffLines() []*snapshot.DiffLine {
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
	return selected
}

func (m Model) startComment() (tea.Model, tea.Cmd) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return m, nil
	}

	selected := m.selectedDiffLines()

	if len(selected) == 0 {
		m.statusMsg = "Move cursor to a code line to add a comment"
		return m, nil
	}

	useOldSide := !slices.ContainsFunc(selected, func(l *snapshot.DiffLine) bool {
		return l.Kind != snapshot.LineDel
	})

	var firstRaw *snapshot.DiffLine
	lastLineNo := 0
	snippetLines := make([]string, 0, len(selected))
	for _, l := range selected {
		if useOldSide {
			if l.Kind == snapshot.LineAdd {
				continue
			}
		} else if l.Kind == snapshot.LineDel {
			continue
		}
		if firstRaw == nil {
			firstRaw = l
		}
		ln := l.NewLine
		if useOldSide {
			ln = l.OldLine
		}
		if ln > lastLineNo {
			lastLineNo = ln
		}
		snippetLines = append(snippetLines, l.Text)
	}
	if firstRaw == nil {
		m.statusMsg = "Move cursor to a code line to add a comment"
		return m, nil
	}

	lc := *firstRaw
	firstLine := &lc
	startNo := firstLine.NewLine
	if useOldSide {
		startNo = firstLine.OldLine
	}
	if lastLineNo < startNo {
		lastLineNo = startNo
	}

	m.mode = modeComment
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
	m.mode = modeComment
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
			m.mode = modeComment
			m.commentGeneral = false
			m.commentEditID = id
			m.commentKind = comments.NormalizeKind(c.Kind)
			m.commentInput = c.Body
			m.commentCursor = utf8.RuneCountInString(c.Body)
			m.commentTarget = nil
			m.statusMsg = ""
			return m, nil
		}
	}
	return m, nil
}

func formatLineRange(prefix string, lo, hi int) string {
	if hi > lo {
		return fmt.Sprintf("%s%d-%d", prefix, lo, hi)
	}
	return fmt.Sprintf("%s%d", prefix, lo)
}

func (m Model) copyCurrentLocation() (tea.Model, tea.Cmd) {
	if m.inSidebar() && m.treeCursor >= 0 && m.treeCursor < len(m.treeRows) {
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
	if startNo > 0 {
		loc = formatLineRange(m.selectedPath+":", startNo, endNo)
	}

	m.clearVisualSelection()
	return m, copyAsyncCmd(loc, "Copied "+loc)
}

func (m Model) extractSelectedCode() (string, int) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return "", 0
	}
	selected := m.selectedDiffLines()
	hasNonDel := slices.ContainsFunc(selected, func(l *snapshot.DiffLine) bool {
		return l.Kind != snapshot.LineDel
	})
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
	return m.copyCommentsMarkdown(comments.OpenHumanComments(m.comments), "open")
}

func (m Model) copyCommentsMarkdown(targets []comments.Comment, label string) (tea.Model, tea.Cmd) {
	md := comments.FormatSelectedMarkdownWithContext(targets, m.agentReviewContextBlock())
	if md == "" {
		m.statusMsg = fmt.Sprintf("No %s comments to copy", label)
		return m, nil
	}
	return m, copyAsyncCmd(md, fmt.Sprintf("Copied %d %s comment(s) as Markdown to clipboard", len(targets), label))
}

func (m Model) sendOpenCommentsToPane() (tea.Model, tea.Cmd) {
	open := comments.OpenHumanComments(m.comments)
	if len(open) == 0 {
		if agentOpen := m.openAgentCommentCount(); agentOpen > 0 {
			m.statusMsg = fmt.Sprintf(
				"No human open comments (%d agent note(s) skipped — press %s to select or %s to send current)",
				agentOpen,
				m.keymap.Primary(actCommentsSelect),
				m.keymap.Primary(actCommentsSendOne),
			)
		} else if len(m.comments) > 0 {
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
	if fenceLang, _, ok := specialLangForFilename(path); ok {
		return fenceLang
	}

	switch strings.ToLower(filepath.Ext(path)) {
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
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp"
	case ".cs":
		return "csharp"
	case ".sh", ".zsh", ".bash":
		return "bash"
	case ".json", ".jsonc":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".md", ".markdown":
		return "markdown"
	case ".proto":
		return "protobuf"
	case ".tf", ".hcl":
		return "hcl"
	}

	if lex := matchLexerByPath(path, firstLine); lex != nil {
		if cfg := lex.Config(); cfg != nil && len(cfg.Aliases) > 0 {
			return strings.ToLower(cfg.Aliases[0])
		}
	}
	return ""
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) == 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}

func cleanAgentMeta(raw string) string {
	s := strings.TrimSpace(sanitizeSingleLine(raw))
	return strings.ReplaceAll(s, "`", "'")
}

func isHexRef(s string) bool {
	if len(s) < 7 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func (m Model) agentBranchDescriptor() (branch, base, baseHash string) {
	branch = cleanAgentMeta(m.summary.Branch)
	base = cleanAgentMeta(m.summary.BaseName)
	if base == "" {
		base = cleanAgentMeta(m.branchBase)
	}
	label := cleanAgentMeta(m.summary.Label)
	if left, right, ok := strings.Cut(label, " → "); ok {
		if branch == "" {
			branch = strings.TrimSpace(left)
		}
		if base == "" {
			rhs := strings.TrimSpace(right)
			if paren := strings.Index(rhs, " ("); paren > 0 {
				rhs = strings.TrimSpace(rhs[:paren])
			}
			base = rhs
		}
	} else if base == "" && strings.HasPrefix(label, "vs ") {
		base = strings.TrimSpace(strings.TrimPrefix(label, "vs "))
	}
	if base == "" {
		base = cleanAgentMeta(m.summary.BaseRef)
	}
	ref := cleanAgentMeta(m.summary.BaseRef)
	if isHexRef(ref) {
		short := ref[:7]
		if short != base && !strings.HasPrefix(base, short) {
			baseHash = short
		}
	}
	return branch, base, baseHash
}

func (m Model) agentReviewContextBlock() string {
	if m.reviewFile != "" {
		return ""
	}
	if m.scope == snapshot.ScopeUncommitted {
		switch m.changesFilter {
		case snapshot.ChangesStaged:
			return "Review Context: `staged` (HEAD vs Git index)\nTarget: Edit files directly in the current working tree (re-stage if needed)."
		case snapshot.ChangesUnstaged:
			return "Review Context: `unstaged` (Git index vs working tree)\nTarget: Edit files directly in the current working tree."
		default:
			return ""
		}
	}
	switch m.scope {
	case snapshot.ScopeCommit:
		var shortHash, subject string
		if m.commitIdx >= 0 && m.commitIdx < len(m.commits) {
			c := m.commits[m.commitIdx]
			shortHash = cleanAgentMeta(c.ShortHash)
			if shortHash == "" && c.Hash != "" {
				shortHash = cleanAgentMeta(c.Hash[:min(7, len(c.Hash))])
			}
			subject = truncateRunes(strings.ReplaceAll(cleanAgentMeta(c.Subject), `"`, "'"), 60)
		}
		if shortHash == "" {
			shortHash = cleanAgentMeta(m.summary.Label)
			if shortHash == "" && m.summary.HeadRef != "" {
				shortHash = cleanAgentMeta(m.summary.HeadRef[:min(7, len(m.summary.HeadRef))])
			}
		}
		switch {
		case shortHash != "" && subject != "":
			return fmt.Sprintf("Review Context: historical commit `%s` (%q) — lines are from this commit, not current working tree.", shortHash, subject)
		case shortHash != "":
			return fmt.Sprintf("Review Context: historical commit `%s` — lines are from this commit, not current working tree.", shortHash)
		default:
			return "Review Context: historical commit snapshot — lines are from this commit, not current working tree."
		}
	case snapshot.ScopeBranch:
		branch, base, baseHash := m.agentBranchDescriptor()
		var line1 string
		switch {
		case branch != "" && base != "" && baseHash != "":
			line1 = fmt.Sprintf("Review Context: `branch-diff` (`%s` vs `%s`, merge-base `%s`)", branch, base, baseHash)
		case branch != "" && base != "":
			line1 = fmt.Sprintf("Review Context: `branch-diff` (`%s` vs `%s`)", branch, base)
		case base != "" && baseHash != "":
			line1 = fmt.Sprintf("Review Context: `branch-diff` (vs `%s`, merge-base `%s`)", base, baseHash)
		case base != "":
			line1 = fmt.Sprintf("Review Context: `branch-diff` (vs `%s`)", base)
		default:
			line1 = "Review Context: `branch-diff`"
		}
		line2 := "Target: Edit files directly in the current working tree (reviewed lines may come from earlier commits on this branch, not only unstaged changes)."
		if branch != "" {
			line2 = fmt.Sprintf("Target: Edit files directly in the current working tree on branch `%s` (reviewed lines may come from earlier commits on this branch, not only unstaged changes).", branch)
		}
		return line1 + "\n" + line2
	case snapshot.ScopeLastTurn:
		turnDesc := "agent turn"
		if m.turnIdx >= 0 && m.turnIdx < len(m.turns) {
			tr := m.turns[m.turnIdx]
			agent := cleanAgentMeta(tr.Agent)
			if agent == "" {
				agent = "agent"
			}
			turnDesc = fmt.Sprintf("%s turn #%d", agent, tr.Index)
		}
		if m.isReadOnlyScope() {
			return fmt.Sprintf("Review Context: historical `%s` — snapshot from that turn, not current working tree.", turnDesc)
		}
		return fmt.Sprintf("Review Context: `%s` (turn start to current working tree)\nTarget: Edit files directly in the current working tree.", turnDesc)
	case snapshot.ScopeRange:
		spec := cleanAgentMeta(m.summary.Label)
		if spec == "" {
			spec = cleanAgentMeta(m.diffRange)
		}
		if spec != "" {
			return fmt.Sprintf("Review Context: `git-diff` (`%s`) — lines are from this diff range, not necessarily the current working tree.", spec)
		}
		return "Review Context: `git-diff` — lines are from this diff range, not necessarily the current working tree."
	case snapshot.ScopeStdin:
		label := cleanAgentMeta(m.summary.Label)
		if label != "" && label != "stdin" {
			return fmt.Sprintf("Review Context: `piped-diff` (`%s`) — external patch, not necessarily the current working tree.", label)
		}
		return "Review Context: `piped-diff` — external patch, not necessarily the current working tree."
	default:
		return ""
	}
}

func (m Model) commentReviewContextTag() string {
	return m.agentReviewContextBlock()
}

func (m Model) formatSelectedCodeForAgent() (string, int) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return "", 0
	}
	selected := m.selectedDiffLines()
	minNew, maxNew := 0, 0
	minOld, maxOld := 0, 0
	allDeleted := true
	hasDel := false

	for _, l := range selected {
		if l.Kind == snapshot.LineDel {
			hasDel = true
		} else {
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

	isMixedDiff := hasDel && !allDeleted && (!m.isSplitActive() || !m.splitSelectLeft)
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
		loc = formatLineRange(m.selectedPath+":old L", minOld, maxOld) + " (deleted)"
	case m.isSplitActive() && m.splitSelectLeft && !isMixedDiff && minOld > 0:
		loc = formatLineRange(m.selectedPath+":old L", minOld, maxOld)
	case minNew > 0:
		loc = formatLineRange(m.selectedPath+":", minNew, maxNew)
	case minOld > 0:
		loc = formatLineRange(m.selectedPath+":old L", minOld, maxOld)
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
	fence := comments.SafeCodeFence(strings.Join(bodyLines, "\n"))
	var sb strings.Builder
	if quote := comments.FormatBlockquote(m.agentReviewContextBlock()); quote != "" {
		sb.WriteString(quote)
		sb.WriteString("\n\n")
	}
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

func sendFallbackMsg(clipErr error, fallbackStatus string, primaryErr error) actionDoneMsg {
	if clipErr == nil || supportsOSC52Clipboard() {
		return actionDoneMsg{status: fallbackStatus, fromSend: true}
	}
	return actionDoneMsg{err: primaryErr, fromSend: true}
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
			progState  string
			progApp    string
			progStatus bool
		)
		probeCtx, probeCancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		var wg sync.WaitGroup
		wg.Go(func() { shellName, idle = isRexPaneIdleShell(probeCtx, sessionID, blockID) })
		wg.Go(func() { progState, progApp, progStatus = rexPaneProgramStatus(probeCtx, sessionID, blockID) })
		wg.Wait()
		probeCancel()

		if idle {
			return sendFallbackMsg(
				clipErr,
				fmt.Sprintf("Source pane is at idle %s prompt — copied %s to clipboard instead", shellName, req.itemDesc),
				fmt.Errorf("source pane is at idle %s prompt and clipboard copy failed: %w", shellName, clipErr),
			)
		}

		if err := sendToRexPane(ctx, sessionID, blockID, req.text); err != nil {
			return sendFallbackMsg(
				clipErr,
				fmt.Sprintf("Rex send failed (%v) — copied %s to clipboard instead", err, req.itemDesc),
				err,
			)
		}

		if progStatus && progState == "working" {
			paneDesc := "source pane"
			if progApp != "" {
				paneDesc = progApp + " pane"
			}
			if req.afterPaste != nil {
				status := fmt.Sprintf("Pasted %s into busy %s (working) — marked sent; press Enter there when ready", req.itemDesc, paneDesc)
				res := req.afterPaste(status)
				if done, ok := res.(actionDoneMsg); ok {
					done.keepOverlay = true
					return done
				}
				return res
			}
			return actionDoneMsg{
				status:      fmt.Sprintf("Pasted %s into busy %s (working) — press Enter there when ready", req.itemDesc, paneDesc),
				fromSend:    true,
				keepOverlay: true,
			}
		}
		minimized, focused := minimizeSelfAndFocusSource(ctx, sessionID, blockID)
		status := fmt.Sprintf("Pasted %s into source pane — press Cmd+Shift+F & Enter", req.itemDesc)
		if minimized || focused {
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
			return sendFallbackMsg(
				clipErr,
				fmt.Sprintf("tmux pane %s is at idle %s prompt — copied %s to clipboard instead", tmuxPane, shellName, req.itemDesc),
				fmt.Errorf("tmux pane %s is at idle %s prompt and clipboard copy failed: %w", tmuxPane, shellName, clipErr),
			)
		}
		if err := sendToTmuxPane(ctx, tmuxPane, req.text); err != nil {
			return sendFallbackMsg(
				clipErr,
				fmt.Sprintf("tmux send failed (%v) — copied %s to clipboard instead", err, req.itemDesc),
				err,
			)
		}
		status := fmt.Sprintf("Pasted %s into tmux pane %s — press Enter to send", req.itemDesc, tmuxPane)
		if req.afterPaste != nil {
			return req.afterPaste(status)
		}
		return actionDoneMsg{status: status, fromSend: true}
	}

	// 3. Plain terminal fallback: clipboard.
	return sendFallbackMsg(clipErr, fmt.Sprintf("Copied %s to clipboard (no Rex/tmux source pane)", req.itemDesc), clipErr)
}

func (m Model) startPaneDelivery(text, itemDesc string, afterPaste func(status string) tea.Msg) (tea.Model, tea.Cmd) {
	m.sending = true
	req := pasteDeliveryRequest{
		repoDir:         m.repoDir,
		fallbackSession: m.sourceSession,
		fallbackBlock:   m.sourceBlock,
		fallbackTmux:    m.sourceTmuxPane,
		text:            text,
		itemDesc:        itemDesc,
		afterPaste:      afterPaste,
	}
	m.statusMsg = fmt.Sprintf("Sending %s to source pane...", itemDesc)
	deliverCmd := func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return deliverTextToSourcePane(ctx, req)
	}
	return m, tea.Batch(tea.SetClipboard(text), deliverCmd)
}

func (m Model) sendSelectedCodeToPane() (tea.Model, tea.Cmd) {
	if !m.canSendToAgent() {
		m.statusMsg = "Read-only snapshot — press y to copy code instead"
		return m, nil
	}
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
	return m.startPaneDelivery(payload, fmt.Sprintf("%d line(s) of code", count), nil)
}

func (m Model) sendCommentsToPane(targets []comments.Comment, label string) (tea.Model, tea.Cmd) {
	if m.sending {
		m.statusMsg = "Already sending to source pane..."
		return m, nil
	}
	md := comments.FormatSelectedMarkdownWithContext(targets, m.agentReviewContextBlock())
	if md == "" {
		m.statusMsg = fmt.Sprintf("No %s comments to send", label)
		return m, nil
	}
	sentIDs := make([]string, 0, len(targets))
	for _, c := range targets {
		sentIDs = append(sentIDs, c.ID)
	}
	store := m.commentsStore()
	return m.startPaneDelivery(md, fmt.Sprintf("%d %s comment(s)", len(sentIDs), label), func(status string) tea.Msg {
		return markCommentsSent(store, sentIDs, status)
	})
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

func (m Model) appendCommentCmd(item comments.Comment, status string) tea.Cmd {
	if item.ReviewContext == "" {
		item.ReviewContext = m.commentReviewContextTag()
	}
	store := m.commentsStore()
	return func() tea.Msg {
		now := time.Now().UTC()
		item.ID = fmt.Sprintf("c-%d", now.UnixNano())
		item.Kind = comments.NormalizeKind(item.Kind)
		item.Status = comments.StatusOpen
		item.Author = comments.AuthorHuman
		item.CreatedAt = now
		item.UpdatedAt = now
		if err := store.Update(func(existing []comments.Comment) ([]comments.Comment, bool, error) {
			return append(existing, item), true, nil
		}); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{status: status, reload: true, keepCursor: true}
	}
}

func (m Model) saveGeneralCommentCmd(kind comments.Kind, body string) tea.Cmd {
	return m.appendCommentCmd(comments.Comment{
		Side: comments.SideNew,
		Kind: kind,
		Body: body,
	}, "Saved general review comment")
}

func (m Model) saveCommentCmd(target *snapshot.DiffLine, endLine int, kind comments.Kind, snippet, body string) tea.Cmd {
	filePath := m.selectedPath
	if filePath == "" {
		return nil
	}
	side := comments.SideNew
	startLine := target.NewLine
	if target.Kind == snapshot.LineDel {
		side = comments.SideOld
		startLine = target.OldLine
	}
	endLine = max(endLine, startLine)
	if snippet == "" {
		snippet = target.Text
	}
	return m.appendCommentCmd(comments.Comment{
		Path:        filePath,
		Side:        side,
		StartLine:   startLine,
		EndLine:     endLine,
		Kind:        kind,
		Snippet:     snippet,
		ContextHash: comments.HashContext(snippet),
		Body:        body,
	}, "Saved comment on "+formatLineRange(filepath.Base(filePath)+":", startLine, endLine))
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

func (m *Model) currentCommentRowID(actionDesc string) (string, bool) {
	if m.cursorRow < 0 || m.cursorRow >= len(m.rows) || !m.rows[m.cursorRow].isComment {
		m.statusMsg = "Move cursor onto a comment row to " + actionDesc
		return "", false
	}
	return m.rows[m.cursorRow].commentID, true
}

func (m Model) toggleCurrentCommentStatus() (tea.Model, tea.Cmd) {
	id, ok := m.currentCommentRowID("toggle open/resolved")
	if !ok {
		return m, nil
	}
	return m, m.toggleCommentStatusByID(id)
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
	id, ok := m.currentCommentRowID("delete it")
	if !ok {
		return m, nil
	}
	if m.inlineDeleteConfirmID != id {
		m.inlineDeleteConfirmID = id
		m.statusMsg = fmt.Sprintf("Press %s again to delete comment, Esc to cancel", m.keymap.Primary(actDeleteComment))
		return m, nil
	}
	m.inlineDeleteConfirmID = ""
	return m, m.deleteCommentByID(id)
}

func (m Model) deleteCommentByID(id string) tea.Cmd {
	store := m.commentsStore()
	return func() tea.Msg {
		if err := store.Update(func(list []comments.Comment) ([]comments.Comment, bool, error) {
			origLen := len(list)
			filtered := slices.DeleteFunc(slices.Clone(list), func(c comments.Comment) bool {
				return c.ID == id
			})
			return filtered, len(filtered) != origLen, nil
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
			origLen := len(list)
			kept := slices.DeleteFunc(slices.Clone(list), func(c comments.Comment) bool {
				return c.Status != comments.StatusOpen
			})
			removed = origLen - len(kept)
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

func (m *Model) validateRevertAllowed() bool {
	if m.reviewFile != "" {
		m.statusMsg = "Revert is unavailable in single-file review mode"
		return false
	}
	if m.isStaticDiffMode() {
		m.statusMsg = "Revert is unavailable in static diff/stdin view"
		return false
	}
	changesKey := m.keymap.Primary(actScopeChanges)
	if m.scope == snapshot.ScopeCommit {
		m.statusMsg = fmt.Sprintf("Commits view is read-only — switch to %s:Changes to revert", changesKey)
		return false
	}
	if m.scope == snapshot.ScopeBranch {
		m.statusMsg = fmt.Sprintf("Revert applies to uncommitted changes only — switch to %s:Changes", changesKey)
		return false
	}
	if m.scope == snapshot.ScopeUncommitted && m.changesFilter != snapshot.ChangesAll {
		m.statusMsg = fmt.Sprintf("Staged/unstaged view is read-only — press %s for All changes to revert", m.keymap.Primary(actCycleChangesFilter))
		return false
	}
	if !m.canRevert() {
		m.statusMsg = fmt.Sprintf("Historical turn is read-only — switch to %s:Changes to revert", changesKey)
		return false
	}
	return true
}

func (m Model) revertCurrentHunk() (tea.Model, tea.Cmd) {
	if !m.validateRevertAllowed() {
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
	confirmKey := fmt.Sprintf("%s#%d", file.Path, hunkIdx)
	if m.revertConfirmHunk != confirmKey {
		m.revertConfirmHunk = confirmKey
		m.statusMsg = fmt.Sprintf("Press %s again to revert hunk #%d of %s, Esc to cancel", m.keymap.Primary(actRevertHunk), hunkIdx+1, filepath.Base(file.Path))
		return m, nil
	}
	m.revertConfirmHunk = ""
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
	if !m.validateRevertAllowed() {
		return m, nil
	}
	idx := m.selectedIdx
	if m.inSidebar() {
		if m.treeCursor < 0 || m.treeCursor >= len(m.treeRows) {
			m.statusMsg = "Select a changed file to revert"
			return m, nil
		}
		tr := m.treeRows[m.treeCursor]
		if tr.isDir || tr.groupKind != "" || tr.fileIdx < 0 {
			m.statusMsg = "Select a changed file to revert"
			return m, nil
		}
		idx = tr.fileIdx
	}
	if idx < 0 || idx >= len(m.summary.Files) {
		m.statusMsg = "Select a changed file to revert"
		return m, nil
	}
	file := m.summary.Files[idx]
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

func (m Model) nearestEditorLine() int {
	rowNewLine := func(idx int) int {
		if idx < 0 || idx >= len(m.rows) {
			return 0
		}
		if l := m.rowLineForAction(m.rows[idx]); l != nil && l.NewLine > 0 {
			return l.NewLine
		}
		return 0
	}
	if ln := rowNewLine(m.cursorRow); ln > 0 {
		return ln
	}
	for delta := 1; delta < len(m.rows); delta++ {
		if ln := rowNewLine(m.cursorRow + delta); ln > 0 {
			return ln
		}
		if ln := rowNewLine(m.cursorRow - delta); ln > 0 {
			return ln
		}
	}
	return 1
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

	lineNo := m.nearestEditorLine()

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
		if !slices.Contains(extraArgs, "--wait") && !slices.Contains(extraArgs, "-w") {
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
	if m.inSidebar() && m.treeCursor < len(m.treeRows) {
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
	m.reviewedFiles = m.ensureScopeReviewedMap(m.scope)
	saveEligible := m.reviewFile == "" && (m.commentStore == nil || !m.commentStore.IsMemory())

	if m.reviewedFiles[f.Path] == digest {
		delete(m.reviewedFiles, f.Path)
		m.recomputeDerivedCaches()
		if m.hideReviewed {
			m.rebuildTree()
			m.syncTreeCursorToSelected()
		}
		m.statusMsg = fmt.Sprintf("Unmarked %s reviewed (%d/%d)", filepath.Base(f.Path), m.reviewedCount(), len(m.summary.Files))
		if saveEligible {
			seq := m.reviewedSaveGate.nextSeq(m.scope)
			return m, saveReviewedScopeCmd(m.repoDir, m.scope, m.reviewedFiles, m.reviewedSaveGate, seq)
		}
		return m, nil
	}

	m.reviewedFiles[f.Path] = digest
	m.recomputeDerivedCaches()
	var saveCmd tea.Cmd
	if saveEligible {
		seq := m.reviewedSaveGate.nextSeq(m.scope)
		saveCmd = saveReviewedScopeCmd(m.repoDir, m.scope, m.reviewedFiles, m.reviewedSaveGate, seq)
	}
	total := len(m.summary.Files)
	done := m.reviewedCount()
	if done == total {
		if m.hideReviewed {
			m.rebuildTree()
		}
		m.statusMsg = fmt.Sprintf("All %d changed file(s) reviewed ✓", total)
		return m, saveCmd
	}

	// Auto-advance to the next unreviewed changed file in visible sidebar order.
	m.pushJumpPoint()
	var cmd tea.Cmd
	order := m.visibleChangedFileIndices()
	pos := slices.Index(order, idx)
	if pos < 0 || len(order) <= 1 {
		order = make([]int, total)
		for i := range order {
			order[i] = i
		}
		pos = idx
	}
	for offset := 1; offset < len(order); offset++ {
		nextIdx := order[(pos+offset)%len(order)]
		candidate := m.summary.Files[nextIdx]
		if !m.isFileReviewed(candidate.Path) {
			cmd = m.selectChangedFile(nextIdx, candidate.Path)
			if m.hideReviewed {
				m.rebuildTree()
			}
			m.syncTreeCursorToSelected()
			break
		}
	}
	if cmd == nil && m.hideReviewed {
		m.rebuildTree()
	}
	m.statusMsg = fmt.Sprintf("Marked %s reviewed (%d/%d)", filepath.Base(f.Path), done, total)
	return m, tea.Batch(cmd, saveCmd)
}
