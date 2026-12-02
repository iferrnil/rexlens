// Package tui implements the Bubble Tea v2 translucent Diff viewer for Rex terminal.
package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/fsatomic"
	"github.com/lang/rexlens/internal/snapshot"
	"github.com/lang/rexlens/internal/watch"
)

const (
	watchIntervalFocused  = 2 * time.Second
	watchIntervalBlurred  = 10 * time.Second
	watchFallbackInterval = 15 * time.Second
	watchDegradedMinPoll  = 1500 * time.Millisecond
	watchDegradedMaxPoll  = 5 * time.Second
	bgProbeCooldown       = time.Second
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

type uiMode uint8

const (
	modeNone uiMode = iota
	modeComment
	modeFilter
	modeSearch
	modeGrep
	modeCommentsList
	modePalette
	modeBranchPicker
	modeHelp
)

type rowRenderSig struct {
	rowsGen         uint64
	width           int
	diffW           int
	compact         bool
	hScroll         int
	searchQuery     string
	splitSelectLeft bool
	isDark          bool
	diffTheme       string
}

type rowCacheKey struct {
	rowIdx   int
	selected bool
}

type viewportRowCache struct {
	sig     rowRenderSig
	entries map[rowCacheKey]string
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
	RepoDir              string
	Scope                snapshot.Scope
	ChangesFilter        snapshot.ChangesFilter // optional filter for ScopeUncommitted: all|staged|unstaged
	BranchBase           string                 // optional explicit base ref for ScopeBranch (e.g. "develop", "origin/main")
	DiffRange            string                 // optional git diff range for `rexlens diff <range>`
	StdinSummary         *snapshot.DiffSummary
	TreeSide             TreeSide
	TreeMode             string            // "all" | "changed"
	Icons                string            // "unicode" | "nerd" | "none"
	SourceSession        string            // optional Rex session ID of the pane that invoked rexlens
	SourceBlock          string            // optional Rex block ID of the pane that invoked rexlens
	SourceTmuxPane       string            // optional tmux pane ID of the invoking pane
	ReviewFile           string            // optional single file path for `rexlens review <file>` mode
	MemoryComments       bool              // keep comments purely in memory (zero disk writes)
	ExportCommentsFormat string            // "", "markdown", or "json" — export open comments on clean quit
	ExportCommentsOut    io.Writer         // destination writer for --stdout-comments
	ExportCommentsFile   string            // optional file path for --export-file
	TTYInput             io.Reader         // optional Bubble Tea input override (e.g. /dev/tty when stdin piped)
	TTYOutput            io.Writer         // optional Bubble Tea output override (e.g. /dev/tty when stdout captured)
	Theme                ThemeConfig       // optional diff palette preset & custom colors
	Watch                WatchConfig       // real-time filesystem watcher configuration
	KeyBindings          KeyBindingsConfig // optional per-action TUI keybinding overrides
}

// Model holds the state of the Bubble Tea v2 diff viewer, grouped into cohesive embedded sub-structs.
type Model struct {
	repoState
	watchState
	treeState
	viewportState
	searchState
	overlayState
	commentDraftState
}

type repoState struct {
	repoDir              string
	sourceSession        string
	sourceBlock          string
	sourceTmuxPane       string
	reviewFile           string
	commentStore         *comments.Store
	scope                snapshot.Scope
	changesFilter        snapshot.ChangesFilter
	branchBase           string
	diffRange            string
	exportFormat         string
	aborted              bool
	quitting             bool
	resumeExe            string
	resumeDir            string
	summary              snapshot.DiffSummary
	comments             []comments.Comment
	turns                []snapshot.TurnRecord
	turnIdx              int // -1 means latest turn
	selectedTurnNumber   int // 0 means track latest turn
	commits              []snapshot.CommitInfo
	commitIdx            int
	selectedCommitHash   string
	fingerprint          string
	loadErr              error
	loading              bool
	reloading            bool
	reloadQueued         bool
	reloadQueuedSilent   bool
	reloadQueuedPreserve bool
	pendingUpdate        bool
	preserveCursor       bool
	cachedHead           string
	cachedCommits        []snapshot.CommitInfo
	loadSeq              uint64
	sending              bool
	fileDigests          map[string]string
	fileRisks            map[string]snapshot.FileRisk
	riskFileCount        int
	reviewedFiles        map[string]string
	reviewedByScope      map[snapshot.Scope]map[string]string
	reviewedLoaded       bool
	reviewedTotal        int
	reviewedSaveGate     *reviewedSaveGate
	commentsByFile       map[string][]comments.Comment
	openCommentsByFile   map[string]int
}

type watchState struct {
	watchCfg      WatchConfig
	watcher       *watch.Watcher
	watchDegraded bool
	pollInterval  time.Duration
}

type treeState struct {
	treeSide          TreeSide
	showSidebar       bool
	showAllFiles      bool
	hideReviewed      bool
	treeSortMode      TreeSortMode
	iconMode          string
	selectedIdx       int // >= 0 when viewing a changed file, -1 when viewing an unchanged file
	selectedPath      string
	dirExpanded       map[string]bool
	turnExpanded      map[int]bool
	commitExpanded    map[string]bool
	expandedGenerated map[string]bool
	treeRows          []treeRow
	treeCursor        int
	fileScroll        int
}

type viewportState struct {
	statusMsg               string
	width                   int
	height                  int
	focused                 bool
	activePane              focusArea
	fullContext             bool
	wrapLines               bool
	splitMode               bool
	hScroll                 int
	diffScroll              int
	cursorRow               int
	rows                    []renderedRow
	rowsGen                 uint64
	previewCache            *filePreviewCache
	rowCache                *viewportRowCache
	themeCfg                ThemeConfig
	theme                   Theme
	lastBgProbe             time.Time
	hl                      *syntaxHighlighter
	keymap                  Keymap
	visualMode              bool
	visualAnchor            int
	splitSelectLeft         bool
	mouseDragging           bool
	pendingJumpPath         string
	pendingJumpLine         int
	pendingPreviewAnchor    cursorAnchor
	hasPendingPreviewAnchor bool
	jumpStack               []jumpPoint
}

type searchState struct {
	searchQuery          string
	searchCursor         int
	searchMatches        []int
	searchMatchIdx       int
	searchSavedAnchor    cursorAnchor
	searchHasSavedAnchor bool
	grepSeq              uint64
	grepLoading          bool
	grepTruncated        bool
	grepErr              string
	grepSearchedQuery    string
	grepInputFocused     bool
	grepQuery            string
	grepCursorPos        int
	grepHits             []SearchHit
	grepCursor           int
	filterPersistent     bool
	filterQuery          string
	filterCursor         int
	filterPrevPane       focusArea
	filterPrevSidebar    bool
	filterHasPrevState   bool
}

type overlayState struct {
	mode                    uiMode
	commentsOpenOnly        bool
	commentsCursor          int
	commentsSelected        map[string]bool
	commentsDeleteConfirmID string
	commentsPruneConfirm    bool
	paletteQuery            string
	paletteCursorPos        int
	paletteCursor           int
	branchRefs              []string
	branchLoading           bool
	branchQuery             string
	branchCursorPos         int
	branchCursor            int
	helpScroll              int
	quitConfirm             bool
	revertConfirmPath       string
	revertConfirmHunk       string
	inlineDeleteConfirmID   string
}

type commentDraftState struct {
	commentGeneral      bool
	commentEditID       string
	commentKind         comments.Kind
	commentInput        string
	commentCursor       int
	commentTarget       *snapshot.DiffLine
	commentEndLine      int
	commentRangeSnippet string
}

func normalizeOptions(opts Options) Options {
	switch {
	case opts.StdinSummary != nil:
		opts.Scope = snapshot.ScopeStdin
	case opts.DiffRange != "":
		opts.Scope = snapshot.ScopeRange
	case opts.Scope == "":
		opts.Scope = snapshot.ScopeUncommitted
	}
	if opts.TreeSide != TreeRight {
		opts.TreeSide = TreeLeft
	}
	if !opts.Watch.Configured && opts.Watch == (WatchConfig{}) {
		opts.Watch = DefaultWatchConfig()
	} else {
		opts.Watch = NormalizeWatchConfig(opts.Watch)
	}
	return opts
}

// Run starts the interactive Bubble Tea v2 TUI program.
func Run(ctx context.Context, opts Options) error {
	if opts.RepoDir == "" {
		opts.RepoDir = "."
	}
	if opts.ReviewFile == "" && opts.StdinSummary == nil {
		opts.RepoDir = snapshot.ResolveRepoRoot(ctx, opts.RepoDir)
	}
	opts = normalizeOptions(opts)

	var watcher *watch.Watcher
	if opts.Watch.LiveWatch && opts.StdinSummary == nil && opts.DiffRange == "" {
		debounce := time.Duration(opts.Watch.DebounceMs) * time.Millisecond
		var wCfg watch.Config
		if opts.ReviewFile != "" {
			wCfg = watch.Config{
				SingleFile: filepath.Join(opts.RepoDir, filepath.FromSlash(opts.ReviewFile)),
				Debounce:   debounce,
				MaxWait:    debounce * 3,
			}
		} else {
			wCfg = watch.Config{
				RepoDir:  opts.RepoDir,
				GitDir:   snapshot.GitDir(ctx, opts.RepoDir),
				Debounce: debounce,
				MaxWait:  debounce * 3,
			}
		}
		if w, err := watch.New(ctx, wCfg); err == nil {
			watcher = w
			defer func() { _ = w.Close() }()
		}
	}

	m := newModelWithWatcher(opts, watcher)
	teaOpts := []tea.ProgramOption{tea.WithContext(ctx)}
	if opts.TTYInput != nil {
		teaOpts = append(teaOpts, tea.WithInput(opts.TTYInput))
	}
	if opts.TTYOutput != nil {
		teaOpts = append(teaOpts, tea.WithOutput(opts.TTYOutput))
	}
	p := tea.NewProgram(m, teaOpts...)
	finalModel, err := p.Run()
	if err != nil {
		return fmt.Errorf("running tui program: %w", err)
	}
	if opts.ExportCommentsFormat != "" {
		if fm, ok := finalModel.(Model); ok && !fm.aborted {
			if expErr := exportOpenComments(fm, opts.ExportCommentsFormat, opts.ExportCommentsOut, opts.ExportCommentsFile); expErr != nil {
				return expErr
			}
		}
	}
	return nil
}

func exportOpenComments(m Model, format string, out io.Writer, filePath string) error {
	if out == nil && strings.TrimSpace(filePath) == "" {
		return nil
	}
	var allComments []comments.Comment
	if m.commentStore != nil && !m.commentStore.IsMemory() {
		if loaded, err := m.commentStore.Load(); err == nil {
			allComments = loaded
		}
	}
	if allComments == nil {
		allComments = m.comments
	}

	open := comments.OpenHumanComments(allComments)
	exportedIDs := make(map[string]bool, len(open))
	for _, c := range open {
		exportedIDs[c.ID] = true
	}

	var payload []byte
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		data, err := json.MarshalIndent(open, "", "  ")
		if err != nil {
			return fmt.Errorf("marshaling exported comments: %w", err)
		}
		data = append(data, '\n')
		payload = data
	default:
		if md := comments.FormatSelectedMarkdownWithContext(open, m.agentReviewContextBlock()); md != "" {
			payload = []byte(md)
		}
	}

	if len(payload) > 0 {
		if out != nil {
			if _, err := out.Write(payload); err != nil {
				return fmt.Errorf("writing exported comments to stdout: %w", err)
			}
		}
		if trimmed := strings.TrimSpace(filePath); trimmed != "" {
			if err := fsatomic.WriteFile(fsatomic.WriteRequest{
				Path:    trimmed,
				Content: payload,
			}); err != nil {
				return fmt.Errorf("writing exported comments file %q: %w", trimmed, err)
			}
		}
	}

	if len(exportedIDs) > 0 && m.commentStore != nil && !m.commentStore.IsMemory() {
		now := time.Now().UTC()
		_ = m.commentStore.Update(func(list []comments.Comment) ([]comments.Comment, bool, error) {
			changed := false
			for i := range list {
				if exportedIDs[list[i].ID] && list[i].Status == comments.StatusOpen {
					list[i].Status = comments.StatusSent
					list[i].UpdatedAt = now
					changed = true
				}
			}
			return list, changed, nil
		})
	}
	return nil
}

func newModel(opts Options) Model {
	return newModelWithWatcher(opts, nil)
}

func newModelWithWatcher(opts Options, watcher *watch.Watcher) Model {
	opts = normalizeOptions(opts)
	side := opts.TreeSide
	watchCfg := opts.Watch
	scope := opts.Scope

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
	if scope == snapshot.ScopeStdin || scope == snapshot.ScopeRange {
		showAll = false
	}

	store := comments.NewStore(opts.RepoDir)
	if opts.MemoryComments || scope == snapshot.ScopeStdin || scope == snapshot.ScopeRange {
		store = comments.NewMemoryStore()
	}
	km := NewKeymap(opts.KeyBindings)
	initialStatus := ""
	if warnings := km.Warnings(); len(warnings) > 0 {
		initialStatus = "Keybinding warning: " + warnings[0]
	}
	activeReviewed := map[string]string{}
	resumeExe := "rexlens"
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		resumeExe = exe
	}
	resumeDir := ""
	if strings.TrimSpace(opts.RepoDir) != "" {
		resumeDir = opts.RepoDir
		if abs, err := filepath.Abs(opts.RepoDir); err == nil && strings.TrimSpace(abs) != "" {
			resumeDir = abs
		}
	}
	m := Model{
		repoState: repoState{
			repoDir:            opts.RepoDir,
			sourceSession:      opts.SourceSession,
			sourceBlock:        opts.SourceBlock,
			sourceTmuxPane:     opts.SourceTmuxPane,
			reviewFile:         opts.ReviewFile,
			commentStore:       store,
			scope:              scope,
			changesFilter:      snapshot.NormalizeChangesFilter(opts.ChangesFilter),
			branchBase:         strings.TrimSpace(opts.BranchBase),
			diffRange:          strings.TrimSpace(opts.DiffRange),
			exportFormat:       strings.TrimSpace(opts.ExportCommentsFormat),
			resumeExe:          resumeExe,
			resumeDir:          resumeDir,
			comments:           []comments.Comment{},
			turns:              []snapshot.TurnRecord{},
			turnIdx:            -1,
			commits:            []snapshot.CommitInfo{},
			cachedCommits:      []snapshot.CommitInfo{},
			commitIdx:          0,
			reviewedFiles:      activeReviewed,
			reviewedByScope:    map[snapshot.Scope]map[string]string{scope: activeReviewed},
			reviewedSaveGate:   &reviewedSaveGate{},
			loading:            opts.StdinSummary == nil,
			reloadQueuedSilent: true,
			fileDigests:        map[string]string{},
			fileRisks:          map[string]snapshot.FileRisk{},
			commentsByFile:     map[string][]comments.Comment{},
			openCommentsByFile: map[string]int{},
		},
		watchState: watchState{
			watchCfg:      watchCfg,
			watcher:       watcher,
			watchDegraded: watcher != nil && watcher.Degraded(),
			pollInterval:  watchDegradedMinPoll,
		},
		treeState: treeState{
			treeSide:          side,
			showSidebar:       showSidebar,
			showAllFiles:      showAll,
			iconMode:          NormalizeIconMode(opts.Icons),
			selectedIdx:       -1,
			selectedPath:      selectedPath,
			dirExpanded:       map[string]bool{},
			turnExpanded:      map[int]bool{},
			commitExpanded:    map[string]bool{},
			expandedGenerated: map[string]bool{},
			treeRows:          []treeRow{},
		},
		viewportState: viewportState{
			statusMsg:    initialStatus,
			focused:      true,
			activePane:   focusDiff,
			fullContext:  scope != snapshot.ScopeStdin,
			wrapLines:    wrapLines,
			splitMode:    false,
			rows:         []renderedRow{},
			previewCache: &filePreviewCache{},
			rowCache:     &viewportRowCache{entries: map[rowCacheKey]string{}},
			themeCfg:     opts.Theme,
			theme:        newThemeWithConfig(true, opts.Theme),
			lastBgProbe:  time.Now(),
			hl:           newSyntaxHighlighter(),
			keymap:       km,
		},
		overlayState: overlayState{
			commentsSelected: map[string]bool{},
		},
	}
	if opts.StdinSummary != nil {
		m.summary = *opts.StdinSummary
		m.recomputeDerivedCaches()
		m.reconcileSelection()
		m.rebuildTree()
		m.syncTreeCursorToSelected()
		m.rebuildDiffRows()
		m.jumpToFirstChange()
	}
	return m
}

// Init queries the Rex terminal background color (OSC 11), loads initial diff, and arms live watch.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tea.RequestBackgroundColor}
	if m.scope == snapshot.ScopeStdin {
		return tea.Batch(cmds...)
	}
	if m.reviewFile != "" {
		cmds = append(cmds, loadReviewFileCmd(m.loadSeq, m.repoDir, m.reviewFile, m.commentStore, false))
		if m.watcher != nil {
			cmds = append(cmds, waitWatchEventCmd(m.watcher.Events()))
		}
		return tea.Batch(cmds...)
	}
	cmds = append(cmds,
		loadDiffCmdWithRange(m.diffLoadParams(m.loadSeq, "", "", false)),
		m.nextTickCmd(),
	)
	if m.watcher != nil {
		cmds = append(cmds, waitWatchEventCmd(m.watcher.Events()))
	}
	return tea.Batch(cmds...)
}

func (m *Model) maybeProbeBackgroundCmd() tea.Cmd {
	now := time.Now()
	if !m.lastBgProbe.IsZero() && now.Sub(m.lastBgProbe) < bgProbeCooldown {
		return nil
	}
	m.lastBgProbe = now
	return tea.RequestBackgroundColor
}

func (m Model) inSidebar() bool {
	return m.activePane == focusFiles && m.sidebarVisible()
}

func (m Model) hasModalOpen() bool {
	switch m.mode {
	case modeHelp, modeCommentsList, modeGrep, modePalette, modeBranchPicker:
		return true
	case modeComment:
		return !m.isCompact()
	}
	return false
}

func (m Model) isInteractionBusy() bool {
	switch m.mode {
	case modeComment, modeFilter, modeSearch, modeGrep, modePalette, modeBranchPicker:
		return true
	}
	return m.visualMode || m.mouseDragging
}

func (m *Model) cancelFilterMode() {
	m.mode = modeNone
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
			anchor := m.captureCursorAnchor()
			m.rebuildDiffRows()
			m.restoreCursorAnchor(anchor)
		}
	}
}

func (m *Model) openQuickOpen() {
	if m.isCompact() {
		m.statusMsg = "Quick Open requires a larger terminal"
		return
	}
	m.clearVisualSelection()
	prevVis := m.sidebarVisible()
	m.filterPrevPane = m.activePane
	m.filterPrevSidebar = m.showSidebar
	m.filterHasPrevState = true
	m.mode = modeFilter
	m.filterPersistent = false
	m.filterCursor = utf8.RuneCountInString(m.filterQuery)
	m.showSidebar = true
	m.activePane = focusFiles
	if !prevVis && m.sidebarVisible() {
		anchor := m.captureCursorAnchor()
		m.rebuildDiffRows()
		m.restoreCursorAnchor(anchor)
	}
}

// Update handles keyboard, mouse, resize, focus, live watch, and async review messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	prevPath := m.selectedPath
	nextModel, cmd := m.updateCore(msg)
	nm, ok := nextModel.(Model)
	if !ok {
		return nextModel, cmd
	}
	if nm.watcher != nil && nm.selectedPath != prevPath {
		nm.watcher.FocusFile(nm.selectedPath)
	}
	if (nm.pendingUpdate || nm.reloadQueued) && !nm.isInteractionBusy() && !nm.loading && !nm.reloading && (nm.watchCfg.LiveWatch || nm.focused) {
		nm.pendingUpdate = false
		var reloadCmd tea.Cmd
		if nm.reloadQueued {
			reloadCmd = nm.flushQueuedReload()
		} else {
			reloadCmd = nm.triggerReloadWithCursor(true, false)
		}
		cmd = tea.Batch(cmd, reloadCmd)
	}
	return nm, cmd
}

func (m Model) updateCore(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		anchor := m.captureCursorAnchor()
		m.width = msg.Width
		m.height = msg.Height
		m.rebuildDiffRows()
		if m.visualMode {
			m.clampCursor()
			m.visualAnchor = clampIndex(m.visualAnchor, len(m.rows))
		} else {
			m.restoreCursorAnchor(anchor)
		}
		m.ensureTreeVisible()
		return m, nil

	case tea.BackgroundColorMsg:
		if isDark := msg.IsDark(); isDark != m.theme.IsDark {
			m.theme = newThemeWithConfig(isDark, m.themeCfg)
			m.rebuildDiffRows()
		}
		return m, nil

	case tea.FocusMsg:
		m.focused = true
		m.pendingUpdate = false
		m.pollInterval = watchDegradedMinPoll
		bgCmd := m.maybeProbeBackgroundCmd()
		if m.scope == snapshot.ScopeStdin {
			return m, bgCmd
		}
		if m.reviewFile != "" {
			if m.previewCache != nil {
				*m.previewCache = filePreviewCache{}
			}
			m.hl.invalidateFileTokens()
			m.preserveCursor = true
		}
		// Always refresh immediately on focus/restore from minimized so view is 100% live.
		return m, tea.Batch(m.triggerReload(true), bgCmd)

	case tea.BlurMsg:
		m.focused = false
		return m, nil

	case watchEventMsg:
		return m.handleWatchEvent(msg)

	case watchTickMsg:
		return m.handleWatchTick()

	case branchRefsLoadedMsg:
		return m.handleBranchRefsLoaded(msg)

	case globalSearchMsg:
		return m.handleGlobalSearch(msg)

	case filePreviewLoadedMsg:
		return m.handleFilePreviewLoaded(msg)

	case fingerprintMsg:
		return m.handleFingerprint(msg)

	case diffLoadedMsg:
		return m.handleDiffLoaded(msg)

	case actionDoneMsg:
		return m.handleActionDone(msg)

	case tea.MouseWheelMsg:
		return m.handleMouseWheel(msg)

	case tea.MouseClickMsg:
		return m.handleMouseClick(msg)

	case tea.MouseMotionMsg:
		return m.handleMouseMotion(msg)

	case tea.MouseReleaseMsg:
		m.mouseDragging = false
		return m, nil

	case tea.PasteMsg:
		return m.handlePaste(msg)

	case tea.KeyPressMsg:
		switch m.mode {
		case modeHelp:
			return m.handleHelpKey(msg)
		case modeComment:
			return m.handleCommentKey(msg)
		case modeFilter:
			return m.handleFilterKey(msg)
		case modeSearch:
			return m.handleSearchKey(msg)
		case modeGrep:
			return m.handleGrepKey(msg)
		case modeCommentsList:
			return m.handleCommentsListKey(msg)
		case modePalette:
			return m.handlePaletteKey(msg)
		case modeBranchPicker:
			return m.handleBranchPickerKey(msg)
		default:
			return m.handleKey(msg)
		}
	}

	return m, nil
}

func (m *Model) clearPendingConfirmations() {
	had := m.quitConfirm || m.revertConfirmPath != "" || m.revertConfirmHunk != "" || m.inlineDeleteConfirmID != ""
	m.quitConfirm = false
	m.revertConfirmPath = ""
	m.revertConfirmHunk = ""
	m.inlineDeleteConfirmID = ""
	if had {
		m.statusMsg = ""
	}
}

func (m Model) handleMouseWheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	m.clearPendingConfirmations()
	switch msg.Button {
	case tea.MouseWheelLeft:
		if !m.hasModalOpen() && (!m.wrapLines || m.isSplitActive()) && !m.isPointInSidebar(msg.X) && m.hScroll > 0 {
			m.hScroll = max(0, m.hScroll-4)
		}
		return m, nil
	case tea.MouseWheelRight:
		if !m.hasModalOpen() && (!m.wrapLines || m.isSplitActive()) && !m.isPointInSidebar(msg.X) {
			m.hScroll += 4
		}
		return m, nil
	case tea.MouseWheelUp, tea.MouseWheelDown:
	default:
		return m, nil
	}

	delta := 3
	if msg.Button == tea.MouseWheelUp {
		delta = -3
	}
	switch m.mode {
	case modeComment:
		return m, nil
	case modeHelp:
		m.scrollHelp(delta)
	case modeCommentsList:
		if m.commentsDeleteConfirmID != "" || m.commentsPruneConfirm {
			m.commentsDeleteConfirmID = ""
			m.commentsPruneConfirm = false
			m.statusMsg = ""
		}
		m.commentsCursor = clampIndex(m.commentsCursor+delta/3, len(m.filteredComments()))
	case modeGrep:
		m.grepInputFocused = false
		m.grepCursor = clampIndex(m.grepCursor+delta/3, len(m.grepHits))
	case modePalette:
		m.paletteCursor = clampIndex(m.paletteCursor+delta/3, len(m.filteredPaletteActions()))
	case modeBranchPicker:
		m.branchCursor = clampIndex(m.branchCursor+delta/3, len(m.filteredBranchRefs()))
	default:
		if m.isPointInSidebar(msg.X) {
			m.moveTreeCursor(delta / 3)
		} else {
			m.scrollDiffViewport(delta)
		}
	}
	return m, nil
}

func (m Model) sidebarRowAtY(y, h int) (row int, onBanner bool, ok bool) {
	bannerLines := 0
	if m.sidebarHasBanner(h) {
		bannerLines = 1
	}
	if bannerLines == 1 && y == 3 {
		return -1, true, false
	}
	sidebarTop := 3 + bannerLines
	rowCap := max(1, h-bannerLines)
	if y >= sidebarTop && y < sidebarTop+rowCap {
		row = y - sidebarTop + m.fileScroll
		if row >= 0 && row < len(m.treeRows) {
			return row, false, true
		}
	}
	return -1, false, false
}

func (m Model) handleMouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	m.clearPendingConfirmations()
	if m.mode == modeComment {
		m.mouseDragging = false
		if msg.Button == tea.MouseLeft && !m.isCompact() && (m.commentTarget != nil || m.commentEditID != "" || m.commentGeneral) {
			rect := m.modalBoxRect(modalComment, m.contentHeight())
			if k, ok := m.commentKindAtX(rect, msg.X, msg.Y); ok {
				m.commentKind = k
				return m, nil
			}
			if m.isOutsideModal(rect, msg.X, msg.Y) && strings.TrimSpace(m.commentInput) == "" {
				m.resetCommentComposer()
				m.statusMsg = "Comment cancelled"
				return m, nil
			}
		}
		return m, nil
	}
	topOffset := 3
	if m.isCompact() {
		topOffset = 2
	}
	h := m.contentHeight()
	if msg.Button == tea.MouseRight {
		if m.hasModalOpen() {
			return m, nil
		}
		if !m.isPointInSidebar(msg.X) && msg.Y >= topOffset && msg.Y < topOffset+h {
			if !m.visualMode {
				row := msg.Y - topOffset + m.diffScroll
				if row >= 0 && row < len(m.rows) {
					m.activePane = focusDiff
					m.cursorRow = row
					m.splitSelectLeft = m.isSplitActive() && m.isPointInSplitLeft(msg.X)
					m.clampCursor()
				}
			}
			return m.copySelectedCode()
		}
		return m, nil
	}
	if msg.Button != tea.MouseLeft {
		return m, nil
	}
	exitedSearch := false
	switch m.mode {
	case modeHelp:
		m.mouseDragging = false
		rect := m.modalBoxRect(modalHelp, h)
		if m.isOutsideModal(rect, msg.X, msg.Y) {
			m.mode = modeNone
			m.helpScroll = 0
		}
		return m, nil
	case modeSearch:
		exitedSearch = true
		m.mode = modeNone
		m.searchHasSavedAnchor = false
		m.mouseDragging = false
		m.rebuildDiffRows()
	case modeFilter:
		m.mouseDragging = false
		if m.isPointInSidebar(msg.X) {
			if row, _, ok := m.sidebarRowAtY(msg.Y, h); ok {
				return m, m.commitFilterRow(row)
			}
		}
		m.cancelFilterMode()
		return m, nil
	case modeCommentsList, modeGrep, modePalette, modeBranchPicker:
		m.mouseDragging = false
		return m.handleOverlayClick(msg.X, msg.Y)
	}
	if msg.Y == 0 {
		if m.reviewFile == "" && !m.isStaticDiffMode() {
			if sc, ok := m.scopeTabAtX(msg.X); ok {
				m.clearVisualSelection()
				return m.switchScope(sc)
			}
		}
		if m.headerOpenBadgeAtX(msg.X) {
			return m.dispatchMainAction(actCommentsPanel)
		}
		if m.headerChangesBadgeAtX(msg.X) {
			return m.dispatchMainAction(actCycleChangesFilter)
		}
	}
	if m.isPointInSidebar(msg.X) {
		m.clearVisualSelection()
		row, onBanner, ok := m.sidebarRowAtY(msg.Y, h)
		if onBanner && m.scope == snapshot.ScopeBranch {
			return m.executePaletteAction("select-branch-base")
		}
		if ok {
			m.activePane = focusFiles
			m.treeCursor = row
			if cmd := m.activateTreeRow(row); cmd != nil {
				return m, cmd
			}
		}
		return m, nil
	}
	if msg.Y >= topOffset && msg.Y < topOffset+h {
		row := msg.Y - topOffset + m.diffScroll
		if row >= 0 && row < len(m.rows) {
			m.activePane = focusDiff
			m.cursorRow = row
			m.clearVisualSelection()
			if row == 0 && m.isCollapsedGeneratedNotice() {
				return m, m.expandCollapsedGenerated()
			}
			if m.isSplitActive() {
				m.splitSelectLeft = m.isPointInSplitLeft(msg.X)
			}
			if !exitedSearch {
				m.visualAnchor = row
				m.mouseDragging = true
			}
			m.clampCursor()
		}
	}
	return m, nil
}

func (m Model) handleMouseMotion(msg tea.MouseMotionMsg) (tea.Model, tea.Cmd) {
	if !m.mouseDragging || msg.Button != tea.MouseLeft || m.mode != modeNone || len(m.rows) == 0 {
		return m, nil
	}
	topOffset := 3
	if m.isCompact() {
		topOffset = 2
	}
	h := m.contentHeight()
	var targetRow int
	switch {
	case msg.Y < topOffset:
		targetRow = max(0, m.diffScroll-1)
	case msg.Y >= topOffset+h:
		targetRow = min(len(m.rows)-1, m.diffScroll+h)
	default:
		targetRow = clampIndex(msg.Y-topOffset+m.diffScroll, len(m.rows))
	}
	m.cursorRow = targetRow
	m.clampCursor()
	if m.cursorRow != m.visualAnchor {
		m.visualMode = true
		m.statusMsg = ""
	}
	return m, nil
}

func (m Model) handlePaste(msg tea.PasteMsg) (tea.Model, tea.Cmd) {
	switch m.mode {
	case modeComment:
		if m.isCompact() {
			insertTextAtCursor(&m.commentInput, &m.commentCursor, msg.Content)
		} else {
			insertMultilineTextAtCursor(&m.commentInput, &m.commentCursor, msg.Content)
		}
	case modeFilter:
		if insertTextAtCursor(&m.filterQuery, &m.filterCursor, msg.Content) {
			m.treeCursor = 0
			m.fileScroll = 0
			m.rebuildTree()
		}
	case modeSearch:
		if insertTextAtCursor(&m.searchQuery, &m.searchCursor, msg.Content) {
			m.computeSearchMatches()
			if len(m.searchMatches) > 0 {
				m.previewSearchMatch(0)
			} else {
				m.searchMatchIdx = 0
			}
		}
	case modeGrep:
		if m.grepInputFocused {
			insertTextAtCursor(&m.grepQuery, &m.grepCursorPos, msg.Content)
		}
	case modePalette:
		if insertTextAtCursor(&m.paletteQuery, &m.paletteCursorPos, msg.Content) {
			m.paletteCursor = 0
		}
	case modeBranchPicker:
		if insertTextAtCursor(&m.branchQuery, &m.branchCursorPos, msg.Content) {
			m.branchCursor = 0
		}
	}
	return m, nil
}

func (m Model) isStaticDiffMode() bool {
	return m.scope == snapshot.ScopeRange || m.scope == snapshot.ScopeStdin
}

func (m Model) isReadOnlyScope() bool {
	if m.scope == snapshot.ScopeCommit {
		return true
	}
	if m.scope == snapshot.ScopeLastTurn && len(m.turns) > 0 && m.turnIdx >= 0 && m.turnIdx < len(m.turns)-1 {
		return true
	}
	return false
}

func (m Model) canToggleAllFiles() bool {
	return m.reviewFile == "" && m.scope == snapshot.ScopeUncommitted && m.changesFilter == snapshot.ChangesAll
}

func (m Model) effectiveShowAllFiles() bool {
	return m.canToggleAllFiles() && m.showAllFiles
}

func (m Model) canReviewMark() bool {
	return m.reviewFile == "" && (m.scope == snapshot.ScopeUncommitted || m.scope == snapshot.ScopeBranch || m.isStaticDiffMode())
}

func (m Model) canSortTree() bool {
	return m.canUseSidebar() && (m.scope == snapshot.ScopeUncommitted || m.scope == snapshot.ScopeBranch || m.isStaticDiffMode())
}

func (m Model) canComment() bool {
	return m.reviewFile != "" || !m.isReadOnlyScope()
}

func (m Model) canSendToAgent() bool {
	return m.canComment()
}

func (m Model) canRevert() bool {
	if m.reviewFile != "" || m.isStaticDiffMode() {
		return false
	}
	if m.scope == snapshot.ScopeUncommitted {
		return m.changesFilter == snapshot.ChangesAll
	}
	return m.scope == snapshot.ScopeLastTurn && !m.isReadOnlyScope()
}

func (m Model) canOpenEditor() bool {
	if m.isStaticDiffMode() {
		return false
	}
	return m.reviewFile != "" || !m.isReadOnlyScope()
}

func (m Model) isUnchangedFileSelected() bool {
	return m.reviewFile == "" && m.selectedIdx < 0 && len(m.summary.AllFiles) > 0 && m.selectedPath != ""
}

func (m Model) canToggleSplit() bool {
	return m.reviewFile == "" && !m.isUnchangedFileSelected()
}

func (m Model) canToggleFullContext() bool {
	return m.reviewFile == "" && m.scope != snapshot.ScopeStdin && !m.isUnchangedFileSelected()
}

func (m Model) canUseSidebar() bool {
	return m.reviewFile == ""
}

func (m Model) quitCmd(aborted bool) (tea.Model, tea.Cmd) {
	m.quitting = true
	if aborted {
		m.aborted = true
	}
	return m, tea.Quit
}

func (m Model) handleHelpKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	switch {
	case key == "ctrl+c":
		return m.quitCmd(true)
	case key == "esc" || m.keymap.Matches(actHelp, key) || m.keymap.Matches(actQuit, key):
		m.mode = modeNone
		m.helpScroll = 0
	case key == "down" || m.keymap.Matches(actDown, key):
		m.scrollHelp(1)
	case key == "up" || m.keymap.Matches(actUp, key):
		m.scrollHelp(-1)
	case key == "pgdown" || m.keymap.Matches(actHalfPageDown, key):
		m.scrollHelp(max(1, m.helpVisibleHeight()/2))
	case key == "pgup" || m.keymap.Matches(actHalfPageUp, key):
		m.scrollHelp(-max(1, m.helpVisibleHeight()/2))
	case key == "home" || m.keymap.Matches(actTop, key):
		m.helpScroll = 0
	case key == "end" || m.keymap.Matches(actBottom, key):
		m.helpScroll = m.maxHelpScroll()
	}
	return m, nil
}

func (m Model) isCollapsedGeneratedNotice() bool {
	if m.selectedIdx < 0 || m.selectedIdx >= len(m.summary.Files) {
		return false
	}
	f := m.summary.Files[m.selectedIdx]
	return !f.Binary && !f.Truncated && isLargeGeneratedFile(f) && !m.expandedGenerated[f.Path] && len(m.rows) == 1 && m.rows[0].line == nil
}

func (m *Model) expandCollapsedGenerated() tea.Cmd {
	m.expandedGenerated[m.selectedPath] = true
	m.mouseDragging = false
	m.rebuildDiffRows()
	m.clampCursor()
	return m.ensureActiveFilePreviewCmd()
}

func (m *Model) clearActionConfirm(field *string, act KeyAction, key string) bool {
	if *field == "" || m.keymap.Matches(act, key) {
		return false
	}
	*field = ""
	m.statusMsg = ""
	return key == "esc"
}

func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.quitConfirm {
		if key == "ctrl+c" {
			return m.quitCmd(true)
		}
		if m.keymap.Matches(actQuit, key) {
			return m.quitCmd(false)
		}
		m.quitConfirm = false
		m.statusMsg = ""
		if key == "esc" {
			return m, nil
		}
	}

	if m.clearActionConfirm(&m.revertConfirmPath, actRevertFile, key) ||
		m.clearActionConfirm(&m.revertConfirmHunk, actRevertHunk, key) ||
		m.clearActionConfirm(&m.inlineDeleteConfirmID, actDeleteComment, key) {
		return m, nil
	}

	switch key {
	case "ctrl+c":
		return m.quitCmd(true)
	case "esc":
		if m.visualMode {
			m.clearVisualSelection()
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
			m.filterPersistent = false
			m.rebuildTree()
			m.syncTreeCursorToSelected()
			return m, nil
		}
		if m.activePane == focusFiles {
			m.activePane = focusDiff
			m.statusMsg = ""
			return m, nil
		}
		m.statusMsg = ""
		return m, nil
	case "enter":
		if m.inSidebar() {
			if m.treeCursor < len(m.treeRows) {
				tr := m.treeRows[m.treeCursor]
				wasFile := !tr.isDir && tr.groupKind == ""
				cmd := m.activateTreeRow(m.treeCursor)
				if wasFile {
					m.activePane = focusDiff
				}
				return m, cmd
			}
			return m, nil
		}
		if m.isCollapsedGeneratedNotice() {
			return m, m.expandCollapsedGenerated()
		} else if m.searchQuery != "" && len(m.searchMatches) > 0 {
			m.jumpSearchMatch(1)
		}
		return m, nil
	}

	if act, ok := m.keymap.ResolveMain(key, m.visualMode); ok {
		return m.dispatchMainAction(act)
	}
	return m, nil
}

func (m *Model) requireRepoReady() bool {
	if m.loadErr != nil {
		m.statusMsg = fmt.Sprintf("Repository unavailable — press %s to reload or %s to quit", m.keymap.Primary(actReload), m.keymap.Primary(actQuit))
		return false
	}
	return true
}

func (m *Model) requireMultiFile() bool {
	if !m.canUseSidebar() {
		m.statusMsg = "Single-file review mode"
		return false
	}
	return true
}

func (m *Model) requireCommentable() bool {
	if !m.canComment() {
		m.statusMsg = fmt.Sprintf("History view is read-only — switch to %s:Changes", m.keymap.Primary(actScopeChanges))
		return false
	}
	return true
}

func (m *Model) moveActiveCursor(delta int) {
	if m.inSidebar() {
		m.moveTreeCursor(delta)
	} else {
		m.moveCursor(delta)
	}
}

func (m Model) dispatchMainAction(act KeyAction) (tea.Model, tea.Cmd) {
	switch act {
	case actQuit:
		if m.exportFormat != "" {
			return m.quitCmd(false)
		}
		if openCnt := m.openHumanCommentCount(); openCnt > 0 {
			m.quitConfirm = true
			m.statusMsg = fmt.Sprintf("%d open comment(s) pending — press %s again to quit, Esc to stay", openCnt, m.keymap.Primary(actQuit))
			return m, nil
		}
		return m.quitCmd(false)
	case actCommandPalette:
		m.clearVisualSelection()
		m.mode = modePalette
		m.paletteQuery = ""
		m.paletteCursorPos = 0
		m.paletteCursor = 0
		return m, nil
	case actQuickOpen:
		if !m.requireRepoReady() || !m.requireMultiFile() {
			return m, nil
		}
		m.openQuickOpen()
		return m, nil
	case actRepoSearch:
		if !m.requireRepoReady() || !m.requireMultiFile() {
			return m, nil
		}
		m.clearVisualSelection()
		m.mode = modeGrep
		m.grepInputFocused = true
		m.grepCursorPos = utf8.RuneCountInString(m.grepQuery)
		return m, nil
	case actJumpBack:
		if len(m.jumpStack) == 0 {
			m.statusMsg = "Jump history empty"
			return m, nil
		}
		prev := m.jumpStack[len(m.jumpStack)-1]
		m.jumpStack = m.jumpStack[:len(m.jumpStack)-1]
		if !m.canOpenJumpTarget(prev.path) {
			m.statusMsg = fmt.Sprintf("Cannot jump back: %s is unavailable in current view", filepath.Base(prev.path))
			return m, nil
		}
		cmd := m.openFileAtLine(prev.path, prev.line)
		m.statusMsg = fmt.Sprintf("Jumped back to %s:%d", filepath.Base(prev.path), prev.line)
		return m, cmd
	case actVisualSelect:
		if m.inSidebar() {
			m.warnFocusDiff("select lines")
			return m, nil
		}
		if len(m.rows) > 0 {
			if m.visualMode {
				m.clearVisualSelection()
				m.statusMsg = ""
			} else {
				m.clampCursor()
				m.visualMode = true
				m.visualAnchor = m.cursorRow
				r := m.rows[m.cursorRow]
				m.splitSelectLeft = m.isSplitActive() && r.lazy != nil && r.lazy.kind == lazyRowSplit && r.lazy.rightLine == nil && r.lazy.line != nil
				m.statusMsg = ""
			}
		}
		return m, nil
	case actVisualSend:
		if !m.canSendToAgent() {
			m.statusMsg = "Read-only snapshot — press y to copy code instead"
			return m, nil
		}
		return m.sendSelectedCodeToPane()
	case actToggleWrap:
		if m.isSplitActive() {
			m.statusMsg = "Line wrap is unavailable in split view"
			return m, nil
		}
		m.clearVisualSelection()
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
	case actResetHScroll:
		if m.activePane == focusDiff && m.hScroll != 0 {
			m.hScroll = 0
		}
		return m, nil
	case actCopyCode:
		if m.inSidebar() {
			m.statusMsg = fmt.Sprintf("Switch to diff pane (%s/Enter) to copy code (%s copies path)", m.keymap.Primary(actSwitchPane), m.keymap.Primary(actCopyLocation))
			return m, nil
		}
		return m.copySelectedCode()
	case actCopyLocation:
		return m.copyCurrentLocation()
	case actSearch:
		m.clearVisualSelection()
		if m.inSidebar() {
			m.mode = modeFilter
			m.filterPersistent = true
			m.filterCursor = utf8.RuneCountInString(m.filterQuery)
			return m, nil
		}
		m.openDiffSearch()
		return m, nil
	case actSwitchPane:
		if m.sidebarVisible() {
			if m.activePane == focusFiles {
				m.activePane = focusDiff
			} else {
				m.activePane = focusFiles
				m.clearVisualSelection()
			}
		}
		return m, nil
	case actToggleSidebar:
		if !m.requireMultiFile() {
			return m, nil
		}
		if m.isCompact() {
			m.statusMsg = "Window too narrow to show sidebar"
			return m, nil
		}
		anchor := m.captureCursorAnchor()
		m.showSidebar = !m.showSidebar
		if !m.sidebarVisible() {
			m.activePane = focusDiff
			m.statusMsg = fmt.Sprintf("Sidebar hidden (press %s to restore)", m.keymap.Label(actToggleSidebar))
		} else {
			m.statusMsg = "Sidebar shown"
		}
		m.rebuildDiffRows()
		if m.visualMode {
			m.clampCursor()
			m.visualAnchor = clampIndex(m.visualAnchor, len(m.rows))
		} else {
			m.restoreCursorAnchor(anchor)
		}
		return m, nil
	case actFlipSidebar:
		if !m.requireMultiFile() {
			return m, nil
		}
		if m.treeSide == TreeLeft {
			m.treeSide = TreeRight
			m.statusMsg = "File tree moved to right"
		} else {
			m.treeSide = TreeLeft
			m.statusMsg = "File tree moved to left"
		}
		return m, nil
	case actToggleAllFiles:
		if !m.canToggleAllFiles() {
			return m, nil
		}
		prevPath := m.selectedPath
		m.showAllFiles = !m.showAllFiles
		if m.showAllFiles {
			m.statusMsg = "Tree: full repository (changed files marked)"
		} else {
			m.statusMsg = "Tree: changed files only"
		}
		m.reconcileSelection()
		m.rebuildTree()
		m.syncTreeCursorToSelected()
		m.rebuildDiffRows()
		if m.selectedPath != prevPath {
			m.clearVisualSelection()
			m.hScroll = 0
			m.diffScroll = 0
			m.cursorRow = 0
			m.jumpToFirstChange()
		} else {
			m.clampCursor()
		}
		return m, m.ensureActiveFilePreviewCmd()
	case actToggleHideReviewed:
		if !m.canReviewMark() {
			return m, nil
		}
		m.hideReviewed = !m.hideReviewed
		if m.hideReviewed {
			m.statusMsg = "Tree: hiding reviewed ✓ files"
		} else {
			m.statusMsg = "Tree: showing all changed files"
		}
		m.rebuildTree()
		if m.hideReviewed && m.selectedPath != "" && m.isFileReviewed(m.selectedPath) {
			for i, f := range m.summary.Files {
				if !m.isFileReviewed(f.Path) {
					cmd := m.selectChangedFile(i, f.Path)
					m.syncTreeCursorToSelected()
					return m, cmd
				}
			}
		} else {
			m.syncTreeCursorToSelected()
		}
		return m, nil
	case actCycleTreeSort:
		if !m.canSortTree() {
			return m, nil
		}
		m.treeSortMode = m.treeSortMode.Next()
		m.statusMsg = fmt.Sprintf("File tree sort: %s", m.treeSortMode.Label())
		m.rebuildTree()
		m.syncTreeCursorToSelected()
		return m, nil
	case actToggleFullContext:
		if !m.canToggleFullContext() {
			return m, nil
		}
		m.clearVisualSelection()
		m.fullContext = !m.fullContext
		if m.fullContext {
			m.statusMsg = "Diff: full file context"
		} else {
			m.statusMsg = "Diff: changed hunks only"
		}
		m.rebuildDiffRows()
		m.jumpToFirstChange()
		return m, m.ensureActiveFilePreviewCmd()
	case actToggleSplit:
		if !m.canToggleSplit() {
			return m, nil
		}
		anchor := m.captureCursorAnchor()
		m.clearVisualSelection()
		m.hScroll = 0
		m.splitMode = !m.splitMode
		if m.splitMode && m.diffInnerWidth() < 84 {
			m.statusMsg = "Split view requires >= 84 diff cols (showing unified)"
		} else {
			m.statusMsg = ""
		}
		m.rebuildDiffRows()
		m.restoreCursorAnchor(anchor)
		return m, nil
	case actScopeChanges, actScopeCommits, actScopeBranch, actScopeTurns:
		if !m.requireMultiFile() {
			return m, nil
		}
		if m.isStaticDiffMode() {
			m.statusMsg = "Scope locked in diff/stdin mode"
			return m, nil
		}
		switch act {
		case actScopeCommits:
			return m.switchScope(snapshot.ScopeCommit)
		case actScopeBranch:
			return m.switchScope(snapshot.ScopeBranch)
		case actScopeTurns:
			if len(m.turns) == 0 {
				m.statusMsg = "No Per Turn snapshots yet (optional: rexlens install --agent agy)"
				return m, nil
			}
			return m.switchScope(snapshot.ScopeLastTurn)
		default:
			return m.switchScope(snapshot.ScopeUncommitted)
		}
	case actCycleChangesFilter:
		if !m.requireMultiFile() {
			return m, nil
		}
		if m.isStaticDiffMode() {
			m.statusMsg = "Scope locked in diff/stdin mode"
			return m, nil
		}
		if m.scope != snapshot.ScopeUncommitted {
			m.statusMsg = fmt.Sprintf("Staged/unstaged filter applies to %s:Changes", m.keymap.Primary(actScopeChanges))
			return m, nil
		}
		return m.setChangesFilter(snapshot.NextChangesFilter(m.changesFilter))
	case actPrevHistory, actNextHistory:
		delta := 1
		if act == actPrevHistory {
			delta = -1
		}
		return m.stepHistory(delta)
	case actReload:
		if m.scope == snapshot.ScopeStdin {
			m.statusMsg = "Stdin diff is static"
			return m, nil
		}
		if m.reviewFile != "" {
			if m.previewCache != nil {
				*m.previewCache = filePreviewCache{}
			}
			m.hl.invalidateFileTokens()
		}
		m.preserveCursor = m.reviewFile != ""
		m.loading = true
		m.pendingUpdate = false
		m.statusMsg = "Reloading..."
		return m, m.reloadCmd(false)
	case actPrevFile, actNextFile:
		if !m.requireMultiFile() {
			return m, nil
		}
		delta := 1
		if act == actPrevFile {
			delta = -1
		}
		return m, m.moveFileSelection(delta)
	case actNextMatch, actPrevMatch:
		m.activePane = focusDiff
		delta := 1
		if act == actPrevMatch {
			delta = -1
		}
		if m.searchQuery != "" && len(m.searchMatches) > 0 {
			m.jumpSearchMatch(delta)
			return m, nil
		}
		m.jumpHunk(delta)
		return m, nil
	case actNextChange, actPrevChange:
		m.activePane = focusDiff
		delta := 1
		if act == actPrevChange {
			delta = -1
		}
		m.jumpHunk(delta)
		return m, nil
	case actCommentsPanel:
		if !m.requireRepoReady() || !m.requireCommentable() {
			return m, nil
		}
		m.clearVisualSelection()
		m.commentsDeleteConfirmID = ""
		m.commentsPruneConfirm = false
		m.mode = modeCommentsList
		m.commentsOpenOnly = false
		m.commentsCursor = m.defaultCommentsCursor(m.filteredComments())
		return m, nil
	case actDown:
		m.moveActiveCursor(1)
		return m, nil
	case actUp:
		m.moveActiveCursor(-1)
		return m, nil
	case actHelp:
		m.clearVisualSelection()
		m.mode = modeHelp
		m.helpScroll = 0
		return m, nil
	case actLeft, actRight:
		return m.handleTreeExpandKey(act)
	case actHalfPageDown:
		m.moveActiveCursor(max(1, m.contentHeight()/2))
		return m, nil
	case actHalfPageUp:
		m.moveActiveCursor(-max(1, m.contentHeight()/2))
		return m, nil
	case actTop:
		if m.inSidebar() {
			m.treeCursor = 0
			m.fileScroll = 0
			m.ensureTreeVisible()
		} else {
			m.cursorRow = 0
			m.diffScroll = 0
		}
		return m, nil
	case actBottom:
		if m.inSidebar() {
			m.treeCursor = max(0, len(m.treeRows)-1)
			m.ensureTreeVisible()
		} else {
			m.cursorRow = max(0, len(m.rows)-1)
			m.diffScroll = m.maxDiffScroll()
		}
		return m, nil
	case actToggleReviewed:
		if m.inSidebar() {
			if m.treeCursor < len(m.treeRows) {
				tr := m.treeRows[m.treeCursor]
				if !tr.isDir && tr.groupKind == "" {
					if tr.fileIdx >= 0 && m.canReviewMark() {
						return m.toggleCurrentFileReviewed()
					}
					return m, nil
				}
				return m, m.activateTreeRow(m.treeCursor)
			}
			return m, nil
		}
		if !m.canReviewMark() {
			return m, nil
		}
		return m.toggleCurrentFileReviewed()
	case actAddComment:
		if m.inSidebar() {
			m.warnFocusDiff("add a comment")
			return m, nil
		}
		if !m.requireCommentable() {
			return m, nil
		}
		return m.startComment()
	case actToggleCommentStatus:
		if m.inSidebar() {
			m.warnFocusDiff("toggle comment status")
			return m, nil
		}
		if !m.requireCommentable() {
			return m, nil
		}
		return m.toggleCurrentCommentStatus()
	case actDeleteComment:
		if m.inSidebar() {
			m.warnFocusDiff("delete a comment")
			return m, nil
		}
		if !m.requireCommentable() {
			return m, nil
		}
		return m.deleteCurrentComment()
	case actRevertHunk:
		if m.inSidebar() {
			m.warnFocusDiff("revert a hunk")
			return m, nil
		}
		return m.revertCurrentHunk()
	case actRevertFile:
		return m.revertCurrentFile()
	case actEdit:
		if m.inSidebar() {
			if m.treeCursor < 0 || m.treeCursor >= len(m.treeRows) {
				return m, nil
			}
			tr := m.treeRows[m.treeCursor]
			if tr.isDir || tr.groupKind != "" {
				m.statusMsg = "Select a file to open in $EDITOR"
				return m, nil
			}
			if !m.canOpenEditor() {
				m.statusMsg = m.editBlockedMessage()
				return m, nil
			}
			if tr.path != m.selectedPath {
				_ = m.activateTreeRow(m.treeCursor)
			}
			m.activePane = focusDiff
			return m.openExternalEditor()
		}
		if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].isComment {
			return m.startEditComment(m.rows[m.cursorRow].commentID)
		}
		if !m.canOpenEditor() {
			m.statusMsg = m.editBlockedMessage()
			return m, nil
		}
		return m.openExternalEditor()
	}

	return m, nil
}

func (m Model) editBlockedMessage() string {
	if m.isStaticDiffMode() {
		return "Static diff/stdin view is read-only"
	}
	return fmt.Sprintf("History view is read-only — switch to %s:Changes to edit", m.keymap.Primary(actScopeChanges))
}

func (m *Model) warnFocusDiff(actionDesc string) {
	m.statusMsg = fmt.Sprintf("Switch to diff pane (%s/Enter) to %s", m.keymap.Primary(actSwitchPane), actionDesc)
}
