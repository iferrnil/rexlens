// Package tui implements the Bubble Tea v2 translucent Diff viewer for Rex terminal.
package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexeditor/internal/comments"
	"github.com/lang/rexeditor/internal/snapshot"
)

const (
	watchIntervalFocused = 2 * time.Second
	watchIntervalBlurred = 10 * time.Second
)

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
	summary     snapshot.DiffSummary
	comments    []comments.Comment
	turns       []snapshot.TurnRecord
	commits     []snapshot.CommitInfo
	fingerprint string
	err         error
	silent      bool
}

type watchTickMsg struct{}

type fingerprintMsg struct {
	fp string
}

type globalSearchMsg struct {
	query string
	hits  []SearchHit
	err   error
}

type jumpPoint struct {
	path string
	line int
}

type actionDoneMsg struct {
	status     string
	reload     bool
	keepCursor bool
	err        error
}

type memoryCommentsMsg struct {
	comments []comments.Comment
	status   string
}

type renderedRow struct {
	text      string
	lazy      *lazyRowSpec
	isHunk    bool
	isComment bool
	commentID string
	hunkIdx   int
	line      *snapshot.DiffLine
}

// Options configures the TUI startup state.
type Options struct {
	RepoDir        string
	Scope          snapshot.Scope
	TreeSide       TreeSide
	TreeMode       string // "all" | "changed"
	SourceSession  string // optional Rex session ID of the pane that invoked rexeditor
	SourceBlock    string // optional Rex block ID of the pane that invoked rexeditor
	SourceTmuxPane string // optional tmux pane ID of the invoking pane
	ReviewFile     string // optional single file path for `rexeditor review <file>` mode
	MemoryComments bool   // keep comments purely in memory (zero disk writes)
}

// Model holds the state of the Bubble Tea v2 diff viewer.
type Model struct {
	repoDir           string
	sourceSession     string
	sourceBlock       string
	sourceTmuxPane    string
	reviewFile        string
	memoryComments    bool
	scope             snapshot.Scope
	treeSide          TreeSide
	summary           snapshot.DiffSummary
	comments          []comments.Comment
	turns             []snapshot.TurnRecord
	turnIdx           int // -1 means latest turn
	commits           []snapshot.CommitInfo
	commitIdx         int
	fingerprint       string
	loadErr           error
	loading           bool
	pendingUpdate     bool
	preserveCursor    bool
	statusMsg         string
	width             int
	height            int
	focused           bool
	activePane        focusArea
	showSidebar       bool
	showAllFiles      bool
	fullContext       bool
	wrapLines         bool
	splitMode         bool
	hScroll           int
	selectedIdx       int // >= 0 when viewing a changed file, -1 when viewing an unchanged file
	selectedPath      string
	dirExpanded       map[string]bool
	turnExpanded      map[int]bool
	commitExpanded    map[int]bool
	reviewedFiles     map[string]string
	expandedGenerated map[string]bool
	treeRows          []treeRow
	treeCursor        int
	fileScroll        int
	diffScroll        int
	cursorRow         int
	rows              []renderedRow
	theme             Theme
	hl                *syntaxHighlighter

	// Visual range selection, search, outline, global search, overlays, jump history, help & comment state.
	visualMode          bool
	visualAnchor        int
	searchMode          bool
	searchQuery         string
	searchCursor        int
	searchMatches       []int
	searchMatchIdx      int
	outlineMode         bool
	outlineQuery        string
	outlineCursorPos    int
	outlineSymbols      []SymbolItem
	outlineCursor       int
	grepMode            bool
	grepInputFocused    bool
	grepQuery           string
	grepCursorPos       int
	grepHits            []SearchHit
	grepCursor          int
	commentsListMode    bool
	commentsOpenOnly    bool
	commentsCursor      int
	compactExport       bool
	paletteMode         bool
	paletteQuery        string
	paletteCursorPos    int
	paletteCursor       int
	jumpStack           []jumpPoint
	showHelp            bool
	helpScroll          int
	filterMode          bool
	filterQuery         string
	filterCursor        int
	commentMode         bool
	commentGeneral      bool
	commentEditID       string
	commentKind         comments.Kind
	commentInput        string
	commentCursor       int
	commentTarget       *snapshot.DiffLine
	commentEndLine      int
	commentRangeSnippet string
	quitConfirm         bool
	revertConfirmPath   string
}

// Run starts the interactive Bubble Tea v2 TUI program.
func Run(ctx context.Context, opts Options) error {
	if opts.RepoDir == "" {
		opts.RepoDir = "."
	}
	if opts.ReviewFile == "" {
		opts.RepoDir = snapshot.ResolveRepoRoot(ctx, opts.RepoDir)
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
	showSidebar := true
	selectedPath := ""
	wrapLines := false
	if opts.ReviewFile != "" {
		showSidebar = false
		selectedPath = opts.ReviewFile
		ext := strings.ToLower(filepath.Ext(opts.ReviewFile))
		if ext == ".md" || ext == ".markdown" || ext == ".txt" {
			wrapLines = true
		}
	}
	return Model{
		repoDir:           opts.RepoDir,
		sourceSession:     opts.SourceSession,
		sourceBlock:       opts.SourceBlock,
		sourceTmuxPane:    opts.SourceTmuxPane,
		reviewFile:        opts.ReviewFile,
		memoryComments:    opts.MemoryComments,
		scope:             opts.Scope,
		treeSide:          side,
		comments:          []comments.Comment{},
		turns:             []snapshot.TurnRecord{},
		turnIdx:           -1,
		commits:           []snapshot.CommitInfo{},
		commitIdx:         0,
		dirExpanded:       map[string]bool{},
		turnExpanded:      map[int]bool{},
		commitExpanded:    map[int]bool{},
		reviewedFiles:     map[string]string{},
		expandedGenerated: map[string]bool{},
		treeRows:          []treeRow{},
		loading:           true,
		focused:           true,
		activePane:        focusDiff,
		showSidebar:       showSidebar,
		showAllFiles:      showAll,
		fullContext:       true,
		wrapLines:         wrapLines,
		splitMode:         false,
		selectedIdx:       -1,
		selectedPath:      selectedPath,
		rows:              []renderedRow{},
		theme:             newTheme(true),
		hl:                newSyntaxHighlighter(),
	}
}

// Init queries the Rex terminal background color (OSC 11), loads initial diff, and arms silent watch.
func (m Model) Init() tea.Cmd {
	if m.reviewFile != "" {
		return tea.Batch(
			tea.RequestBackgroundColor,
			loadReviewFileCmd(m.repoDir, m.reviewFile, m.memoryComments, m.comments),
		)
	}
	return tea.Batch(
		tea.RequestBackgroundColor,
		loadDiffCmd(m.repoDir, m.scope, m.turnIdx, "", false),
		watchTickCmd(true),
	)
}

func loadReviewFileCmd(repoDir, reviewFile string, memoryOnly bool, existing []comments.Comment) tea.Cmd {
	cloned := slices.Clone(existing)
	return func() tea.Msg {
		if _, _, _, err := snapshot.ReadFilePreview(repoDir, reviewFile); err != nil {
			return diffLoadedMsg{err: err}
		}

		cmts := cloned
		if !memoryOnly {
			store := comments.NewStore(repoDir)
			if _, cErr := store.Load(); cErr != nil {
				cmts = []comments.Comment{}
			} else {
				_ = store.Update(func(cur []comments.Comment) ([]comments.Comment, bool, error) {
					reconciled, changed := comments.ReconcileStale(repoDir, cur)
					cmts = reconciled
					return reconciled, changed, nil
				})
			}
		} else if cmts == nil {
			cmts = []comments.Comment{}
		}

		return diffLoadedMsg{
			summary: snapshot.DiffSummary{
				Scope:    snapshot.ScopeUncommitted,
				Label:    "review",
				Files:    []snapshot.FileChange{},
				AllFiles: []string{reviewFile},
			},
			comments: cmts,
			turns:    []snapshot.TurnRecord{},
			commits:  []snapshot.CommitInfo{},
		}
	}
}

func watchTickCmd(focused bool) tea.Cmd {
	d := watchIntervalBlurred
	if focused {
		d = watchIntervalFocused
	}
	return tea.Tick(d, func(time.Time) tea.Msg {
		return watchTickMsg{}
	})
}

func checkFingerprintCmd(repoDir string) tea.Cmd {
	return func() tea.Msg {
		return fingerprintMsg{fp: snapshot.ComputeFingerprint(context.Background(), repoDir)}
	}
}

func loadDiffCmd(repoDir string, scope snapshot.Scope, turnIdx int, commitHash string, silent bool) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		hist, _ := snapshot.LoadTurnHistory(repoDir)
		commits, _ := snapshot.ListCommits(ctx, repoDir, 30)

		var summary snapshot.DiffSummary
		var err error

		switch scope {
		case snapshot.ScopeLastTurn:
			if len(hist.Turns) > 0 {
				pos := turnIdx
				if pos < 0 || pos >= len(hist.Turns) {
					pos = len(hist.Turns) - 1
				}
				summary, err = snapshot.ComputeTurnDiff(ctx, repoDir, pos)
			} else {
				summary, err = snapshot.ComputeDiff(ctx, repoDir, snapshot.ScopeUncommitted)
				summary.Scope = snapshot.ScopeLastTurn
				summary.Label = "No turns yet (showing All Changes)"
			}
		case snapshot.ScopeCommit:
			hash := commitHash
			if hash == "" && len(commits) > 0 {
				hash = commits[0].Hash
			}
			summary, err = snapshot.ComputeCommitDiff(ctx, repoDir, hash)
		default:
			summary, err = snapshot.ComputeDiff(ctx, repoDir, scope)
		}

		if err != nil {
			return diffLoadedMsg{err: err, silent: silent}
		}

		store := comments.NewStore(repoDir)
		cmts, cErr := store.Load()
		if cErr != nil {
			cmts = []comments.Comment{}
		} else {
			_ = store.Update(func(cur []comments.Comment) ([]comments.Comment, bool, error) {
				reconciled, changed := comments.ReconcileStale(repoDir, cur)
				cmts = reconciled
				return reconciled, changed, nil
			})
		}

		return diffLoadedMsg{
			summary:     summary,
			comments:    cmts,
			turns:       hist.Turns,
			commits:     commits,
			fingerprint: snapshot.ComputeFingerprint(ctx, repoDir),
			silent:      silent,
		}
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
		m.pendingUpdate = false
		if m.reviewFile != "" {
			m.rebuildDiffRows()
			m.clampCursor()
			return m, nil
		}
		// Always refresh immediately on focus/restore from minimized so view is 100% live.
		return m, m.reloadCmd(true)

	case tea.BlurMsg:
		m.focused = false
		return m, nil

	case watchTickMsg:
		if m.reviewFile != "" {
			return m, nil
		}
		if m.loading || m.commentMode || m.filterMode || m.searchMode || m.outlineMode || m.grepMode {
			return m, watchTickCmd(m.focused)
		}
		return m, tea.Batch(checkFingerprintCmd(m.repoDir), watchTickCmd(m.focused))

	case globalSearchMsg:
		if msg.query != m.grepQuery {
			return m, nil
		}
		if msg.err != nil {
			m.statusMsg = "Search error: " + msg.err.Error()
			return m, nil
		}
		m.grepHits = msg.hits
		m.grepCursor = 0
		if len(m.grepHits) > 0 {
			m.grepInputFocused = false
		}
		return m, nil

	case fingerprintMsg:
		if msg.fp == "" || msg.fp == m.fingerprint {
			return m, nil
		}
		if !m.focused {
			// Unfocused/minimized: mark updated without spawning heavy diff subprocesses.
			m.pendingUpdate = true
			return m, nil
		}
		return m, m.reloadCmd(true)

	case diffLoadedMsg:
		m.loading = false
		if msg.err != nil {
			if !msg.silent {
				m.loadErr = msg.err
			}
			return m, nil
		}
		m.loadErr = nil
		prevFingerprint := m.fingerprint
		if msg.fingerprint != "" {
			m.fingerprint = msg.fingerprint
		}

		changed := (msg.fingerprint != "" && msg.fingerprint != prevFingerprint) ||
			msg.summary.HeadRef != m.summary.HeadRef ||
			msg.summary.BaseRef != m.summary.BaseRef ||
			len(msg.comments) != len(m.comments) ||
			len(msg.summary.Files) != len(m.summary.Files) ||
			len(msg.turns) != len(m.turns) ||
			len(msg.commits) != len(m.commits)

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
		m.turns = msg.turns
		if m.turnIdx < 0 || m.turnIdx >= len(m.turns) {
			m.turnIdx = max(0, len(m.turns)-1)
		}
		m.commits = msg.commits
		if m.commitIdx >= len(m.commits) {
			m.commitIdx = max(0, len(m.commits)-1)
		}
		m.reconcileSelection()
		m.rebuildTree()
		m.rebuildDiffRows()
		if list := m.filteredComments(); m.commentsCursor >= len(list) {
			m.commentsCursor = max(0, len(list)-1)
		}
		preserve := m.preserveCursor
		m.preserveCursor = false
		if !msg.silent && !preserve {
			m.jumpToFirstChange()
		} else {
			m.clampCursor()
		}
		return m, nil

	case memoryCommentsMsg:
		m.comments = msg.comments
		m.statusMsg = msg.status
		m.rebuildDiffRows()
		if list := m.filteredComments(); m.commentsCursor >= len(list) {
			m.commentsCursor = max(0, len(list)-1)
		}
		m.clampCursor()
		return m, nil

	case actionDoneMsg:
		if msg.err != nil {
			m.statusMsg = "Error: " + msg.err.Error()
		} else {
			m.statusMsg = msg.status
		}
		if msg.reload {
			m.preserveCursor = msg.keepCursor
			m.loading = true
			return m, m.reloadCmd(false)
		}
		return m, nil

	case tea.MouseWheelMsg:
		delta := 3
		if msg.Button == tea.MouseWheelUp {
			delta = -3
		}
		if m.showHelp {
			m.scrollHelp(delta)
			return m, nil
		}
		if m.commentsListMode {
			items := m.filteredComments()
			m.commentsCursor = clampIndex(m.commentsCursor+delta/3, len(items))
			return m, nil
		}
		if m.paletteMode {
			items := m.filteredPaletteActions()
			m.paletteCursor = clampIndex(m.paletteCursor+delta/3, len(items))
			return m, nil
		}
		if m.isPointInSidebar(msg.X) {
			m.moveTreeCursor(delta / 3)
		} else {
			m.moveCursor(delta)
		}
		return m, nil

	case tea.MouseClickMsg:
		if msg.Button != tea.MouseLeft {
			return m, nil
		}
		if m.showHelp {
			return m, nil
		}
		if m.commentsListMode || m.outlineMode || m.grepMode || m.paletteMode {
			return m.handleOverlayClick(msg.Y)
		}
		if m.isPointInSidebar(msg.X) {
			sidebarTop := 3
			if m.scope == snapshot.ScopeBranch && m.summary.Label != "" {
				sidebarTop = 4
			}
			row := msg.Y - sidebarTop + m.fileScroll
			if row >= 0 && row < len(m.treeRows) {
				m.activePane = focusFiles
				m.treeCursor = row
				if cmd := m.activateTreeRow(row); cmd != nil {
					return m, cmd
				}
			}
			return m, nil
		}
		topOffset := 3
		if m.isCompact() {
			topOffset = 2
		}
		row := msg.Y - topOffset + m.diffScroll
		if row >= 0 && row < len(m.rows) {
			m.activePane = focusDiff
			m.cursorRow = row
			m.clampCursor()
		}
		return m, nil

	case tea.KeyPressMsg:
		if m.commentMode {
			return m.handleCommentKey(msg)
		}
		if m.filterMode {
			return m.handleFilterKey(msg)
		}
		if m.searchMode {
			return m.handleSearchKey(msg)
		}
		if m.outlineMode {
			return m.handleOutlineKey(msg)
		}
		if m.grepMode {
			return m.handleGrepKey(msg)
		}
		if m.commentsListMode {
			return m.handleCommentsListKey(msg)
		}
		if m.paletteMode {
			return m.handlePaletteKey(msg)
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
	switch m.scope {
	case snapshot.ScopeLastTurn:
		m.treeRows = buildTurnTreeRows(m.turns, m.turnIdx, m.summary.Files, m.turnExpanded, m.filterQuery)
	case snapshot.ScopeCommit:
		m.treeRows = buildCommitTreeRows(m.commits, m.commitIdx, m.summary.Files, m.commitExpanded, m.filterQuery)
	default:
		m.treeRows = buildTreeRows(m.summary.Files, m.summary.AllFiles, m.showAllFiles, m.dirExpanded, m.filterQuery)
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
		if row.groupIdx == m.turnIdx {
			m.turnExpanded[row.groupIdx] = !row.expanded
			m.rebuildTree()
			return nil
		}
		m.turnIdx = row.groupIdx
		m.turnExpanded[row.groupIdx] = true
		m.loading = true
		return m.reloadCmd(false)
	}

	if row.groupKind == "commit" {
		if row.groupIdx == m.commitIdx {
			m.commitExpanded[row.groupIdx] = !row.expanded
			m.rebuildTree()
			return nil
		}
		m.commitIdx = row.groupIdx
		m.commitExpanded[row.groupIdx] = true
		m.loading = true
		return m.reloadCmd(false)
	}

	if row.isDir {
		m.dirExpanded[row.path] = !row.expanded
		m.rebuildTree()
		return nil
	}
	if row.path != m.selectedPath || row.fileIdx != m.selectedIdx {
		m.selectedIdx = row.fileIdx
		m.selectedPath = row.path
		m.diffScroll = 0
		m.cursorRow = 0
		m.rebuildDiffRows()
		m.jumpToFirstChange()
	}
	return nil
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

func (m *Model) openFileAtLine(relPath string, lineNo int) {
	foundIdx := -1
	for i, f := range m.summary.Files {
		if f.Path == relPath {
			foundIdx = i
			break
		}
	}
	m.selectedIdx = foundIdx
	m.selectedPath = relPath
	m.activePane = focusDiff
	m.rebuildTree()
	m.rebuildDiffRows()
	m.jumpToLineNumber(lineNo)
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

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.showHelp {
		switch key {
		case "?", "esc", "q":
			m.showHelp = false
			m.helpScroll = 0
			return m, nil
		case "j", "down":
			m.scrollHelp(1)
			return m, nil
		case "k", "up":
			m.scrollHelp(-1)
			return m, nil
		case "d", "ctrl+d", "pgdown":
			m.scrollHelp(max(1, m.contentHeight()/2))
			return m, nil
		case "u", "ctrl+u", "pgup":
			m.scrollHelp(-max(1, m.contentHeight()/2))
			return m, nil
		case "g", "home":
			m.helpScroll = 0
			return m, nil
		case "G", "end":
			m.helpScroll = m.maxHelpScroll()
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

	if m.revertConfirmPath != "" && key != "X" {
		m.revertConfirmPath = ""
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
		if m.visualMode {
			m.visualMode = false
			m.statusMsg = ""
			return m, nil
		}
		if m.searchQuery != "" {
			m.searchQuery = ""
			m.searchCursor = 0
			m.searchMatches = nil
			m.statusMsg = ""
			m.rebuildDiffRows()
			return m, nil
		}
		if m.filterQuery != "" {
			m.filterQuery = ""
			m.filterCursor = 0
			m.rebuildTree()
			return m, nil
		}
		m.statusMsg = ""
		return m, nil
	case ":", "ctrl+k":
		m.paletteMode = true
		m.paletteQuery = ""
		m.paletteCursorPos = 0
		m.paletteCursor = 0
		return m, nil
	case "ctrl+f":
		m.searchMode = true
		m.searchCursor = runeLen(m.searchQuery)
		m.activePane = focusDiff
		return m, nil
	case "ctrl+p":
		m.filterMode = true
		m.filterCursor = runeLen(m.filterQuery)
		m.showSidebar = true
		m.activePane = focusFiles
		return m, nil
	case "o":
		if m.selectedPath == "" {
			return m, nil
		}
		lines, isBin, _, err := snapshot.ReadFilePreview(m.repoDir, m.selectedPath)
		if err != nil || isBin {
			m.statusMsg = "No outline available for this file"
			return m, nil
		}
		syms := extractSymbols(m.selectedPath, lines)
		if len(syms) == 0 {
			m.statusMsg = "No functions or types found in " + filepath.Base(m.selectedPath)
			return m, nil
		}
		m.outlineSymbols = syms
		m.outlineQuery = ""
		m.outlineCursorPos = 0
		m.outlineCursor = 0
		m.outlineMode = true
		return m, nil
	case "ctrl+g", "F":
		m.grepMode = true
		m.grepInputFocused = true
		m.grepCursorPos = runeLen(m.grepQuery)
		return m, nil
	case "ctrl+o":
		if len(m.jumpStack) == 0 {
			m.statusMsg = "Jump history empty"
			return m, nil
		}
		prev := m.jumpStack[len(m.jumpStack)-1]
		m.jumpStack = m.jumpStack[:len(m.jumpStack)-1]
		m.openFileAtLine(prev.path, prev.line)
		m.statusMsg = fmt.Sprintf("Jumped back to %s:%d", filepath.Base(prev.path), prev.line)
		return m, nil
	case "v":
		if m.activePane == focusDiff && len(m.rows) > 0 {
			if m.visualMode {
				m.visualMode = false
				m.statusMsg = ""
			} else {
				m.visualMode = true
				m.visualAnchor = m.cursorRow
				m.statusMsg = "VISUAL selection — j/k select · c comment · y path:line · Ctrl+Y code · Esc cancel"
			}
		}
		return m, nil
	case "w":
		m.wrapLines = !m.wrapLines
		m.hScroll = 0
		if m.wrapLines {
			m.statusMsg = "Line wrap: ON"
		} else {
			m.statusMsg = "Line wrap: OFF (use ←/→ to scroll horizontally)"
		}
		m.rebuildDiffRows()
		m.clampCursor()
		return m, nil
	case "0":
		if m.activePane == focusDiff && m.hScroll != 0 {
			m.hScroll = 0
			m.rebuildDiffRows()
		}
		return m, nil
	case "y":
		return m.copyCurrentLocation()
	case "ctrl+y":
		return m.copySelectedCode()
	case "Y":
		return m.copyOpenCommentsMarkdown()
	case "/":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.filterMode = true
			m.filterCursor = runeLen(m.filterQuery)
			return m, nil
		}
		m.searchMode = true
		m.searchCursor = runeLen(m.searchQuery)
		m.activePane = focusDiff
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
	case "b", "ctrl+b":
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
	case "f":
		m.fullContext = !m.fullContext
		if m.fullContext {
			m.statusMsg = "Diff: full file context"
		} else {
			m.statusMsg = "Diff: changed hunks only"
		}
		m.rebuildDiffRows()
		m.jumpToFirstChange()
		return m, nil
	case "s":
		m.splitMode = !m.splitMode
		m.rebuildDiffRows()
		return m, nil
	case "1":
		if m.reviewFile != "" {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		return m.switchScope(snapshot.ScopeUncommitted)
	case "2":
		if m.reviewFile != "" {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		return m.switchScope(snapshot.ScopeLastTurn)
	case "3":
		if m.reviewFile != "" {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		return m.switchScope(snapshot.ScopeCommit)
	case "4":
		if m.reviewFile != "" {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		return m.switchScope(snapshot.ScopeBranch)
	case ",", "<":
		return m.stepHistory(-1)
	case ".", ">":
		return m.stepHistory(1)
	case "r":
		if m.reviewFile != "" {
			m.rebuildDiffRows()
			m.clampCursor()
			m.statusMsg = "Reloaded " + filepath.Base(m.reviewFile)
			return m, nil
		}
		m.loading = true
		m.pendingUpdate = false
		m.statusMsg = "Reloading..."
		return m, m.reloadCmd(false)
	case "[":
		m.moveFileSelection(-1)
		return m, nil
	case "]":
		m.moveFileSelection(1)
		return m, nil
	case "n":
		if m.searchQuery != "" && len(m.searchMatches) > 0 {
			m.jumpSearchMatch(1)
			return m, nil
		}
		m.jumpHunk(1)
		return m, nil
	case "N":
		if m.searchQuery != "" && len(m.searchMatches) > 0 {
			m.jumpSearchMatch(-1)
			return m, nil
		}
		m.jumpHunk(-1)
		return m, nil
	case "m", "C":
		m.commentsListMode = true
		m.commentsOpenOnly = false
		m.commentsCursor = clampIndex(m.commentsCursor, len(m.comments))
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
	case "?":
		m.showHelp = true
		m.helpScroll = 0
		return m, nil
	case "h", "left":
		if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor < len(m.treeRows) {
			row := m.treeRows[m.treeCursor]
			if row.isDir && row.expanded {
				m.dirExpanded[row.path] = false
				m.rebuildTree()
			}
		} else if !m.wrapLines && m.hScroll > 0 {
			m.hScroll = max(0, m.hScroll-8)
			m.rebuildDiffRows()
		}
		return m, nil
	case "l", "right":
		if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor < len(m.treeRows) {
			row := m.treeRows[m.treeCursor]
			if row.isDir && !row.expanded {
				m.dirExpanded[row.path] = true
				m.rebuildTree()
			}
		} else if !m.wrapLines {
			m.hScroll += 8
			m.rebuildDiffRows()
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
	case "enter", "space", " ":
		isSpace := key == "space" || key == " "
		if m.activePane == focusFiles && m.sidebarVisible() {
			if m.treeCursor < len(m.treeRows) {
				wasFile := !m.treeRows[m.treeCursor].isDir
				cmd := m.activateTreeRow(m.treeCursor)
				if wasFile && key == "enter" {
					m.activePane = focusDiff
				}
				return m, cmd
			}
		} else if isSpace {
			return m.toggleCurrentFileReviewed()
		} else if key == "enter" && m.selectedPath != "" && isGeneratedOrLockfile(m.selectedPath) && !m.expandedGenerated[m.selectedPath] && len(m.rows) == 1 && m.rows[0].line == nil {
			m.expandedGenerated[m.selectedPath] = true
			m.rebuildDiffRows()
			m.clampCursor()
		} else if key == "enter" && m.searchQuery != "" && len(m.searchMatches) > 0 {
			m.jumpSearchMatch(1)
		}
		return m, nil
	case "R":
		return m.toggleCurrentFileReviewed()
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
		if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].isComment {
			return m.startEditComment(m.rows[m.cursorRow].commentID)
		}
		return m.openExternalEditor()
	}

	return m, nil
}

func (m Model) reloadCmd(silent bool) tea.Cmd {
	if m.reviewFile != "" {
		return loadReviewFileCmd(m.repoDir, m.reviewFile, m.memoryComments, m.comments)
	}
	commitHash := ""
	if m.scope == snapshot.ScopeCommit && m.commitIdx >= 0 && m.commitIdx < len(m.commits) {
		commitHash = m.commits[m.commitIdx].Hash
	}
	return loadDiffCmd(m.repoDir, m.scope, m.turnIdx, commitHash, silent)
}

func (m Model) switchScope(scope snapshot.Scope) (tea.Model, tea.Cmd) {
	if m.scope == scope {
		return m, nil
	}
	m.scope = scope
	m.loading = true
	m.statusMsg = ""
	if scope == snapshot.ScopeLastTurn && len(m.turns) > 0 {
		m.turnIdx = len(m.turns) - 1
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
		m.turnIdx = next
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
		m.commitIdx = next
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
	m.jumpToFirstChange()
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

func (m Model) maxDiffScroll() int {
	h := m.contentHeight()
	if len(m.rows) <= h {
		return 0
	}
	return len(m.rows) - h
}

func (m Model) isCompact() bool {
	return m.width < 76 || m.height < 22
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

func (m Model) sidebarWidth() int {
	if !m.sidebarVisible() {
		return 0
	}
	if m.width < 110 {
		return 24
	}
	w := m.width / 4
	if w < 26 {
		w = 26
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
