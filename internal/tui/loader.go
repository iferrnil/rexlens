package tui

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
	"github.com/lang/rexlens/internal/watch"
)

type diffLoadedMsg struct {
	seq             uint64
	hasSeq          bool
	summary         snapshot.DiffSummary
	comments        []comments.Comment
	turns           []snapshot.TurnRecord
	commits         []snapshot.CommitInfo
	headHash        string
	fingerprint     string
	preview         *filePreviewCache
	reviewedByScope map[snapshot.Scope]map[string]string
	err             error
	silent          bool
}

type filePreviewLoadedMsg struct {
	seq     uint64
	key     string
	lines   []string
	isBin   bool
	isTrunc bool
	err     error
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
	seq       uint64
	hasSeq    bool
	query     string
	hits      []SearchHit
	truncated bool
	err       error
}

type branchRefsLoadedMsg struct {
	refs []string
	err  error
}

type filePreviewCache struct {
	key     string
	lines   []string
	isBin   bool
	isTrunc bool
	err     error
}

type actionDoneMsg struct {
	status      string
	reload      bool
	keepCursor  bool
	fromSend    bool
	keepOverlay bool
	err         error
}

func loadBranchRefsCmd(repoDir string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		refs, err := snapshot.ListBranchRefs(ctx, repoDir)
		return branchRefsLoadedMsg{refs: refs, err: err}
	}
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
	if m.reviewFile != "" || m.isStaticDiffMode() {
		return nil
	}
	var d time.Duration
	switch {
	case m.watcher != nil && !m.watchDegraded:
		d = watchFallbackInterval
	case m.watcher != nil && m.watchDegraded:
		d = max(m.pollInterval, watchDegradedMinPoll)
	case m.focused:
		d = watchIntervalFocused
	default:
		d = watchIntervalBlurred
	}
	return tea.Tick(d, func(time.Time) tea.Msg {
		return watchTickMsg{}
	})
}

func reconcileComments(repoDir string, store *comments.Store) []comments.Comment {
	cmts := []comments.Comment{}
	if err := store.Update(func(cur []comments.Comment) ([]comments.Comment, bool, error) {
		reconciled, changed := comments.ReconcileStale(repoDir, cur)
		cmts = reconciled
		return reconciled, changed, nil
	}); err != nil {
		return []comments.Comment{}
	}
	return cmts
}

func loadReviewFileCmd(seq uint64, repoDir, reviewFile string, store *comments.Store, silent bool) tea.Cmd {
	return func() tea.Msg {
		lines, isBin, isTrunc, err := snapshot.ReadFilePreview(repoDir, reviewFile)
		if err != nil {
			return diffLoadedMsg{seq: seq, hasSeq: true, err: err, silent: silent}
		}
		if store == nil {
			store = comments.NewMemoryStore()
		}
		cmts := reconcileComments(repoDir, store)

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
			preview: &filePreviewCache{
				key:     "review|" + reviewFile + "|" + fp,
				lines:   lines,
				isBin:   isBin,
				isTrunc: isTrunc,
			},
			silent: silent,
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
		var (
			lines   []string
			isBin   bool
			isTrunc bool
			err     error
		)
		switch {
		case headRef == "INDEX":
			lines, isBin, isTrunc, err = snapshot.ReadIndexFilePreview(ctx, repoDir, relPath)
		case headRef != "" && headRef != "WORKTREE":
			lines, isBin, isTrunc, err = snapshot.ReadCommitFilePreview(ctx, repoDir, headRef, relPath)
		default:
			lines, isBin, isTrunc, err = snapshot.ReadFilePreview(repoDir, relPath)
		}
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

func isLargeGeneratedFile(f snapshot.FileChange) bool {
	return snapshot.IsGeneratedOrLockfile(f.Path) && (f.Additions+f.Deletions > 80 || len(f.Hunks) > 5)
}

func canPreviewChangedFile(f snapshot.FileChange, expanded map[string]bool) bool {
	if f.Status == "D" || f.Status == "T" || f.Binary || f.Truncated || f.Kind != snapshot.KindFile {
		return false
	}
	return !isLargeGeneratedFile(f) || expanded[f.Path]
}

func pickWorktreePreloadPath(summary snapshot.DiffSummary, selectedPath string) (string, bool) {
	if summary.HeadRef != "WORKTREE" {
		return "", false
	}
	if selectedPath != "" {
		for _, f := range summary.Files {
			if f.Path == selectedPath || (f.OldPath != "" && f.OldPath == selectedPath) {
				if !canPreviewChangedFile(f, nil) {
					return "", false
				}
				return f.Path, true
			}
		}
		if slices.Contains(summary.AllFiles, selectedPath) {
			return selectedPath, true
		}
	}
	if len(summary.Files) > 0 {
		f := summary.Files[0]
		if !canPreviewChangedFile(f, nil) {
			return "", false
		}
		return f.Path, true
	}
	if summary.Scope == snapshot.ScopeUncommitted && len(summary.AllFiles) > 0 {
		return summary.AllFiles[0], true
	}
	return "", false
}

type diffLoadParams struct {
	seq           uint64
	repoDir       string
	scope         snapshot.Scope
	changesFilter snapshot.ChangesFilter
	branchBase    string
	diffRange     string
	turnIdx       int
	commitHash    string
	selectedPath  string
	store         *comments.Store
	cachedHead    string
	cachedCommits []snapshot.CommitInfo
	loadReviewed  bool
	silent        bool
}

func (m Model) diffLoadParams(seq uint64, commitHash, selectedPath string, silent bool) diffLoadParams {
	return diffLoadParams{
		seq:           seq,
		repoDir:       m.repoDir,
		scope:         m.scope,
		changesFilter: m.changesFilter,
		branchBase:    m.branchBase,
		diffRange:     m.diffRange,
		turnIdx:       m.turnIdx,
		commitHash:    commitHash,
		selectedPath:  selectedPath,
		store:         m.commentStore,
		cachedHead:    m.cachedHead,
		cachedCommits: m.cachedCommits,
		loadReviewed:  m.shouldLoadReviewed(),
		silent:        silent,
	}
}

func loadDiffCmdWithRange(p diffLoadParams) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		hist, _ := snapshot.LoadTurnHistory(p.repoDir)
		headHash := snapshot.HeadHash(ctx, p.repoDir)
		commits := p.cachedCommits
		if headHash == "" || headHash != p.cachedHead || len(p.cachedCommits) == 0 {
			commits = snapshot.ListCommits(ctx, p.repoDir, 30)
		}

		var summary snapshot.DiffSummary
		var err error

		switch p.scope {
		case snapshot.ScopeLastTurn:
			if len(hist.Turns) > 0 {
				pos := p.turnIdx
				if pos < 0 || pos >= len(hist.Turns) {
					pos = len(hist.Turns) - 1
				}
				summary, err = snapshot.ComputeTurnDiff(ctx, p.repoDir, pos)
			} else {
				summary, err = snapshot.ComputeDiff(ctx, p.repoDir, snapshot.ScopeUncommitted)
				summary.Scope = snapshot.ScopeLastTurn
				summary.Label = "No turns yet (showing All Changes)"
			}
		case snapshot.ScopeCommit:
			hash := p.commitHash
			if hash == "" && len(commits) > 0 {
				hash = commits[0].Hash
			}
			summary, err = snapshot.ComputeCommitDiff(ctx, p.repoDir, hash)
		case snapshot.ScopeBranch:
			summary, err = snapshot.ComputeBranchDiff(ctx, p.repoDir, p.branchBase)
		case snapshot.ScopeRange:
			summary, err = snapshot.ComputeRangeDiff(ctx, p.repoDir, p.diffRange)
		case snapshot.ScopeUncommitted:
			summary, err = snapshot.ComputeUncommittedDiff(ctx, p.repoDir, p.changesFilter)
		default:
			summary, err = snapshot.ComputeDiff(ctx, p.repoDir, p.scope)
		}

		if err != nil {
			return diffLoadedMsg{seq: p.seq, hasSeq: true, err: err, silent: p.silent}
		}

		store := p.store
		if store == nil {
			store = comments.NewStore(p.repoDir)
		}
		cmts := reconcileComments(p.repoDir, store)

		fp := snapshot.ComputeFingerprint(ctx, p.repoDir)
		var preview *filePreviewCache
		if preloadPath, ok := pickWorktreePreloadPath(summary, p.selectedPath); ok {
			lines, isBin, isTrunc, pErr := snapshot.ReadFilePreview(p.repoDir, preloadPath)
			preview = &filePreviewCache{
				key:     fmt.Sprintf("%s|%s|%s|%s", summary.Scope, summary.HeadRef, preloadPath, fp),
				lines:   lines,
				isBin:   isBin,
				isTrunc: isTrunc,
				err:     pErr,
			}
		}

		var reviewedByScope map[snapshot.Scope]map[string]string
		if p.loadReviewed {
			reviewedByScope = loadReviewedByScope(ctx, p.repoDir)
		}

		return diffLoadedMsg{
			seq:             p.seq,
			hasSeq:          true,
			summary:         summary,
			comments:        cmts,
			turns:           hist.Turns,
			commits:         commits,
			headHash:        headHash,
			fingerprint:     fp,
			preview:         preview,
			reviewedByScope: reviewedByScope,
			silent:          p.silent,
		}
	}
}

func (m *Model) triggerReload(silent bool) tea.Cmd {
	return m.triggerReloadWithCursor(silent, false)
}

func (m *Model) triggerReloadWithCursor(silent, preserveCursor bool) tea.Cmd {
	if m.reloading || (m.loading && silent) {
		m.reloadQueued = true
		if !silent {
			m.reloadQueuedSilent = false
		}
		if preserveCursor {
			m.reloadQueuedPreserve = true
		}
		return nil
	}
	m.reloading = true
	m.reloadQueued = false
	m.reloadQueuedSilent = true
	m.reloadQueuedPreserve = false
	if preserveCursor {
		m.preserveCursor = true
	}
	return m.reloadCmd(silent)
}

func (m *Model) reloadCmd(silent bool) tea.Cmd {
	m.loadSeq++
	seq := m.loadSeq
	m.reloading = true
	if m.reviewFile != "" {
		return loadReviewFileCmd(seq, m.repoDir, m.reviewFile, m.commentStore, silent)
	}
	commitHash := ""
	if m.scope == snapshot.ScopeCommit {
		if m.selectedCommitHash != "" {
			commitHash = m.selectedCommitHash
		} else if m.commitIdx >= 0 && m.commitIdx < len(m.commits) {
			commitHash = m.commits[m.commitIdx].Hash
		}
	}
	return loadDiffCmdWithRange(m.diffLoadParams(seq, commitHash, m.selectedPath, silent))
}

func (m *Model) flushQueuedReload() tea.Cmd {
	if !m.reloadQueued || m.isInteractionBusy() {
		return nil
	}
	queuedSilent := m.reloadQueuedSilent
	queuedPreserve := m.reloadQueuedPreserve
	m.reloadQueued = false
	m.reloadQueuedSilent = true
	m.reloadQueuedPreserve = false
	return m.triggerReloadWithCursor(queuedSilent, queuedPreserve)
}

func (m Model) shouldLoadReviewed() bool {
	return !m.reviewedLoaded && m.reviewFile == "" && (m.commentStore == nil || !m.commentStore.IsMemory())
}

func (m *Model) ensureScopeReviewedMap(sc snapshot.Scope) map[string]string {
	if m.reviewedByScope == nil {
		m.reviewedByScope = map[snapshot.Scope]map[string]string{}
	}
	mp := m.reviewedByScope[sc]
	if mp == nil {
		mp = map[string]string{}
		m.reviewedByScope[sc] = mp
	}
	return mp
}

func (m *Model) recomputeDerivedCaches() {
	digests := make(map[string]string, len(m.summary.Files))
	risks := make(map[string]snapshot.FileRisk, len(m.summary.Files))
	reviewed := 0
	riskFiles := 0
	for _, f := range m.summary.Files {
		d := fileChangeDigest(f)
		digests[f.Path] = d
		if len(m.reviewedFiles) > 0 && m.reviewedFiles[f.Path] == d {
			reviewed++
		}
		r := snapshot.ClassifyFileRisk(f)
		if r.Level > snapshot.RiskNone {
			risks[f.Path] = r
		}
		if r.IsHighSignal() {
			riskFiles++
		}
	}
	m.fileDigests = digests
	m.fileRisks = risks
	m.reviewedTotal = reviewed
	m.riskFileCount = riskFiles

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

func (m Model) previewCacheKey(path string) string {
	if path == "" {
		return ""
	}
	if m.reviewFile != "" {
		return "review|" + path + "|" + m.fingerprint
	}
	return fmt.Sprintf("%s|%s|%s|%s", m.scope, m.summary.HeadRef, path, m.fingerprint)
}

func (m *Model) resolveFilePreview(path string) (lines []string, isBin, isTrunc, ready bool, err error) {
	if path == "" {
		return nil, false, false, false, nil
	}
	key := m.previewCacheKey(path)
	if m.previewCache != nil && m.previewCache.key == key {
		return m.previewCache.lines, m.previewCache.isBin, m.previewCache.isTrunc, true, m.previewCache.err
	}
	return nil, false, false, false, nil
}

func (m Model) needsActivePreviewLoad() bool {
	if m.selectedPath == "" {
		return false
	}
	if m.selectedIdx >= 0 && m.selectedIdx < len(m.summary.Files) {
		return m.fullContext && canPreviewChangedFile(m.summary.Files[m.selectedIdx], m.expandedGenerated)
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

func (m Model) handleWatchEvent(msg watchEventMsg) (tea.Model, tea.Cmd) {
	if !msg.ok {
		return m, nil
	}
	var rearm tea.Cmd
	if m.watcher != nil {
		m.watchDegraded = m.watcher.Degraded()
		rearm = waitWatchEventCmd(m.watcher.Events())
	}
	m.pollInterval = watchDegradedMinPoll
	if m.isInteractionBusy() {
		m.pendingUpdate = true
		return m, rearm
	}
	return m, tea.Batch(rearm, m.triggerReload(true))
}

func (m Model) handleWatchTick() (tea.Model, tea.Cmd) {
	if m.watcher != nil {
		m.watchDegraded = m.watcher.Degraded()
	}
	if m.reviewFile != "" || m.isStaticDiffMode() {
		return m, nil
	}
	nextTick := m.nextTickCmd()
	if m.loading || m.reloading || m.isInteractionBusy() {
		return m, nextTick
	}
	return m, tea.Batch(checkFingerprintCmd(m.repoDir), nextTick)
}

func (m Model) handleBranchRefsLoaded(msg branchRefsLoadedMsg) (tea.Model, tea.Cmd) {
	m.branchLoading = false
	if msg.err != nil {
		m.statusMsg = "Branch list failed: " + sanitizeSingleLine(msg.err.Error())
		return m, nil
	}
	m.branchRefs = msg.refs
	m.branchCursor = clampIndex(m.branchCursor, len(m.filteredBranchRefs()))
	return m, nil
}

func (m Model) handleGlobalSearch(msg globalSearchMsg) (tea.Model, tea.Cmd) {
	if (msg.hasSeq && msg.seq != m.grepSeq) || (!msg.hasSeq && msg.query != strings.TrimSpace(m.grepQuery)) {
		return m, nil
	}
	m.grepLoading = false
	if msg.err != nil {
		m.grepErr = sanitizeSingleLine(msg.err.Error())
		m.grepTruncated = false
		m.statusMsg = "Search error: " + m.grepErr
		return m, nil
	}
	m.grepErr = ""
	m.grepHits = msg.hits
	m.grepTruncated = msg.truncated
	m.grepCursor = 0
	if len(m.grepHits) > 0 {
		m.grepInputFocused = false
	}
	return m, nil
}

func (m Model) handleFilePreviewLoaded(msg filePreviewLoadedMsg) (tea.Model, tea.Cmd) {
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
	switch {
	case m.pendingJumpLine > 0:
		m.jumpToLineNumber(m.pendingJumpLine)
		m.pendingJumpLine = 0
		m.hasPendingPreviewAnchor = false
	case m.hasPendingPreviewAnchor:
		a := m.pendingPreviewAnchor
		m.hasPendingPreviewAnchor = false
		m.restoreCursorAnchor(a)
	case m.selectedIdx >= 0:
		m.jumpToFirstChange()
	default:
		m.clampCursor()
	}
	return m, nil
}

func (m Model) handleFingerprint(msg fingerprintMsg) (tea.Model, tea.Cmd) {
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
}

func (m Model) handleDiffLoaded(msg diffLoadedMsg) (tea.Model, tea.Cmd) {
	if msg.hasSeq && msg.seq != m.loadSeq {
		return m, nil
	}
	m.loading = false
	m.reloading = false
	if msg.err != nil {
		if !msg.silent {
			m.loadErr = msg.err
		}
		if reloadCmd := m.flushQueuedReload(); reloadCmd != nil {
			return m, reloadCmd
		}
		return m, nil
	}
	m.loadErr = nil
	if msg.headHash != "" {
		m.cachedHead = msg.headHash
		m.cachedCommits = msg.commits
	}
	prevFingerprint := m.fingerprint
	changed := (msg.fingerprint == "" || msg.fingerprint != prevFingerprint) ||
		msg.summary.HeadRef != m.summary.HeadRef ||
		msg.summary.BaseRef != m.summary.BaseRef ||
		len(msg.comments) != len(m.comments) ||
		len(msg.summary.Files) != len(m.summary.Files) ||
		len(msg.turns) != len(m.turns) ||
		len(msg.commits) != len(m.commits)

	if msg.silent && (m.isInteractionBusy() || (!m.watchCfg.LiveWatch && !m.focused)) {
		if changed || m.reloadQueued {
			m.pendingUpdate = true
		}
		return m, nil
	}

	if msg.silent && !changed {
		if m.reloadQueued {
			if m.isInteractionBusy() {
				m.pendingUpdate = true
				return m, nil
			}
			return m, m.flushQueuedReload()
		}
		return m, nil
	}

	if msg.fingerprint != "" {
		m.fingerprint = msg.fingerprint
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
		maps.DeleteFunc(m.commentsSelected, func(id string, _ bool) bool {
			return !live[id]
		})
	}
	m.turns = msg.turns
	switch {
	case len(m.turns) == 0:
		m.turnIdx = -1
		m.selectedTurnNumber = 0
	case m.selectedTurnNumber > 0:
		if foundTurn := slices.IndexFunc(m.turns, func(tr snapshot.TurnRecord) bool {
			return tr.Index == m.selectedTurnNumber
		}); foundTurn >= 0 {
			m.turnIdx = foundTurn
		} else {
			m.turnIdx = len(m.turns) - 1
			m.selectedTurnNumber = 0
		}
	default:
		m.turnIdx = len(m.turns) - 1
	}

	m.commits = msg.commits
	switch {
	case len(m.commits) == 0:
		m.commitIdx = 0
		m.selectedCommitHash = ""
	case m.selectedCommitHash != "":
		if foundCommit := slices.IndexFunc(m.commits, func(c snapshot.CommitInfo) bool {
			return c.Hash == m.selectedCommitHash
		}); foundCommit >= 0 {
			m.commitIdx = foundCommit
		} else {
			m.commitIdx = 0
			m.selectedCommitHash = m.commits[0].Hash
		}
	default:
		m.commitIdx = clampIndex(m.commitIdx, len(m.commits))
		m.selectedCommitHash = m.commits[m.commitIdx].Hash
	}

	if m.previewCache != nil {
		if msg.preview != nil {
			*m.previewCache = *msg.preview
		} else {
			*m.previewCache = filePreviewCache{}
		}
	}
	m.hl.invalidateFileTokens()
	switch {
	case !m.reviewedLoaded && msg.reviewedByScope != nil:
		for sc, files := range msg.reviewedByScope {
			target := m.ensureScopeReviewedMap(sc)
			for p, d := range files {
				if _, exists := target[p]; !exists {
					target[p] = d
				}
			}
		}
		if len(m.reviewedFiles) > 0 {
			maps.Copy(m.ensureScopeReviewedMap(m.scope), m.reviewedFiles)
		}
		m.reviewedFiles = m.ensureScopeReviewedMap(m.scope)
		m.reviewedLoaded = true
	case m.reviewedFiles == nil:
		m.reviewedFiles = m.ensureScopeReviewedMap(m.scope)
	default:
		if m.reviewedByScope == nil {
			m.reviewedByScope = map[snapshot.Scope]map[string]string{}
		}
		m.reviewedByScope[m.scope] = m.reviewedFiles
	}
	m.recomputeDerivedCaches()
	m.reconcileSelection()
	m.rebuildTree()
	if !msg.silent || (m.activePane != focusFiles && m.selectedPath != anchor.path) {
		m.syncTreeCursorToSelected()
	}
	m.rebuildDiffRows()
	if list := m.filteredComments(); m.commentsCursor >= len(list) {
		m.commentsCursor = max(0, len(list)-1)
	}
	if m.pendingJumpPath != "" {
		targetPath, targetLine := m.pendingJumpPath, m.pendingJumpLine
		m.pendingJumpPath = ""
		m.pendingJumpLine = 0
		m.preserveCursor = false
		return m, tea.Batch(m.openFileAtLine(targetPath, targetLine), m.flushQueuedReload())
	}
	preserve := m.preserveCursor
	m.preserveCursor = false
	m.hasPendingPreviewAnchor = false
	if !msg.silent && !preserve {
		m.jumpToFirstChange()
	} else {
		m.restoreCursorAnchor(anchor)
	}
	previewCmd := m.ensureActiveFilePreviewCmd()
	if previewCmd != nil && (msg.silent || preserve) {
		m.pendingPreviewAnchor = anchor
		m.hasPendingPreviewAnchor = true
	}
	return m, tea.Batch(previewCmd, m.flushQueuedReload())
}

func (m Model) handleActionDone(msg actionDoneMsg) (tea.Model, tea.Cmd) {
	if msg.fromSend {
		m.sending = false
		if msg.err == nil && msg.reload && !msg.keepOverlay && m.mode == modeCommentsList {
			m.mode = modeNone
		}
	}
	if msg.err != nil {
		m.statusMsg = "Error: " + msg.err.Error()
	} else {
		m.statusMsg = msg.status
	}
	if msg.reload {
		if (!msg.keepCursor || len(m.rows) == 0) && !m.reloading {
			m.loading = true
		}
		return m, m.triggerReloadWithCursor(false, msg.keepCursor)
	}
	return m, nil
}
