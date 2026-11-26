// Package tui implements the Bubble Tea v2 translucent Diff viewer for Rex terminal.
package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexeditor/internal/comments"
	"github.com/lang/rexeditor/internal/snapshot"
	"github.com/lang/rexeditor/internal/watch"
)

const (
	watchIntervalFocused  = 2 * time.Second
	watchIntervalBlurred  = 10 * time.Second
	watchFallbackInterval = 15 * time.Second
	watchDegradedMinPoll  = 1500 * time.Millisecond
	watchDegradedMaxPoll  = 5 * time.Second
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
	seq         uint64
	hasSeq      bool
	summary     snapshot.DiffSummary
	comments    []comments.Comment
	turns       []snapshot.TurnRecord
	commits     []snapshot.CommitInfo
	headHash    string
	fingerprint string
	err         error
	silent      bool
}

type filePreviewLoadedMsg struct {
	seq     uint64
	key     string
	lines   []string
	isBin   bool
	isTrunc bool
	err     error
}

type outlineLoadedMsg struct {
	seq   uint64
	path  string
	syms  []SymbolItem
	lines []string
	isBin bool
	err   error
}

type watchTickMsg struct{}

type watchEventMsg struct {
	event watch.Event
	ok    bool
}

type fingerprintMsg struct {
	fp string
}

type globalSearchMsg struct {
	seq    uint64
	hasSeq bool
	query  string
	hits   []SearchHit
	err    error
}

type filePreviewCache struct {
	key     string
	lines   []string
	isBin   bool
	isTrunc bool
	err     error
}

type rowRenderSig struct {
	rowsGen         uint64
	width           int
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
	TreeMode       string      // "all" | "changed"
	SourceSession  string      // optional Rex session ID of the pane that invoked rexeditor
	SourceBlock    string      // optional Rex block ID of the pane that invoked rexeditor
	SourceTmuxPane string      // optional tmux pane ID of the invoking pane
	ReviewFile     string      // optional single file path for `rexeditor review <file>` mode
	MemoryComments bool        // keep comments purely in memory (zero disk writes)
	Theme          ThemeConfig // optional diff palette preset & custom colors
	Watch          WatchConfig // real-time filesystem watcher configuration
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
	repoDir            string
	sourceSession      string
	sourceBlock        string
	sourceTmuxPane     string
	reviewFile         string
	commentStore       *comments.Store
	scope              snapshot.Scope
	summary            snapshot.DiffSummary
	comments           []comments.Comment
	turns              []snapshot.TurnRecord
	turnIdx            int // -1 means latest turn
	commits            []snapshot.CommitInfo
	commitIdx          int
	fingerprint        string
	loadErr            error
	loading            bool
	reloading          bool
	reloadQueued       bool
	reloadQueuedSilent bool
	pendingUpdate      bool
	preserveCursor     bool
	cachedHead         string
	cachedCommits      []snapshot.CommitInfo
	loadSeq            uint64
	sending            bool
	fileDigests        map[string]string
	reviewedFiles      map[string]string
	reviewedTotal      int
	commentsByFile     map[string][]comments.Comment
	openCommentsByFile map[string]int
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
	selectedIdx       int // >= 0 when viewing a changed file, -1 when viewing an unchanged file
	selectedPath      string
	dirExpanded       map[string]bool
	turnExpanded      map[int]bool
	commitExpanded    map[int]bool
	expandedGenerated map[string]bool
	treeRows          []treeRow
	treeCursor        int
	fileScroll        int
}

type viewportState struct {
	statusMsg       string
	width           int
	height          int
	focused         bool
	activePane      focusArea
	fullContext     bool
	wrapLines       bool
	splitMode       bool
	hScroll         int
	diffScroll      int
	cursorRow       int
	rows            []renderedRow
	rowsGen         uint64
	previewCache    *filePreviewCache
	rowCache        *viewportRowCache
	themeCfg        ThemeConfig
	theme           Theme
	hl              *syntaxHighlighter
	visualMode      bool
	visualAnchor    int
	splitSelectLeft bool
	mouseDragging   bool
	jumpStack       []jumpPoint
}

type searchState struct {
	searchMode       bool
	searchQuery      string
	searchCursor     int
	searchMatches    []int
	searchMatchIdx   int
	grepMode         bool
	grepSeq          uint64
	grepInputFocused bool
	grepQuery        string
	grepCursorPos    int
	grepHits         []SearchHit
	grepCursor       int
	filterMode       bool
	filterQuery      string
	filterCursor     int
}

type overlayState struct {
	outlineMode       bool
	outlineQuery      string
	outlineCursorPos  int
	outlineSymbols    []SymbolItem
	outlineLines      []string
	outlineCursor     int
	commentsListMode  bool
	commentsOpenOnly  bool
	commentsCursor    int
	commentsSelected  map[string]bool
	paletteMode       bool
	paletteQuery      string
	paletteCursorPos  int
	paletteCursor     int
	showHelp          bool
	helpScroll        int
	quitConfirm       bool
	revertConfirmPath string
}

type commentDraftState struct {
	commentMode         bool
	commentGeneral      bool
	commentEditID       string
	commentKind         comments.Kind
	commentInput        string
	commentCursor       int
	commentTarget       *snapshot.DiffLine
	commentEndLine      int
	commentRangeSnippet string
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
	if !opts.Watch.Configured && opts.Watch == (WatchConfig{}) {
		opts.Watch = DefaultWatchConfig()
	} else {
		opts.Watch = NormalizeWatchConfig(opts.Watch)
	}

	var watcher *watch.Watcher
	if opts.Watch.LiveWatch {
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
	p := tea.NewProgram(m, tea.WithContext(ctx))
	if _, err := p.Run(); err != nil {
		return fmt.Errorf("running tui program: %w", err)
	}
	return nil
}

func newModel(opts Options) Model {
	return newModelWithWatcher(opts, nil)
}

func newModelWithWatcher(opts Options, watcher *watch.Watcher) Model {
	side := opts.TreeSide
	if side != TreeRight {
		side = TreeLeft
	}
	watchCfg := opts.Watch
	if !watchCfg.Configured && watchCfg == (WatchConfig{}) {
		watchCfg = DefaultWatchConfig()
	} else {
		watchCfg = NormalizeWatchConfig(watchCfg)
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
	store := comments.NewStore(opts.RepoDir)
	if opts.MemoryComments {
		store = comments.NewMemoryStore()
	}
	return Model{
		repoState: repoState{
			repoDir:            opts.RepoDir,
			sourceSession:      opts.SourceSession,
			sourceBlock:        opts.SourceBlock,
			sourceTmuxPane:     opts.SourceTmuxPane,
			reviewFile:         opts.ReviewFile,
			commentStore:       store,
			scope:              opts.Scope,
			comments:           []comments.Comment{},
			turns:              []snapshot.TurnRecord{},
			turnIdx:            -1,
			commits:            []snapshot.CommitInfo{},
			cachedCommits:      []snapshot.CommitInfo{},
			commitIdx:          0,
			reviewedFiles:      map[string]string{},
			loading:            true,
			reloadQueuedSilent: true,
			fileDigests:        map[string]string{},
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
			selectedIdx:       -1,
			selectedPath:      selectedPath,
			dirExpanded:       map[string]bool{},
			turnExpanded:      map[int]bool{},
			commitExpanded:    map[int]bool{},
			expandedGenerated: map[string]bool{},
			treeRows:          []treeRow{},
		},
		viewportState: viewportState{
			focused:      true,
			activePane:   focusDiff,
			fullContext:  true,
			wrapLines:    wrapLines,
			splitMode:    false,
			rows:         []renderedRow{},
			previewCache: &filePreviewCache{},
			rowCache:     &viewportRowCache{entries: map[rowCacheKey]string{}},
			themeCfg:     opts.Theme,
			theme:        newThemeWithConfig(true, opts.Theme),
			hl:           newSyntaxHighlighter(),
		},
		overlayState: overlayState{
			commentsSelected: map[string]bool{},
		},
	}
}

// Init queries the Rex terminal background color (OSC 11), loads initial diff, and arms live watch.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tea.RequestBackgroundColor}
	if m.reviewFile != "" {
		cmds = append(cmds, loadReviewFileCmd(m.loadSeq, m.repoDir, m.reviewFile, m.commentStore, false))
		if m.watcher != nil {
			cmds = append(cmds, waitWatchEventCmd(m.watcher.Events()))
		}
		return tea.Batch(cmds...)
	}
	cmds = append(cmds,
		loadDiffCmd(m.loadSeq, m.repoDir, m.scope, m.turnIdx, "", m.commentStore, "", nil, false),
		m.nextTickCmd(),
	)
	if m.watcher != nil {
		cmds = append(cmds, waitWatchEventCmd(m.watcher.Events()))
	}
	return tea.Batch(cmds...)
}

func waitWatchEventCmd(ch <-chan watch.Event) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		return watchEventMsg{event: ev, ok: ok}
	}
}

func (m Model) nextTickCmd() tea.Cmd {
	if m.reviewFile != "" {
		return nil
	}
	var d time.Duration
	switch {
	case m.watcher != nil && !m.watchDegraded:
		d = watchFallbackInterval
	case m.watcher != nil && m.watchDegraded:
		d = m.pollInterval
		if d < watchDegradedMinPoll {
			d = watchDegradedMinPoll
		}
	case m.focused:
		d = watchIntervalFocused
	default:
		d = watchIntervalBlurred
	}
	return tea.Tick(d, func(time.Time) tea.Msg {
		return watchTickMsg{}
	})
}

func loadReviewFileCmd(seq uint64, repoDir, reviewFile string, store *comments.Store, silent bool) tea.Cmd {
	return func() tea.Msg {
		if _, _, _, err := snapshot.ReadFilePreview(repoDir, reviewFile); err != nil {
			return diffLoadedMsg{seq: seq, hasSeq: true, err: err, silent: silent}
		}
		if store == nil {
			store = comments.NewMemoryStore()
		}
		cmts := []comments.Comment{}
		if uErr := store.Update(func(cur []comments.Comment) ([]comments.Comment, bool, error) {
			reconciled, changed := comments.ReconcileStale(repoDir, cur)
			cmts = reconciled
			return reconciled, changed, nil
		}); uErr != nil {
			cmts = []comments.Comment{}
		}

		var cmtSig strings.Builder
		for _, c := range cmts {
			fmt.Fprintf(&cmtSig, "%s:%s:%s:%d:%d:%s\n", c.ID, c.Status, c.Kind, c.StartLine, c.EndLine, c.Body)
		}
		fp := fmt.Sprintf("cmts:%d:%s", len(cmts), cmtSig.String())
		if info, statErr := os.Stat(filepath.Join(repoDir, filepath.FromSlash(reviewFile))); statErr == nil {
			fp = fmt.Sprintf("%d:%d:%d:%s", info.Size(), info.ModTime().UnixNano(), len(cmts), cmtSig.String())
		}

		return diffLoadedMsg{
			seq:    seq,
			hasSeq: true,
			summary: snapshot.DiffSummary{
				Scope:    snapshot.ScopeUncommitted,
				Label:    "review",
				Files:    []snapshot.FileChange{},
				AllFiles: []string{reviewFile},
			},
			comments:    cmts,
			turns:       []snapshot.TurnRecord{},
			commits:     []snapshot.CommitInfo{},
			fingerprint: fp,
			silent:      silent,
		}
	}
}

func checkFingerprintCmd(repoDir string) tea.Cmd {
	return func() tea.Msg {
		return fingerprintMsg{fp: snapshot.ComputeFingerprint(context.Background(), repoDir)}
	}
}

func loadFilePreviewCmd(seq uint64, repoDir, headRef, relPath, key string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		lines, isBin, isTrunc, err := snapshot.ReadCommitFilePreview(ctx, repoDir, headRef, relPath)
		return filePreviewLoadedMsg{
			seq:     seq,
			key:     key,
			lines:   lines,
			isBin:   isBin,
			isTrunc: isTrunc,
			err:     err,
		}
	}
}

func loadOutlineCmd(seq uint64, repoDir, headRef string, useCommit bool, relPath string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			lines []string
			isBin bool
			err   error
		)
		if useCommit {
			lines, isBin, _, err = snapshot.ReadCommitFilePreview(ctx, repoDir, headRef, relPath)
		} else {
			lines, isBin, _, err = snapshot.ReadFilePreview(repoDir, relPath)
		}
		var syms []SymbolItem
		if err == nil && !isBin {
			syms = extractSymbols(relPath, lines)
		}
		return outlineLoadedMsg{
			seq:   seq,
			path:  relPath,
			syms:  syms,
			lines: lines,
			isBin: isBin,
			err:   err,
		}
	}
}

func loadDiffCmd(
	seq uint64,
	repoDir string,
	scope snapshot.Scope,
	turnIdx int,
	commitHash string,
	store *comments.Store,
	cachedHead string,
	cachedCommits []snapshot.CommitInfo,
	silent bool,
) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		hist, _ := snapshot.LoadTurnHistory(repoDir)
		headHash := snapshot.HeadHash(ctx, repoDir)
		commits := cachedCommits
		if headHash == "" || headHash != cachedHead || len(cachedCommits) == 0 {
			commits, _ = snapshot.ListCommits(ctx, repoDir, 30)
		}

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
			return diffLoadedMsg{seq: seq, hasSeq: true, err: err, silent: silent}
		}

		if store == nil {
			store = comments.NewStore(repoDir)
		}
		cmts := []comments.Comment{}
		if uErr := store.Update(func(cur []comments.Comment) ([]comments.Comment, bool, error) {
			reconciled, changed := comments.ReconcileStale(repoDir, cur)
			cmts = reconciled
			return reconciled, changed, nil
		}); uErr != nil {
			cmts = []comments.Comment{}
		}

		return diffLoadedMsg{
			seq:         seq,
			hasSeq:      true,
			summary:     summary,
			comments:    cmts,
			turns:       hist.Turns,
			commits:     commits,
			headHash:    headHash,
			fingerprint: snapshot.ComputeFingerprint(ctx, repoDir),
			silent:      silent,
		}
	}
}

func (m Model) isInteractionBusy() bool {
	return m.commentMode || m.filterMode || m.searchMode || m.outlineMode ||
		m.grepMode || m.paletteMode || m.visualMode || m.mouseDragging
}

func (m *Model) triggerReload(silent bool) tea.Cmd {
	if m.reloading {
		m.reloadQueued = true
		if !silent {
			m.reloadQueuedSilent = false
		}
		return nil
	}
	m.reloading = true
	m.reloadQueued = false
	m.reloadQueuedSilent = true
	return m.reloadCmd(silent)
}

type cursorAnchor struct {
	path       string
	hadChanges bool
	relOffset  int
	hasLine    bool
	lineKind   snapshot.LineKind
	oldLine    int
	newLine    int
}

func (m Model) captureCursorAnchor() cursorAnchor {
	a := cursorAnchor{
		path:       m.selectedPath,
		hadChanges: len(m.summary.Files) > 0,
		relOffset:  max(0, m.cursorRow-m.diffScroll),
	}
	if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].line != nil {
		l := m.rows[m.cursorRow].line
		a.hasLine = true
		a.lineKind = l.Kind
		a.oldLine = l.OldLine
		a.newLine = l.NewLine
	}
	return a
}

func (m *Model) restoreCursorAnchor(a cursorAnchor) {
	if !a.hadChanges && len(m.summary.Files) > 0 && a.path != m.selectedPath {
		m.jumpToFirstChange()
		return
	}
	if m.selectedPath != a.path {
		m.jumpToFirstChange()
		return
	}
	if !a.hasLine || len(m.rows) == 0 {
		m.clampCursor()
		return
	}

	matchedIdx := -1
	for i, r := range m.rows {
		if r.line == nil {
			continue
		}
		if a.newLine > 0 && r.line.NewLine == a.newLine {
			matchedIdx = i
			break
		}
		if a.lineKind == snapshot.LineDel && a.oldLine > 0 && r.line.Kind == snapshot.LineDel && r.line.OldLine == a.oldLine {
			matchedIdx = i
			break
		}
	}
	if matchedIdx >= 0 {
		m.cursorRow = matchedIdx
		m.diffScroll = max(0, matchedIdx-a.relOffset)
		if maxS := m.maxDiffScroll(); m.diffScroll > maxS {
			m.diffScroll = maxS
		}
	}
	m.clampCursor()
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
	if nm.pendingUpdate && !nm.isInteractionBusy() && !nm.loading && (nm.watchCfg.LiveWatch || nm.focused) {
		nm.pendingUpdate = false
		if reloadCmd := nm.triggerReload(true); reloadCmd != nil {
			if cmd != nil {
				cmd = tea.Batch(cmd, reloadCmd)
			} else {
				cmd = reloadCmd
			}
		}
	}
	return nm, cmd
}

func (m Model) updateCore(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.rebuildDiffRows()
		return m, nil

	case tea.BackgroundColorMsg:
		m.theme = newThemeWithConfig(msg.IsDark(), m.themeCfg)
		m.rebuildDiffRows()
		return m, nil

	case tea.FocusMsg:
		m.focused = true
		m.pendingUpdate = false
		m.pollInterval = watchDegradedMinPoll
		if m.reviewFile != "" {
			if m.watcher != nil {
				return m, m.triggerReload(true)
			}
			m.rebuildDiffRows()
			m.clampCursor()
			return m, nil
		}
		// Always refresh immediately on focus/restore from minimized so view is 100% live.
		return m, m.triggerReload(true)

	case tea.BlurMsg:
		m.focused = false
		return m, nil

	case watchEventMsg:
		if !msg.ok {
			return m, nil
		}
		m.pollInterval = watchDegradedMinPoll
		rearm := waitWatchEventCmd(m.watcher.Events())
		if m.isInteractionBusy() {
			m.pendingUpdate = true
			return m, rearm
		}
		reload := m.triggerReload(true)
		if reload == nil {
			return m, rearm
		}
		return m, tea.Batch(rearm, reload)

	case watchTickMsg:
		if m.reviewFile != "" {
			return m, nil
		}
		nextTick := m.nextTickCmd()
		if m.loading || m.reloading || m.isInteractionBusy() {
			return m, nextTick
		}
		return m, tea.Batch(checkFingerprintCmd(m.repoDir), nextTick)

	case globalSearchMsg:
		if (msg.hasSeq && msg.seq != m.grepSeq) || (!msg.hasSeq && msg.query != strings.TrimSpace(m.grepQuery)) {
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

	case filePreviewLoadedMsg:
		if msg.seq != m.loadSeq || msg.key != m.previewCacheKey(m.selectedPath) {
			return m, nil
		}
		if m.previewCache == nil {
			m.previewCache = &filePreviewCache{}
		}
		*m.previewCache = filePreviewCache{
			key:     msg.key,
			lines:   msg.lines,
			isBin:   msg.isBin,
			isTrunc: msg.isTrunc,
			err:     msg.err,
		}
		m.rebuildDiffRows()
		if m.selectedIdx >= 0 {
			m.jumpToFirstChange()
		} else {
			m.clampCursor()
		}
		return m, nil

	case outlineLoadedMsg:
		if msg.seq != m.loadSeq || msg.path != m.selectedPath {
			return m, nil
		}
		if msg.err != nil || msg.isBin {
			m.statusMsg = "No outline available for this file"
			return m, nil
		}
		if m.previewCache != nil {
			*m.previewCache = filePreviewCache{
				key:   m.previewCacheKey(msg.path),
				lines: msg.lines,
				isBin: msg.isBin,
			}
		}
		if len(msg.syms) == 0 {
			m.statusMsg = "No functions or types found in " + filepath.Base(msg.path)
			return m, nil
		}
		m.clearVisualSelection()
		m.outlineSymbols = msg.syms
		m.outlineLines = msg.lines
		m.outlineQuery = ""
		m.outlineCursorPos = 0
		m.outlineCursor = 0
		m.outlineMode = true
		return m, nil

	case fingerprintMsg:
		if msg.fp == "" || msg.fp == m.fingerprint {
			if m.watchDegraded {
				m.pollInterval = min(watchDegradedMaxPoll, m.pollInterval*2)
			}
			return m, nil
		}
		m.pollInterval = watchDegradedMinPoll
		if m.isInteractionBusy() || (!m.watchCfg.LiveWatch && !m.focused) {
			m.pendingUpdate = true
			return m, nil
		}
		return m, m.triggerReload(true)

	case diffLoadedMsg:
		if msg.hasSeq && msg.seq != m.loadSeq {
			return m, nil
		}
		m.loading = false
		m.reloading = false
		if msg.err != nil {
			if !msg.silent {
				m.loadErr = msg.err
			}
			if m.reloadQueued && !m.isInteractionBusy() {
				queuedSilent := m.reloadQueuedSilent
				m.reloadQueued = false
				m.reloadQueuedSilent = true
				return m, m.triggerReload(queuedSilent)
			}
			return m, nil
		}
		m.loadErr = nil
		if msg.headHash != "" {
			m.cachedHead = msg.headHash
			m.cachedCommits = msg.commits
		}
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

		if msg.silent && (m.isInteractionBusy() || (!m.watchCfg.LiveWatch && !m.focused)) {
			if changed {
				m.pendingUpdate = true
			}
			return m, nil
		}

		if msg.silent && !changed {
			if m.reloadQueued && !m.isInteractionBusy() {
				queuedSilent := m.reloadQueuedSilent
				m.reloadQueued = false
				m.reloadQueuedSilent = true
				return m, m.triggerReload(queuedSilent)
			}
			return m, nil
		}

		anchor := m.captureCursorAnchor()
		m.pendingUpdate = false
		m.summary = msg.summary
		m.comments = msg.comments
		if len(m.commentsSelected) > 0 {
			live := make(map[string]bool, len(m.comments))
			for _, c := range m.comments {
				live[c.ID] = true
			}
			for id := range m.commentsSelected {
				if !live[id] {
					delete(m.commentsSelected, id)
				}
			}
		}
		m.turns = msg.turns
		if len(m.turns) == 0 {
			m.turnIdx = -1
		} else if m.turnIdx < 0 || m.turnIdx >= len(m.turns) {
			m.turnIdx = len(m.turns) - 1
		}
		m.commits = msg.commits
		if m.commitIdx >= len(m.commits) {
			m.commitIdx = max(0, len(m.commits)-1)
		}
		if m.previewCache != nil {
			*m.previewCache = filePreviewCache{}
		}
		m.recomputeDerivedCaches()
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
			m.restoreCursorAnchor(anchor)
		}
		previewCmd := m.ensureActiveFilePreviewCmd()
		if m.reloadQueued && !m.isInteractionBusy() {
			queuedSilent := m.reloadQueuedSilent
			m.reloadQueued = false
			m.reloadQueuedSilent = true
			reloadCmd := m.triggerReload(queuedSilent)
			return m, tea.Batch(previewCmd, reloadCmd)
		}
		return m, previewCmd

	case actionDoneMsg:
		m.sending = false
		if msg.err != nil {
			m.statusMsg = "Error: " + msg.err.Error()
		} else {
			m.statusMsg = msg.status
		}
		if msg.reload {
			m.preserveCursor = msg.keepCursor
			m.loading = true
			return m, m.triggerReload(false)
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
		if m.outlineMode {
			items := m.filteredOutlineSymbols()
			m.outlineCursor = clampIndex(m.outlineCursor+delta/3, len(items))
			return m, nil
		}
		if m.grepMode {
			m.grepInputFocused = false
			m.grepCursor = clampIndex(m.grepCursor+delta/3, len(m.grepHits))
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
			m.scrollDiffViewport(delta)
		}
		return m, nil

	case tea.MouseClickMsg:
		if m.commentMode {
			m.mouseDragging = false
			return m, nil
		}
		topOffset := 3
		if m.isCompact() {
			topOffset = 2
		}
		if msg.Button == tea.MouseRight {
			if m.showHelp || m.commentsListMode || m.outlineMode || m.grepMode || m.paletteMode {
				return m, nil
			}
			if !m.isPointInSidebar(msg.X) && msg.Y >= topOffset {
				if !m.visualMode {
					row := msg.Y - topOffset + m.diffScroll
					if row >= 0 && row < len(m.rows) {
						m.activePane = focusDiff
						m.cursorRow = row
						m.splitSelectLeft = m.splitMode && m.isPointInSplitLeft(msg.X)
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
		if m.showHelp {
			m.mouseDragging = false
			return m, nil
		}
		if m.searchMode || m.filterMode {
			m.searchMode = false
			m.filterMode = false
			m.mouseDragging = false
			return m, nil
		}
		if m.commentsListMode || m.outlineMode || m.grepMode || m.paletteMode {
			m.mouseDragging = false
			return m.handleOverlayClick(msg.X, msg.Y)
		}
		if msg.Y == 0 && m.reviewFile == "" {
			if sc, ok := m.scopeTabAtX(msg.X); ok {
				m.clearVisualSelection()
				return m.switchScope(sc)
			}
		}
		if m.isPointInSidebar(msg.X) {
			m.clearVisualSelection()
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
		row := msg.Y - topOffset + m.diffScroll
		if row >= 0 && row < len(m.rows) {
			m.activePane = focusDiff
			m.cursorRow = row
			m.clearVisualSelection()
			m.visualAnchor = row
			if m.splitMode {
				m.splitSelectLeft = m.isPointInSplitLeft(msg.X)
			}
			m.mouseDragging = true
			m.clampCursor()
		}
		return m, nil

	case tea.MouseMotionMsg:
		if !m.mouseDragging || msg.Button != tea.MouseLeft || m.showHelp || m.commentMode || m.searchMode || m.filterMode || m.commentsListMode || m.outlineMode || m.grepMode || m.paletteMode || len(m.rows) == 0 {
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

	case tea.MouseReleaseMsg:
		m.mouseDragging = false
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
	return m.reviewFile == "" && m.scope == snapshot.ScopeUncommitted
}

func (m Model) effectiveShowAllFiles() bool {
	return m.canToggleAllFiles() && m.showAllFiles
}

func (m Model) canReviewMark() bool {
	return m.reviewFile == "" && (m.scope == snapshot.ScopeUncommitted || m.scope == snapshot.ScopeBranch)
}

func (m Model) canComment() bool {
	return m.reviewFile != "" || !m.isReadOnlyScope()
}

func (m Model) canRevert() bool {
	if m.reviewFile != "" {
		return false
	}
	if m.scope == snapshot.ScopeUncommitted {
		return true
	}
	return m.scope == snapshot.ScopeLastTurn && !m.isReadOnlyScope()
}

func (m Model) canOpenEditor() bool {
	return m.reviewFile != "" || !m.isReadOnlyScope()
}

func (m Model) isUnchangedFileSelected() bool {
	return m.reviewFile == "" && m.selectedIdx < 0 && len(m.summary.AllFiles) > 0 && m.selectedPath != ""
}

func (m Model) canToggleSplit() bool {
	return m.reviewFile == "" && !m.isUnchangedFileSelected()
}

func (m Model) canToggleFullContext() bool {
	return m.reviewFile == "" && !m.isUnchangedFileSelected()
}

func (m Model) canUseSidebar() bool {
	return m.reviewFile == ""
}

func (m *Model) clearVisualSelection() {
	m.visualMode = false
	m.mouseDragging = false
	m.splitSelectLeft = false
}

func (m *Model) reconcileSelection() {
	if m.reviewFile != "" {
		m.selectedIdx = -1
		m.selectedPath = m.reviewFile
		return
	}
	showAll := m.effectiveShowAllFiles()
	if m.selectedPath != "" {
		for i, f := range m.summary.Files {
			if f.Path == m.selectedPath || (f.OldPath != "" && f.OldPath == m.selectedPath) {
				m.selectedIdx = i
				m.selectedPath = f.Path
				return
			}
		}
		// Keep unchanged file selected if it still exists in AllFiles.
		if showAll {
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
	if showAll && len(m.summary.AllFiles) > 0 {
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
		m.treeRows = buildTreeRows(m.summary.Files, m.summary.AllFiles, m.effectiveShowAllFiles(), m.dirExpanded, m.filterQuery)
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
		m.clearVisualSelection()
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
		m.clearVisualSelection()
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
		m.clearVisualSelection()
		m.selectedIdx = row.fileIdx
		m.selectedPath = row.path
		m.diffScroll = 0
		m.cursorRow = 0
		m.rebuildDiffRows()
		m.jumpToFirstChange()
		return m.ensureActiveFilePreviewCmd()
	}
	return nil
}

func (m *Model) recomputeDerivedCaches() {
	digests := make(map[string]string, len(m.summary.Files))
	reviewed := 0
	for _, f := range m.summary.Files {
		d := fileChangeDigest(f)
		digests[f.Path] = d
		if len(m.reviewedFiles) > 0 && m.reviewedFiles[f.Path] == d {
			reviewed++
		}
	}
	m.fileDigests = digests
	m.reviewedTotal = reviewed

	byFile := make(map[string][]comments.Comment, len(m.comments))
	openByFile := make(map[string]int, len(m.comments))
	for _, c := range m.comments {
		byFile[c.Path] = append(byFile[c.Path], c)
		if c.Status == comments.StatusOpen {
			openByFile[c.Path]++
		}
	}
	m.commentsByFile = byFile
	m.openCommentsByFile = openByFile
}

func (m Model) needsCommitPreview() bool {
	return m.summary.HeadRef != "" && m.summary.HeadRef != "WORKTREE"
}

func (m Model) previewCacheKey(path string) string {
	if path == "" {
		return ""
	}
	if m.reviewFile != "" {
		return "review|" + path + "|" + m.fingerprint
	}
	return fmt.Sprintf("%s|%s|%s|%s", m.scope, m.summary.HeadRef, path, m.fingerprint)
}

func (m *Model) resolveFilePreview(path string) (lines []string, isBin, isTrunc bool, err error, ready bool) {
	if path == "" {
		return nil, false, false, nil, false
	}
	key := m.previewCacheKey(path)
	if m.previewCache != nil && m.previewCache.key == key {
		return m.previewCache.lines, m.previewCache.isBin, m.previewCache.isTrunc, m.previewCache.err, true
	}
	if m.needsCommitPreview() {
		return nil, false, false, nil, false
	}
	lines, isBin, isTrunc, err = snapshot.ReadFilePreview(m.repoDir, path)
	if m.previewCache != nil {
		*m.previewCache = filePreviewCache{
			key:     key,
			lines:   lines,
			isBin:   isBin,
			isTrunc: isTrunc,
			err:     err,
		}
	}
	return lines, isBin, isTrunc, err, true
}

func (m Model) needsActivePreviewLoad() bool {
	if m.selectedPath == "" || !m.needsCommitPreview() {
		return false
	}
	if m.selectedIdx >= 0 && m.selectedIdx < len(m.summary.Files) {
		file := m.summary.Files[m.selectedIdx]
		return m.fullContext && file.Status != "D" && len(file.Hunks) > 0
	}
	return true
}

func (m Model) ensureActiveFilePreviewCmd() tea.Cmd {
	if !m.needsActivePreviewLoad() {
		return nil
	}
	key := m.previewCacheKey(m.selectedPath)
	if m.previewCache != nil && m.previewCache.key == key {
		return nil
	}
	return loadFilePreviewCmd(m.loadSeq, m.repoDir, m.summary.HeadRef, m.selectedPath, key)
}

func (m *Model) syncTreeCursorToSelected() {
	for i, r := range m.treeRows {
		if !r.isDir && r.path == m.selectedPath && r.fileIdx == m.selectedIdx {
			m.treeCursor = i
			m.ensureTreeVisible()
			return
		}
	}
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

func (m *Model) openFileAtLine(relPath string, lineNo int) tea.Cmd {
	if relPath != m.reviewFile {
		if _, err := snapshot.ValidateRelPath(relPath); err != nil {
			m.statusMsg = "Invalid repository-relative path"
			return nil
		}
	}
	foundIdx := -1
	for i, f := range m.summary.Files {
		if f.Path == relPath {
			foundIdx = i
			break
		}
	}
	m.clearVisualSelection()
	m.selectedIdx = foundIdx
	m.selectedPath = relPath
	m.activePane = focusDiff
	m.syncTreeCursorToSelected()
	m.rebuildDiffRows()
	m.jumpToLineNumber(lineNo)
	return m.ensureActiveFilePreviewCmd()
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
			m.rebuildTree()
			return m, nil
		}
		m.statusMsg = ""
		return m, nil
	case ":":
		m.clearVisualSelection()
		m.paletteMode = true
		m.paletteQuery = ""
		m.paletteCursorPos = 0
		m.paletteCursor = 0
		return m, nil
	case "ctrl+p":
		if !m.canUseSidebar() {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		m.clearVisualSelection()
		m.filterMode = true
		m.filterCursor = runeLen(m.filterQuery)
		m.showSidebar = true
		m.activePane = focusFiles
		return m, nil
	case "o":
		if m.selectedPath == "" {
			return m, nil
		}
		key := m.previewCacheKey(m.selectedPath)
		if m.previewCache != nil && m.previewCache.key == key {
			if m.previewCache.err != nil || m.previewCache.isBin {
				m.statusMsg = "No outline available for this file"
				return m, nil
			}
			syms := extractSymbols(m.selectedPath, m.previewCache.lines)
			if len(syms) == 0 {
				m.statusMsg = "No functions or types found in " + filepath.Base(m.selectedPath)
				return m, nil
			}
			m.clearVisualSelection()
			m.outlineSymbols = syms
			m.outlineLines = m.previewCache.lines
			m.outlineQuery = ""
			m.outlineCursorPos = 0
			m.outlineCursor = 0
			m.outlineMode = true
			return m, nil
		}
		if m.needsCommitPreview() {
			return m, loadOutlineCmd(m.loadSeq, m.repoDir, m.summary.HeadRef, true, m.selectedPath)
		}
		lines, isBin, _, err := snapshot.ReadFilePreview(m.repoDir, m.selectedPath)
		if err != nil || isBin {
			m.statusMsg = "No outline available for this file"
			return m, nil
		}
		if m.previewCache != nil {
			*m.previewCache = filePreviewCache{
				key:   key,
				lines: lines,
				isBin: isBin,
			}
		}
		syms := extractSymbols(m.selectedPath, lines)
		if len(syms) == 0 {
			m.statusMsg = "No functions or types found in " + filepath.Base(m.selectedPath)
			return m, nil
		}
		m.clearVisualSelection()
		m.outlineSymbols = syms
		m.outlineLines = lines
		m.outlineQuery = ""
		m.outlineCursorPos = 0
		m.outlineCursor = 0
		m.outlineMode = true
		return m, nil
	case "ctrl+g":
		if !m.canUseSidebar() {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		m.clearVisualSelection()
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
		cmd := m.openFileAtLine(prev.path, prev.line)
		m.statusMsg = fmt.Sprintf("Jumped back to %s:%d", filepath.Base(prev.path), prev.line)
		return m, cmd
	case "v":
		if m.activePane == focusDiff && len(m.rows) > 0 {
			if m.visualMode {
				m.clearVisualSelection()
				m.statusMsg = ""
			} else {
				m.visualMode = true
				m.visualAnchor = m.cursorRow
				r := m.rows[m.cursorRow]
				m.splitSelectLeft = m.splitMode && r.lazy != nil && r.lazy.kind == lazyRowSplit && r.lazy.rightLine == nil && r.lazy.line != nil
				m.statusMsg = ""
			}
		}
		return m, nil
	case "w":
		if m.splitMode {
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
	case "0":
		if m.activePane == focusDiff && m.hScroll != 0 {
			m.hScroll = 0
		}
		return m, nil
	case "y":
		return m.copySelectedCode()
	case "Y":
		return m.copyCurrentLocation()
	case "/":
		m.clearVisualSelection()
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
				m.clearVisualSelection()
			}
		}
		return m, nil
	case "b":
		if !m.canUseSidebar() {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		m.showSidebar = !m.showSidebar
		if !m.sidebarVisible() {
			m.activePane = focusDiff
		}
		m.rebuildDiffRows()
		return m, nil
	case "B":
		if !m.canUseSidebar() {
			m.statusMsg = "Single-file review mode"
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
	case "a":
		if !m.canToggleAllFiles() {
			return m, nil
		}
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
	case "s":
		if m.visualMode {
			return m.sendSelectedCodeToPane()
		}
		if !m.canToggleSplit() {
			return m, nil
		}
		m.clearVisualSelection()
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
		return m.switchScope(snapshot.ScopeCommit)
	case "3":
		if m.reviewFile != "" {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		return m.switchScope(snapshot.ScopeBranch)
	case "4":
		if m.reviewFile != "" {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		if len(m.turns) == 0 {
			m.statusMsg = "No Per Turn snapshots yet (optional: rexeditor install --agent agy)"
			return m, nil
		}
		return m.switchScope(snapshot.ScopeLastTurn)
	case ",":
		return m.stepHistory(-1)
	case ".":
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
		if !m.canUseSidebar() {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		return m, m.moveFileSelection(-1)
	case "]":
		if !m.canUseSidebar() {
			m.statusMsg = "Single-file review mode"
			return m, nil
		}
		return m, m.moveFileSelection(1)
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
	case "m":
		if !m.canComment() {
			m.statusMsg = "History view is read-only — switch to 1:Changes"
			return m, nil
		}
		m.clearVisualSelection()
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
		m.clearVisualSelection()
		m.showHelp = true
		m.helpScroll = 0
		return m, nil
	case "h", "left":
		if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor < len(m.treeRows) {
			row := m.treeRows[m.treeCursor]
			switch {
			case row.groupKind == "turn" && row.expanded:
				m.turnExpanded[row.groupIdx] = false
				m.rebuildTree()
			case row.groupKind == "commit" && row.expanded:
				m.commitExpanded[row.groupIdx] = false
				m.rebuildTree()
			case row.isDir && row.groupKind == "" && row.expanded:
				m.dirExpanded[row.path] = false
				m.rebuildTree()
			}
		} else if m.splitMode {
			if m.visualMode {
				m.splitSelectLeft = true
			}
		} else if !m.wrapLines && m.hScroll > 0 {
			m.hScroll = max(0, m.hScroll-8)
		}
		return m, nil
	case "l", "right":
		if m.activePane == focusFiles && m.sidebarVisible() && m.treeCursor < len(m.treeRows) {
			row := m.treeRows[m.treeCursor]
			switch {
			case row.groupKind == "turn" && !row.expanded:
				m.turnExpanded[row.groupIdx] = true
				m.rebuildTree()
			case row.groupKind == "commit" && !row.expanded:
				m.commitExpanded[row.groupIdx] = true
				m.rebuildTree()
			case row.isDir && row.groupKind == "" && !row.expanded:
				m.dirExpanded[row.path] = true
				m.rebuildTree()
			}
		} else if m.splitMode {
			if m.visualMode {
				m.splitSelectLeft = false
			}
		} else if !m.wrapLines {
			m.hScroll += 8
		}
		return m, nil
	case "d", "ctrl+d", "pgdown":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.moveTreeCursor(max(1, m.contentHeight()/2))
		} else {
			m.moveCursor(max(1, m.contentHeight()/2))
		}
		return m, nil
	case "u", "ctrl+u", "pgup":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.moveTreeCursor(-max(1, m.contentHeight()/2))
		} else {
			m.moveCursor(-max(1, m.contentHeight()/2))
		}
		return m, nil
	case "g", "home":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.treeCursor = 0
			m.fileScroll = 0
			m.ensureTreeVisible()
		} else {
			m.cursorRow = 0
			m.diffScroll = 0
		}
		return m, nil
	case "G", "end":
		if m.activePane == focusFiles && m.sidebarVisible() {
			m.treeCursor = max(0, len(m.treeRows)-1)
			m.ensureTreeVisible()
		} else {
			m.cursorRow = max(0, len(m.rows)-1)
			m.diffScroll = m.maxDiffScroll()
		}
		return m, nil
	case "enter", "space", " ":
		isSpace := key == "space" || key == " "
		if m.activePane == focusFiles && m.sidebarVisible() {
			if m.treeCursor < len(m.treeRows) {
				tr := m.treeRows[m.treeCursor]
				if isSpace {
					if !tr.isDir && tr.groupKind == "" {
						if tr.fileIdx >= 0 && m.canReviewMark() {
							return m.toggleCurrentFileReviewed()
						}
						return m, nil
					}
					return m, m.activateTreeRow(m.treeCursor)
				}
				wasFile := !tr.isDir && tr.groupKind == ""
				cmd := m.activateTreeRow(m.treeCursor)
				if wasFile {
					m.activePane = focusDiff
				}
				return m, cmd
			}
		} else if isSpace {
			if !m.canReviewMark() {
				return m, nil
			}
			return m.toggleCurrentFileReviewed()
		} else if key == "enter" && m.selectedPath != "" && isGeneratedOrLockfile(m.selectedPath) && !m.expandedGenerated[m.selectedPath] && len(m.rows) == 1 && m.rows[0].line == nil {
			m.expandedGenerated[m.selectedPath] = true
			m.rebuildDiffRows()
			m.clampCursor()
		} else if key == "enter" && m.searchQuery != "" && len(m.searchMatches) > 0 {
			m.jumpSearchMatch(1)
		}
		return m, nil
	case "c":
		if m.activePane == focusFiles && m.sidebarVisible() {
			return m, nil
		}
		if !m.canComment() {
			m.statusMsg = "History view is read-only — switch to 1:Changes"
			return m, nil
		}
		return m.startComment()
	case "t":
		if m.activePane == focusFiles && m.sidebarVisible() {
			return m, nil
		}
		if !m.canComment() {
			m.statusMsg = "History view is read-only — switch to 1:Changes"
			return m, nil
		}
		return m.toggleCurrentCommentStatus()
	case "D":
		if m.activePane == focusFiles && m.sidebarVisible() {
			return m, nil
		}
		if !m.canComment() {
			m.statusMsg = "History view is read-only — switch to 1:Changes"
			return m, nil
		}
		return m.deleteCurrentComment()
	case "x":
		if m.activePane == focusFiles && m.sidebarVisible() {
			return m, nil
		}
		return m.revertCurrentHunk()
	case "X":
		return m.revertCurrentFile()
	case "e":
		if m.cursorRow >= 0 && m.cursorRow < len(m.rows) && m.rows[m.cursorRow].isComment {
			return m.startEditComment(m.rows[m.cursorRow].commentID)
		}
		if !m.canOpenEditor() {
			m.statusMsg = "History view is read-only — switch to 1:Changes to edit"
			return m, nil
		}
		return m.openExternalEditor()
	}

	return m, nil
}

func (m *Model) reloadCmd(silent bool) tea.Cmd {
	m.loadSeq++
	seq := m.loadSeq
	m.reloading = true
	if m.reviewFile != "" {
		return loadReviewFileCmd(seq, m.repoDir, m.reviewFile, m.commentStore, silent)
	}
	commitHash := ""
	if m.scope == snapshot.ScopeCommit && m.commitIdx >= 0 && m.commitIdx < len(m.commits) {
		commitHash = m.commits[m.commitIdx].Hash
	}
	return loadDiffCmd(seq, m.repoDir, m.scope, m.turnIdx, commitHash, m.commentStore, m.cachedHead, m.cachedCommits, silent)
}

func (m Model) switchScope(scope snapshot.Scope) (tea.Model, tea.Cmd) {
	if m.scope == scope {
		return m, nil
	}
	m.clearVisualSelection()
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
		m.clearVisualSelection()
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
		m.clearVisualSelection()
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

func (m *Model) moveFileSelection(delta int) tea.Cmd {
	if len(m.summary.Files) == 0 {
		return nil
	}
	next := m.selectedIdx + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.summary.Files) {
		next = len(m.summary.Files) - 1
	}
	if next == m.selectedIdx {
		return nil
	}
	m.clearVisualSelection()
	m.selectedIdx = next
	m.selectedPath = m.summary.Files[next].Path
	m.diffScroll = 0
	m.cursorRow = 0
	m.syncTreeCursorToSelected()
	m.rebuildDiffRows()
	m.jumpToFirstChange()
	return m.ensureActiveFilePreviewCmd()
}

func (m *Model) scrollDiffViewport(delta int) {
	if len(m.rows) == 0 {
		return
	}
	m.diffScroll += delta
	if m.diffScroll < 0 {
		m.diffScroll = 0
	}
	if maxS := m.maxDiffScroll(); m.diffScroll > maxS {
		m.diffScroll = maxS
	}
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

func (m Model) isPointInSplitLeft(x int) bool {
	diffX := x
	if m.sidebarVisible() && m.treeSide == TreeLeft {
		diffX -= m.sidebarWidth()
	}
	pad := 5
	leftInset := 2
	if m.isCompact() {
		pad = 1
		leftInset = 0
	}
	innerWidth := max(16, m.diffWidth()-pad)
	colW := max(10, (innerWidth-3)/2)
	return diffX-leftInset < colW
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
