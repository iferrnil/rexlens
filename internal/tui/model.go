// Package tui implements the Bubble Tea v2 translucent Diff viewer for Rex terminal.
package tui

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexeditor/internal/comments"
	"github.com/lang/rexeditor/internal/snapshot"
)

const watchInterval = 2 * time.Second

// TreeSide controls whether the changed-files sidebar renders on the left or right.
type TreeSide string

// Supported sidebar positions.
const (
	TreeLeft  TreeSide = "left"
	TreeRight TreeSide = "right"
)

type focusArea int

const (
	focusFiles focusArea = iota
	focusDiff
)

type diffLoadedMsg struct {
	summary  snapshot.DiffSummary
	comments []comments.Comment
	err      error
	silent   bool
}

type watchTickMsg struct{}

type actionDoneMsg struct {
	status string
	reload bool
	err    error
}

type renderedRow struct {
	text      string
	isHunk    bool
	isComment bool
	commentID string
	hunkIdx   int
	line      *snapshot.DiffLine
}

// Options configures the TUI startup state.
type Options struct {
	RepoDir  string
	Scope    snapshot.Scope
	TreeSide TreeSide
	TreeMode string // "all" | "changed"
}

// Model holds the state of the Bubble Tea v2 diff viewer.
type Model struct {
	repoDir       string
	scope         snapshot.Scope
	treeSide      TreeSide
	summary       snapshot.DiffSummary
	comments      []comments.Comment
	loadErr       error
	loading       bool
	pendingUpdate bool
	statusMsg     string
	width         int
	height        int
	focused       bool
	activePane    focusArea
	showSidebar   bool
	showAllFiles  bool
	splitMode     bool
	selectedIdx   int // >= 0 when viewing a changed file, -1 when viewing an unchanged file
	selectedPath  string
	collapsedDirs map[string]bool
	treeRows      []treeRow
	treeCursor    int
	fileScroll    int
	diffScroll    int
	cursorRow     int
	rows          []renderedRow
	theme         Theme
	hl            *syntaxHighlighter

	// Inline filter, help & comment input state.
	showHelp      bool
	filterMode    bool
	filterQuery   string
	commentMode   bool
	commentInput  string
	commentTarget *snapshot.DiffLine
	quitConfirm   bool
}

// Run starts the interactive Bubble Tea v2 TUI program.
func Run(ctx context.Context, opts Options) error {
	if opts.RepoDir == "" {
		opts.RepoDir = "."
	}
	if opts.Scope == "" {
		opts.Scope = snapshot.ScopeUncommitted
	}
	if opts.TreeSide != TreeRight {
		opts.TreeSide = TreeLeft
	}

	m := newModel(opts)
	p := tea.NewProgram(m, tea.WithContext(ctx))
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("running tui program: %w", err)
	}
	return nil
}

func newModel(opts Options) Model {
	side := opts.TreeSide
	if side != TreeRight {
		side = TreeLeft
	}
	showAll := opts.TreeMode != "changed"
	return Model{
		repoDir:       opts.RepoDir,
		scope:         opts.Scope,
		treeSide:      side,
		comments:      []comments.Comment{},
		collapsedDirs: map[string]bool{},
		treeRows:      []treeRow{},
		loading:       true,
		focused:       true,
		activePane:    focusDiff,
		showSidebar:   true,
		showAllFiles:  showAll,
		splitMode:     false,
		selectedIdx:   -1,
		rows:          []renderedRow{},
		theme:         newTheme(true),
		hl:            newSyntaxHighlighter(),
	}
}

// Init queries the Rex terminal background color (OSC 11), loads initial diff, and arms silent watch.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		tea.RequestBackgroundColor,
		loadDiffCmd(m.repoDir, m.scope, false),
		watchTickCmd(),
	)
}

func watchTickCmd() tea.Cmd {
	return tea.Tick(watchInterval, func(time.Time) tea.Msg {
		return watchTickMsg{}
	})
}

func loadDiffCmd(repoDir string, scope snapshot.Scope, silent bool) tea.Cmd {
	return func() tea.Msg {
		summary, err := snapshot.ComputeDiff(context.Background(), repoDir, scope)
		if err != nil {
			return diffLoadedMsg{err: err, silent: silent}
		}
		store := comments.NewStore(repoDir)
		cmts, cErr := store.Load()
		if cErr != nil {
			cmts = []comments.Comment{}
		}
		return diffLoadedMsg{summary: summary, comments: cmts, silent: silent}
	}
}

// Update handles keyboard, mouse, resize, focus, silent watch, and async review messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.rebuildDiffRows()
		return m, nil

	case tea.BackgroundColorMsg:
		m.theme = newTheme(msg.IsDark())
		m.rebuildDiffRows()
		return m, nil

	case tea.FocusMsg:
		m.focused = true
		if m.pendingUpdate {
			m.pendingUpdate = false
			return m, loadDiffCmd(m.repoDir, m.scope, true)
		}
		return m, nil

	case tea.BlurMsg:
		m.focused = false
		return m, nil

	case watchTickMsg:
		if m.loading || m.commentMode || m.filterMode {
			return m, watchTickCmd()
		}
		return m, tea.Batch(loadDiffCmd(m.repoDir, m.scope, true), watchTickCmd())

	case diffLoadedMsg:
		m.loading = false
		if msg.err != nil {
			if !msg.silent {
				m.loadErr = msg.err
			}
			return m, nil
		}
		m.loadErr = nil

		changed := msg.summary.HeadRef != m.summary.HeadRef ||
			msg.summary.BaseRef != m.summary.BaseRef ||
			len(msg.comments) != len(m.comments) ||
			len(msg.summary.Files) != len(m.summary.Files)

		// Rex unfocused etiquette: do not disturb layout/scroll while user is in agent pane.
		if msg.silent && !m.focused {
			if changed {
				m.pendingUpdate = true
			}
			return m, nil
		}

		if msg.silent && !changed {
			return m, nil
		}

		m.pendingUpdate = false
		m.summary = msg.summary
		m.comments = msg.comments
		m.reconcileSelection()
		m.rebuildTree()
		m.rebuildDiffRows()
		m.clampCursor()
		return m, nil

	case actionDoneMsg:
		if msg.err != nil {
			m.statusMsg = "Error: " + msg.err.Error()
			return m, nil
		}
		m.statusMsg = msg.status
		if msg.reload {
			m.loading = true
			return m, loadDiffCmd(m.repoDir, m.scope, false)
		}
		return m, nil

	case tea.MouseWheelMsg:
		delta := 3
		if msg.Button == tea.MouseWheelUp {
			delta = -3
		}
		if m.isPointInSidebar(msg.X) {
			m.moveTreeCursor(delta / 3)
		} else {
			m.moveCursor(delta)
		}
		return m, nil

	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft && m.isPointInSidebar(msg.X) {
			row := msg.Y - 3 + m.fileScroll
			if row >= 0 && row < len(m.treeRows) {
				m.treeCursor = row
				m.activateTreeRow(row)
			}
		}
		return m, nil

	case tea.KeyPressMsg:
		if m.commentMode {
			return m.handleCommentKey(msg)
		}
		if m.filterMode {
			return m.handleFilterKey(msg)
		}
		return m.handleKey(msg)
	}

	return m, nil
}

func (m *Model) reconcileSelection() {
	if m.selectedPath != "" {
		for i, f := range m.summary.Files {
			if f.Path == m.selectedPath || (f.OldPath != "" && f.OldPath == m.selectedPath) {
				m.selectedIdx = i
				m.selectedPath = f.Path
				return
			}
		}
		// Keep unchanged file selected if it still exists in AllFiles.
		if m.showAllFiles {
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
	if m.showAllFiles && len(m.summary.AllFiles) > 0 {
		m.selectedPath = m.summary.AllFiles[0]
		return
	}
	m.selectedPath = ""
}

func (m *Model) rebuildTree() {
	m.treeRows = buildTreeRows(m.summary.Files, m.summary.AllFiles, m.showAllFiles, m.collapsedDirs, m.filterQuery)
	if m.treeCursor >= len(m.treeRows) {
		m.treeCursor = max(0, len(m.treeRows)-1)
	}
	for i, r := range m.treeRows {
		if !r.isDir && r.path == m.selectedPath {
			m.treeCursor = i
			break
		}
	}
	m.ensureTreeVisible()
}

func (m *Model) activateTreeRow(idx int) {
	if idx < 0 || idx >= len(m.treeRows) {
		return
	}
	row := m.treeRows[idx]
	if row.isDir {
		m.collapsedDirs[row.path] = !m.collapsedDirs[row.path]
		m.rebuildTree()
		return
	}
	if row.path != m.selectedPath || row.fileIdx != m.selectedIdx {
		m.selectedIdx = row.fileIdx
		m.selectedPath = row.path
		m.diffScroll = 0
		m.cursorRow = 0
		m.rebuildDiffRows()
	}
}

func (m Model) handleFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.filterMode = false
		m.filterQuery = ""
		m.rebuildTree()
		return m, nil
	case "enter":
		m.filterMode = false
		return m, nil
	case "backspace":
		runes := []rune(m.filterQuery)
		if len(runes) > 0 {
			m.filterQuery = string(runes[:len(runes)-1])
			m.rebuildTree()
		}
		return m, nil
	default:
		if msg.Text != "" {
			m.filterQuery += msg.Text
			m.rebuildTree()
		}
		return m, nil
	}
}

func (m Model) handleCommentKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.commentMode = false
		m.commentInput = ""
		m.commentTarget = nil
		m.statusMsg = "Comment cancelled"
		return m, nil
	case "enter":
		body := strings.TrimSpace(m.commentInput)
		target := m.commentTarget
		m.commentMode = false
		m.commentInput = ""
		m.commentTarget = nil
		if body == "" || target == nil {
			return m, nil
		}
		return m, m.saveCommentCmd(target, body)
	case "backspace":
		runes := []rune(m.commentInput)
		if len(runes) > 0 {
			m.commentInput = string(runes[:len(runes)-1])
		}
		return m, nil
	default:
		if msg.Text != "" {
			m.commentInput += msg.Text
		}
		return m, nil
	}
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.showHelp {
		switch key {
		case "h", "?", "esc", "q":
			m.showHelp = false
			return m, nil
		case "ctrl+c":
			return m, tea.Quit
		default:
			return m, nil
		}
	}

	if m.quitConfirm {
		if key == "q" || key == "ctrl+c" {
			return m, tea.Quit
		}
		m.quitConfirm = false
		m.statusMsg = ""
		if key == "esc" {
			return m, nil
		}
	}

	switch key {
	case "ctrl+c":
		return m, tea.Quit
	case "q":
		if openCnt := m.openCommentCount(); openCnt > 0 {
			m.quitConfirm = true
			m.statusMsg = fmt.Sprintf("%d open comment(s) pending — press q again to quit, Esc to stay", openCnt)
			return m, nil
		}
		return m, tea.Quit
	case "esc":
		if m.filterQuery != "" {
			m.filterQuery = ""
			m.rebuildTree()
			return m, nil
		}
		m.statusMsg = ""
		return m, nil
	case "/":
		m.filterMode = true
		m.showSidebar = true
		m.activePane = focusFiles
		return m, nil
	case "tab":
		if m.sidebarVisible() {
			if m.activePane == focusFiles {
				m.activePane = focusDiff
			} else {
				m.activePane = focusFiles
			}
		}
		return m, nil
	case "b":
		m.showSidebar = !m.showSidebar
		if !m.sidebarVisible() {
			m.activePane = focusDiff
		}
		m.rebuildDiffRows()
		return m, nil
	case "B":
		if m.treeSide == TreeLeft {
			m.treeSide = TreeRight
			m.statusMsg = "File tree moved to right"
		} else {
			m.treeSide = TreeLeft
			m.statusMsg = "File tree moved to left"
		}
		return m, nil
	case "a":
		m.showAllFiles = !m.showAllFiles
		if m.showAllFiles {
			m.statusMsg = "Tree: full repository (changed files marked)"
		} else {
			m.statusMsg = "Tree: changed files only"
		}
		m.reconcileSelection()
		m.rebuildTree()
		m.rebuildDiffRows()
		return m, nil
	case "s":
		m.splitMode = !m.splitMode
		m.rebuildDiffRows()
		return m, nil
	case "1":
		return m.switchScope(snapshot.ScopeLastTurn)
	case "2":
		return m.switchScope(snapshot.ScopeUncommitted)
	case "3":
		return m.switchScope(snapshot.ScopeBranch)
	case "r":
		m.loading = true
		m.pendingUpdate = false
		m.statusMsg = "Reloading..."
		return m, loadDiffCmd(m.repoDir, m.scope, false)
	case "[":
		m.moveFileSelection(-1)
		return m, nil
	case "]":
		m.moveFileSelection(1)
		return m, nil
	case "n":
		m.jumpHunk(1)
		return m, nil
	case "N":
		m.jumpHunk(-1)
		return m, nil
	case "C":
		m.jumpNextComment()
		return m, nil
	case "j", "down":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.moveTreeCursor(1)
		} else {
			m.moveCursor(1)
		}
		return m, nil
	case "k", "up":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.moveTreeCursor(-1)
		} else {
			m.moveCursor(-1)
		}
		return m, nil
	case "h", "?":
		m.showHelp = true
		return m, nil
	case "left":
		if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor < len(m.treeRows) {
			row := m.treeRows[m.treeCursor]
			if row.isDir && row.expanded {
				m.collapsedDirs[row.path] = true
				m.rebuildTree()
			}
		}
		return m, nil
	case "l", "right":
		if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor < len(m.treeRows) {
			row := m.treeRows[m.treeCursor]
			if row.isDir && !row.expanded {
				m.collapsedDirs[row.path] = false
				m.rebuildTree()
			}
		}
		return m, nil
	case "d", "ctrl+d", "pgdown":
		m.moveCursor(max(1, m.contentHeight()/2))
		return m, nil
	case "u", "ctrl+u", "pgup":
		m.moveCursor(-max(1, m.contentHeight()/2))
		return m, nil
	case "g", "home":
		m.cursorRow = 0
		m.diffScroll = 0
		return m, nil
	case "G", "end":
		m.cursorRow = max(0, len(m.rows)-1)
		m.diffScroll = m.maxDiffScroll()
		return m, nil
	case "enter", " ":
		if m.activePane == focusFiles && m.sidebarVisible() {
			if m.treeCursor < len(m.treeRows) {
				wasFile := !m.treeRows[m.treeCursor].isDir
				m.activateTreeRow(m.treeCursor)
				if wasFile && key == "enter" {
					m.activePane = focusDiff
				}
			}
		}
		return m, nil
	case "c":
		return m.startComment()
	case "t":
		return m.toggleCurrentCommentStatus()
	case "D":
		return m.deleteCurrentComment()
	case "x":
		return m.revertCurrentHunk()
	case "X":
		return m.revertCurrentFile()
	case "e":
		return m.openExternalEditor()
	}

	return m, nil
}

func (m Model) startComment() (tea.Model, tea.Cmd) {
	if len(m.rows) == 0 || m.cursorRow < 0 || m.cursorRow >= len(m.rows) {
		return m, nil
	}
	target := m.rows[m.cursorRow].line
	if target == nil {
		m.statusMsg = "Move cursor to a code line to add a comment"
		return m, nil
	}
	m.commentMode = true
	m.commentInput = ""
	m.commentTarget = target
	m.statusMsg = ""
	return m, nil
}

func (m Model) saveCommentCmd(target *snapshot.DiffLine, body string) tea.Cmd {
	filePath := m.selectedPath
	if filePath == "" {
		return nil
	}
	repoDir := m.repoDir

	side := comments.SideNew
	lineNo := target.NewLine
	if target.Kind == snapshot.LineDel {
		side = comments.SideOld
		lineNo = target.OldLine
	}

	return func() tea.Msg {
		store := comments.NewStore(repoDir)
		existing, err := store.Load()
		if err != nil {
			return actionDoneMsg{err: err}
		}

		now := time.Now().UTC()
		item := comments.Comment{
			ID:          fmt.Sprintf("c-%d", now.UnixNano()),
			Path:        filePath,
			Side:        side,
			StartLine:   lineNo,
			EndLine:     lineNo,
			Snippet:     target.Text,
			ContextHash: comments.HashContext(target.Text),
			Body:        body,
			Status:      comments.StatusOpen,
			Author:      "human",
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		existing = append(existing, item)
		if err := store.Save(existing); err != nil {
			return actionDoneMsg{err: err}
		}

		return actionDoneMsg{
			status: fmt.Sprintf("Saved comment on %s:%d", filepath.Base(filePath), lineNo),
			reload: true,
		}
	}
}

func (m Model) toggleCurrentCommentStatus() (tea.Model, tea.Cmd) {
	if m.cursorRow < 0 || m.cursorRow >= len(m.rows) || !m.rows[m.cursorRow].isComment {
		m.statusMsg = "Move cursor onto a comment row to toggle open/resolved"
		return m, nil
	}
	id := m.rows[m.cursorRow].commentID
	repoDir := m.repoDir

	return m, func() tea.Msg {
		store := comments.NewStore(repoDir)
		list, err := store.Load()
		if err != nil {
			return actionDoneMsg{err: err}
		}
		var newStatus comments.Status
		for i := range list {
			if list[i].ID == id {
				if list[i].Status == comments.StatusResolved {
					list[i].Status = comments.StatusOpen
				} else {
					list[i].Status = comments.StatusResolved
				}
				list[i].UpdatedAt = time.Now().UTC()
				newStatus = list[i].Status
				break
			}
		}
		if err := store.Save(list); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			status: fmt.Sprintf("Comment marked %s", newStatus),
			reload: true,
		}
	}
}

func (m Model) deleteCurrentComment() (tea.Model, tea.Cmd) {
	if m.cursorRow < 0 || m.cursorRow >= len(m.rows) || !m.rows[m.cursorRow].isComment {
		m.statusMsg = "Move cursor onto a comment row to delete it"
		return m, nil
	}
	id := m.rows[m.cursorRow].commentID
	repoDir := m.repoDir

	return m, func() tea.Msg {
		store := comments.NewStore(repoDir)
		list, err := store.Load()
		if err != nil {
			return actionDoneMsg{err: err}
		}
		filtered := make([]comments.Comment, 0, len(list))
		for _, c := range list {
			if c.ID != id {
				filtered = append(filtered, c)
			}
		}
		if err := store.Save(filtered); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			status: "Deleted comment",
			reload: true,
		}
	}
}

func (m Model) revertCurrentHunk() (tea.Model, tea.Cmd) {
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
	if m.selectedIdx < 0 || m.selectedIdx >= len(m.summary.Files) {
		return m, nil
	}
	file := m.summary.Files[m.selectedIdx]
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

	editorBin := os.Getenv("VISUAL")
	if editorBin == "" {
		editorBin = os.Getenv("EDITOR")
	}
	if editorBin == "" {
		editorBin = "vi"
	}

	lineNo := 1
	if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].line != nil {
		if l := m.rows[m.cursorRow].line.NewLine; l > 0 {
			lineNo = l
		}
	}

	args := buildEditorArgs(editorBin, absPath, lineNo)
	cmd := exec.Command(editorBin, args...)
	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			status: fmt.Sprintf("Returned from %s", filepath.Base(editorBin)),
			reload: true,
		}
	})
}

func buildEditorArgs(editorBin, path string, lineNo int) []string {
	base := filepath.Base(editorBin)
	switch base {
	case "vi", "vim", "nvim", "nano":
		return []string{fmt.Sprintf("+%d", lineNo), path}
	case "hx", "helix":
		return []string{fmt.Sprintf("%s:%d", path, lineNo)}
	case "code", "cursor":
		return []string{"--wait", "--goto", fmt.Sprintf("%s:%d", path, lineNo)}
	default:
		return []string{path}
	}
}

func (m Model) switchScope(scope snapshot.Scope) (tea.Model, tea.Cmd) {
	if m.scope == scope {
		return m, nil
	}
	m.scope = scope
	m.loading = true
	return m, loadDiffCmd(m.repoDir, m.scope, false)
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

	row := m.treeRows[m.treeCursor]
	if !row.isDir && (row.path != m.selectedPath || row.fileIdx != m.selectedIdx) {
		m.selectedIdx = row.fileIdx
		m.selectedPath = row.path
		m.diffScroll = 0
		m.cursorRow = 0
		m.rebuildDiffRows()
	}
}

func (m *Model) moveFileSelection(delta int) {
	if len(m.summary.Files) == 0 {
		return
	}
	next := m.selectedIdx + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.summary.Files) {
		next = len(m.summary.Files) - 1
	}
	if next == m.selectedIdx {
		return
	}
	m.selectedIdx = next
	m.selectedPath = m.summary.Files[next].Path
	m.diffScroll = 0
	m.cursorRow = 0
	m.rebuildTree()
	m.rebuildDiffRows()
}

func (m *Model) ensureTreeVisible() {
	h := m.contentHeight()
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

func (m *Model) jumpHunk(dir int) {
	if len(m.rows) == 0 {
		return
	}
	if dir > 0 {
		for i := m.cursorRow + 1; i < len(m.rows); i++ {
			if m.rows[i].isHunk {
				m.cursorRow = i
				m.clampCursor()
				return
			}
		}
		return
	}
	for i := m.cursorRow - 1; i >= 0; i-- {
		if m.rows[i].isHunk {
			m.cursorRow = i
			m.clampCursor()
			return
		}
	}
}

func (m *Model) jumpNextComment() {
	if len(m.rows) == 0 {
		return
	}
	for offset := 1; offset <= len(m.rows); offset++ {
		idx := (m.cursorRow + offset) % len(m.rows)
		if m.rows[idx].isComment {
			m.cursorRow = idx
			m.clampCursor()
			return
		}
	}
	m.statusMsg = "No comments in this file"
}

func (m Model) maxDiffScroll() int {
	h := m.contentHeight()
	if len(m.rows) <= h {
		return 0
	}
	return len(m.rows) - h
}

func (m Model) sidebarVisible() bool {
	return m.showSidebar && m.width >= 76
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

func (m Model) sidebarWidth() int {
	if !m.sidebarVisible() {
		return 0
	}
	w := m.width / 4
	if w < 24 {
		w = 24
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
	h := m.height - 5
	if h < 1 {
		return 1
	}
	return h
}

func (m Model) openCommentCount() int {
	count := 0
	for _, c := range m.comments {
		if c.Status == comments.StatusOpen {
			count++
		}
	}
	return count
}

func (m Model) fileOpenCommentCount(path string) int {
	count := 0
	for _, c := range m.comments {
		if c.Path == path && c.Status == comments.StatusOpen {
			count++
		}
	}
	return count
}

func (m Model) commentsForLine(path string, line snapshot.DiffLine) []comments.Comment {
	out := []comments.Comment{}
	for _, c := range m.comments {
		if c.Path != path {
			continue
		}
		matchOld := c.Side == comments.SideOld && line.OldLine > 0 && line.OldLine == c.StartLine
		matchNew := c.Side == comments.SideNew && line.NewLine > 0 && line.NewLine == c.StartLine
		if matchOld || matchNew {
			out = append(out, c)
		}
	}
	return out
}

func (m *Model) rebuildDiffRows() {
	m.rows = []renderedRow{}
	innerWidth := max(16, m.diffWidth()-5)

	// Changed file: render full unified/split diff.
	if m.selectedIdx >= 0 && m.selectedIdx < len(m.summary.Files) {
		file := m.summary.Files[m.selectedIdx]
		if file.Binary {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  Binary file changed (preview skipped)")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}
		if file.Truncated {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  File exceeds display limit (>2MB or >50k lines)")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}

		useSplit := m.splitMode && innerWidth >= 84
		for idx, hunk := range file.Hunks {
			if idx > 0 {
				m.rows = append(m.rows, renderedRow{text: "", hunkIdx: -1})
			}
			header := lipgloss.NewStyle().
				Foreground(m.theme.HunkHeader).
				Bold(true).
				Render(ansi.Truncate(hunk.Header, innerWidth, "…"))
			m.rows = append(m.rows, renderedRow{text: header, isHunk: true, hunkIdx: idx})

			if useSplit {
				m.appendSplitHunk(file.Path, idx, hunk, innerWidth)
			} else {
				m.appendUnifiedHunk(file.Path, idx, hunk, innerWidth)
			}
		}
		return
	}

	// Unchanged file selected in full-repo tree: render Chroma syntax-highlighted read-only preview.
	if m.selectedPath != "" {
		lines, isBin, isTrunc, err := snapshot.ReadFilePreview(m.repoDir, m.selectedPath)
		if err != nil {
			msg := lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render("  Cannot read file: " + err.Error())
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}
		if isBin {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  Binary file (preview skipped)")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}
		if isTrunc {
			msg := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  File exceeds preview limit (>2MB or >50k lines)")
			m.rows = append(m.rows, renderedRow{text: msg, hunkIdx: -1})
			return
		}

		codeW := max(8, innerWidth-8)
		gutterStyle := lipgloss.NewStyle().Foreground(m.theme.LineNumFg)
		for i, text := range lines {
			lineObj := snapshot.DiffLine{
				Kind:    snapshot.LineContext,
				OldLine: i + 1,
				NewLine: i + 1,
				Text:    text,
			}
			rendered := m.hl.renderCodeLine(m.selectedPath, lineObj, m.theme, nil, nil)
			rendered = ansi.Truncate(rendered, codeW, "…")
			row := gutterStyle.Render(fmt.Sprintf(" %4d │ ", i+1)) + rendered
			m.rows = append(m.rows, renderedRow{
				text:    row,
				hunkIdx: -1,
				line:    &lineObj,
			})
			for _, c := range m.commentsForLine(m.selectedPath, lineObj) {
				m.rows = append(m.rows, renderedRow{
					text:      m.renderInlineComment(c, innerWidth),
					isComment: true,
					commentID: c.ID,
					hunkIdx:   -1,
				})
			}
		}
	}
}

func (m *Model) appendUnifiedHunk(path string, hunkIdx int, hunk snapshot.Hunk, width int) {
	gutterW := 11
	codeW := max(8, width-gutterW-2)

	for i := range hunk.Lines {
		line := hunk.Lines[i]
		lineCopy := line

		oldStr := "    "
		if line.OldLine > 0 {
			oldStr = fmt.Sprintf("%4d", line.OldLine)
		}
		newStr := "    "
		if line.NewLine > 0 {
			newStr = fmt.Sprintf("%4d", line.NewLine)
		}

		var marker string
		var markerColor color.Color
		var lineBg color.Color
		var wordBg color.Color

		switch line.Kind {
		case snapshot.LineAdd:
			marker = "+"
			markerColor = m.theme.StatusAdd
			lineBg = m.theme.AddLineBg
			wordBg = m.theme.AddWordBg
		case snapshot.LineDel:
			marker = "-"
			markerColor = m.theme.StatusDel
			lineBg = m.theme.DelLineBg
			wordBg = m.theme.DelWordBg
		default:
			marker = " "
			markerColor = m.theme.LineNumFg
		}

		gutterStyle := lipgloss.NewStyle().Foreground(m.theme.LineNumFg)
		markStyle := lipgloss.NewStyle().Foreground(markerColor).Bold(line.Kind != snapshot.LineContext)
		if lineBg != nil {
			gutterStyle = gutterStyle.Background(lineBg)
			markStyle = markStyle.Background(lineBg)
		}

		renderedCode := m.hl.renderCodeLine(path, line, m.theme, lineBg, wordBg)
		renderedCode = ansi.Truncate(renderedCode, codeW, "…")

		if lineBg != nil {
			vis := ansi.StringWidth(renderedCode)
			if vis < codeW {
				pad := lipgloss.NewStyle().Background(lineBg).Render(strings.Repeat(" ", codeW-vis))
				renderedCode += pad
			}
		}

		row := gutterStyle.Render(" "+oldStr+" "+newStr+" ") + markStyle.Render(marker+" ") + renderedCode
		m.rows = append(m.rows, renderedRow{
			text:    row,
			hunkIdx: hunkIdx,
			line:    &lineCopy,
		})

		for _, c := range m.commentsForLine(path, line) {
			m.rows = append(m.rows, renderedRow{
				text:      m.renderInlineComment(c, width),
				isComment: true,
				commentID: c.ID,
				hunkIdx:   hunkIdx,
			})
		}
	}
}

func (m *Model) appendSplitHunk(path string, hunkIdx int, hunk snapshot.Hunk, width int) {
	sep := lipgloss.NewStyle().Foreground(m.theme.BorderInactive).Render(" │ ")
	colW := max(10, (width-3)/2)

	lines := hunk.Lines
	for i := 0; i < len(lines); {
		if lines[i].Kind == snapshot.LineContext {
			lineCopy := lines[i]
			left := m.renderSplitCell(path, &lineCopy, colW, true)
			right := m.renderSplitCell(path, &lineCopy, colW, false)
			m.rows = append(m.rows, renderedRow{text: left + sep + right, hunkIdx: hunkIdx, line: &lineCopy})
			i++
			continue
		}

		delStart := i
		for i < len(lines) && lines[i].Kind == snapshot.LineDel {
			i++
		}
		delEnd := i

		addStart := i
		for i < len(lines) && lines[i].Kind == snapshot.LineAdd {
			i++
		}
		addEnd := i

		rows := max(delEnd-delStart, addEnd-addStart)
		for k := range rows {
			var leftLine *snapshot.DiffLine
			var rightLine *snapshot.DiffLine
			var primary *snapshot.DiffLine
			if delStart+k < delEnd {
				lc := lines[delStart+k]
				leftLine = &lc
				primary = leftLine
			}
			if addStart+k < addEnd {
				rc := lines[addStart+k]
				rightLine = &rc
				primary = rightLine
			}
			left := m.renderSplitCell(path, leftLine, colW, true)
			right := m.renderSplitCell(path, rightLine, colW, false)
			m.rows = append(m.rows, renderedRow{text: left + sep + right, hunkIdx: hunkIdx, line: primary})
		}
	}
}

func (m *Model) renderSplitCell(path string, line *snapshot.DiffLine, colW int, isLeft bool) string {
	if line == nil {
		return strings.Repeat(" ", colW)
	}

	num := line.NewLine
	if isLeft {
		num = line.OldLine
	}
	numStr := "    "
	if num > 0 {
		numStr = fmt.Sprintf("%4d", num)
	}

	var lineBg color.Color
	var wordBg color.Color
	switch line.Kind {
	case snapshot.LineAdd:
		lineBg = m.theme.AddLineBg
		wordBg = m.theme.AddWordBg
	case snapshot.LineDel:
		lineBg = m.theme.DelLineBg
		wordBg = m.theme.DelWordBg
	}

	codeW := max(4, colW-6)
	gutterStyle := lipgloss.NewStyle().Foreground(m.theme.LineNumFg)
	if lineBg != nil {
		gutterStyle = gutterStyle.Background(lineBg)
	}

	code := m.hl.renderCodeLine(path, *line, m.theme, lineBg, wordBg)
	code = ansi.Truncate(code, codeW, "…")
	vis := ansi.StringWidth(code)
	if vis < codeW {
		padStyle := lipgloss.NewStyle()
		if lineBg != nil {
			padStyle = padStyle.Background(lineBg)
		}
		code += padStyle.Render(strings.Repeat(" ", codeW-vis))
	}

	return gutterStyle.Render(numStr+" ") + code
}

func (m Model) renderInlineComment(c comments.Comment, width int) string {
	badgeColor := m.theme.StatusMod
	switch c.Status {
	case comments.StatusResolved:
		badgeColor = m.theme.StatusAdd
	case comments.StatusStale:
		badgeColor = m.theme.StatusDel
	}

	badge := lipgloss.NewStyle().Foreground(badgeColor).Bold(true).Render("[" + string(c.Status) + "]")
	body := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(" " + c.Body)
	box := lipgloss.NewStyle().
		Background(m.theme.AccentBg).
		Padding(0, 1).
		Render("↳ " + badge + body)
	return "   " + ansi.Truncate(box, max(10, width-4), "…")
}

// View renders the translucent Bubble Tea v2 view.
func (m Model) View() tea.View {
	if m.width == 0 || m.height == 0 {
		v := tea.NewView("")
		v.AltScreen = true
		v.MouseMode = tea.MouseModeCellMotion
		return v
	}

	header := m.renderHeader()
	body := m.renderBody()
	footer := m.renderFooter()

	out := lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
	v := tea.NewView(out)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m Model) renderHeader() string {
	title := lipgloss.NewStyle().
		Foreground(m.theme.Accent).
		Bold(true).
		Render(" rexeditor")

	scopes := []struct {
		key   string
		label string
		scope snapshot.Scope
	}{
		{"1", "Last Turn", snapshot.ScopeLastTurn},
		{"2", "Uncommitted", snapshot.ScopeUncommitted},
		{"3", "Branch", snapshot.ScopeBranch},
	}

	var tabs []string
	for _, sc := range scopes {
		label := fmt.Sprintf(" %s:%s ", sc.key, sc.label)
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

	stats := fmt.Sprintf(
		"%d files  %s %s",
		m.summary.TotalFiles,
		lipgloss.NewStyle().Foreground(m.theme.StatusAdd).Render(fmt.Sprintf("+%d", m.summary.TotalAdditions)),
		lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render(fmt.Sprintf("-%d", m.summary.TotalDeletions)),
	)

	if openCnt := m.openCommentCount(); openCnt > 0 {
		stats += "  " + lipgloss.NewStyle().
			Foreground(m.theme.StatusMod).
			Bold(true).
			Render(fmt.Sprintf("• %d open", openCnt))
	}
	if m.pendingUpdate {
		stats += "  " + lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render("• updated (r)")
	}

	modeLabel := "unified"
	if m.splitMode {
		modeLabel = "split"
	}
	meta := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("["+modeLabel+"]  ") + stats

	line1 := title + "  " + strings.Join(tabs, " ") + "   " + meta
	return ansi.Truncate(line1, m.width, "…") + "\n"
}

func (m Model) renderBody() string {
	h := m.contentHeight()
	if m.loading {
		return lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Height(h + 2).
			Render("  Loading git diff...")
	}
	if m.loadErr != nil {
		return lipgloss.NewStyle().
			Foreground(m.theme.StatusDel).
			Height(h + 2).
			Render("  Error: " + m.loadErr.Error())
	}
	if len(m.treeRows) == 0 && len(m.summary.Files) == 0 {
		return lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Height(h + 2).
			Render("  Working tree clean — no changes in scope " + string(m.scope))
	}

	if m.showHelp {
		return m.renderHelpOverlay(h)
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

func (m Model) renderSidebar(h int) string {
	w := m.sidebarWidth()
	innerW := max(10, w-2)

	borderColor := m.theme.BorderInactive
	if m.focused && m.activePane == focusFiles {
		borderColor = m.theme.BorderActive
	}

	lines := make([]string, 0, h)
	end := min(len(m.treeRows), m.fileScroll+h)
	for i := m.fileScroll; i < end; i++ {
		r := m.treeRows[i]
		indent := strings.Repeat("  ", r.depth)
		var row string

		if r.isDir {
			arrow := "▾"
			if !r.expanded {
				arrow = "▸"
			}
			dirColor := m.theme.TextMuted
			dot := ""
			if r.hasChanges {
				dirColor = m.theme.TextPrimary
				dot = " " + lipgloss.NewStyle().Foreground(m.theme.StatusDel).Render("•")
			}
			dirStyle := lipgloss.NewStyle().Foreground(dirColor).Bold(true)
			row = " " + indent + dirStyle.Render(arrow+" "+ansi.Truncate(r.label+"/", max(4, innerW-len(indent)-6), "…")) + dot
		} else {
			cmtSuffix := ""
			if cnt := m.fileOpenCommentCount(r.path); cnt > 0 {
				cmtSuffix = fmt.Sprintf(" (%d)", cnt)
			}
			if r.hasChanges {
				changedColor := m.theme.StatusDel
				badge := lipgloss.NewStyle().Foreground(changedColor).Bold(true).Render(r.status)
				text := lipgloss.NewStyle().Foreground(changedColor).Render(ansi.Truncate(r.label+cmtSuffix, max(4, innerW-len(indent)-5), "…"))
				row = " " + indent + badge + " " + text
			} else {
				text := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(ansi.Truncate(r.label+cmtSuffix, max(4, innerW-len(indent)-5), "…"))
				row = " " + indent + "  " + text
			}
		}

		isSelected := (!r.isDir && r.path == m.selectedPath) || (m.activePane == focusFiles && i == m.treeCursor)
		if isSelected {
			vis := ansi.StringWidth(row)
			if vis < innerW {
				row += strings.Repeat(" ", innerW-vis)
			}
			row = lipgloss.NewStyle().
				Background(m.theme.SelectBg).
				Foreground(m.theme.TextPrimary).
				Bold(true).
				Render(row)
		} else {
			row = lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(row)
		}
		lines = append(lines, row)
	}

	for len(lines) < h {
		lines = append(lines, "")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(w - 2).
		Height(h).
		Render(strings.Join(lines, "\n"))
}

func (m Model) renderDiffPane(h int) string {
	w := m.diffWidth()
	borderColor := m.theme.BorderInactive
	if m.focused && (m.activePane == focusDiff || !m.sidebarVisible()) {
		borderColor = m.theme.BorderActive
	}

	lines := make([]string, 0, h)
	start := min(m.diffScroll, len(m.rows))
	end := min(len(m.rows), start+h)
	for i := start; i < end; i++ {
		prefix := " "
		if i == m.cursorRow {
			prefix = lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render("▸")
		}
		lines = append(lines, prefix+m.rows[i].text)
	}
	for len(lines) < h {
		lines = append(lines, "")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(borderColor).
		Width(max(10, w-2)).
		Height(h).
		Render(strings.Join(lines, "\n"))
}

func (m Model) renderHelpOverlay(h int) string {
	title := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render("Shortcuts  (press h or Esc to close)")
	keyStyle := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Width(14)
	descStyle := lipgloss.NewStyle().Foreground(m.theme.TextPrimary)
	secStyle := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Bold(true)

	row := func(k, d string) string {
		return "  " + keyStyle.Render(k) + descStyle.Render(d)
	}

	lines := []string{
		" " + title,
		"",
		" " + secStyle.Render("Navigation"),
		row("j / k, ↑ / ↓", "Move cursor / scroll"),
		row("d / u", "Half-page down / up"),
		row("g / G", "Jump to top / bottom"),
		row("n / N", "Next / previous hunk"),
		row("[ / ]", "Previous / next changed file"),
		row("Tab", "Switch focus (diff ↔ file tree)"),
		row("/", "Fuzzy filter file tree"),
		row("← / → / Enter", "Collapse / expand directory or open file"),
		"",
		" " + secStyle.Render("View & Layout"),
		row("1 / 2 / 3", "Scope: Last Turn / Uncommitted / Branch"),
		row("s", "Toggle unified / split diff"),
		row("a", "Toggle full repo tree / changed files only"),
		row("b / B", "Toggle tree visibility / flip left ↔ right"),
		row("r", "Reload diff"),
		"",
		" " + secStyle.Render("Review & Actions"),
		row("c", "Add inline comment on cursor line"),
		row("C", "Jump to next comment"),
		row("t / D", "Toggle comment open↔resolved / delete comment"),
		row("x / X", "Revert current hunk / revert entire file"),
		row("e", "Open file at cursor line in $EDITOR"),
		row("h / ?", "Toggle this help"),
		row("q", "Quit"),
	}

	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(m.theme.BorderActive).
		Width(max(20, m.width-2)).
		Height(h).
		Render(strings.Join(lines, "\n"))
}

func (m Model) renderFooter() string {
	if m.filterMode {
		prompt := lipgloss.NewStyle().Foreground(m.theme.Accent).Bold(true).Render(" Filter / ")
		input := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(m.filterQuery + "█")
		hint := lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render("  [Enter apply · Esc clear]")
		return ansi.Truncate(prompt+input+hint, m.width, "…")
	}

	if m.commentMode && m.commentTarget != nil {
		lineNo := m.commentTarget.NewLine
		if m.commentTarget.Kind == snapshot.LineDel {
			lineNo = m.commentTarget.OldLine
		}
		prompt := lipgloss.NewStyle().
			Foreground(m.theme.Accent).
			Bold(true).
			Render(fmt.Sprintf(" Comment :%d > ", lineNo))
		input := lipgloss.NewStyle().
			Foreground(m.theme.TextPrimary).
			Render(m.commentInput + "█")
		hint := lipgloss.NewStyle().
			Foreground(m.theme.TextMuted).
			Render("  [Enter save · Esc cancel]")
		return ansi.Truncate(prompt+input+hint, m.width, "…")
	}

	if m.statusMsg != "" {
		return ansi.Truncate(
			lipgloss.NewStyle().Foreground(m.theme.StatusMod).Bold(true).Render(" "+m.statusMsg),
			m.width,
			"…",
		)
	}

	fileInfo := ""
	if m.selectedPath != "" {
		fileInfo = fmt.Sprintf(" %s  ", m.selectedPath)
	}

	treeMode := "all"
	if !m.showAllFiles {
		treeMode = "changed"
	}
	keys := fmt.Sprintf("j/k move · c comment · s split · a %s · h help · q quit", treeMode)
	line := lipgloss.NewStyle().Foreground(m.theme.TextPrimary).Render(fileInfo) +
		lipgloss.NewStyle().Foreground(m.theme.TextMuted).Render(keys)
	return ansi.Truncate(line, m.width, "…")
}
