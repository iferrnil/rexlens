package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	hasReviewed     bool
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
		lines, isBin, isTrunc, err := snapshot.ReadFilePreview(repoDir, reviewFile)
		if err != nil {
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
		if headRef != "" && headRef != "WORKTREE" {
			lines, isBin, isTrunc, err = snapshot.ReadCommitFilePreview(ctx, repoDir, headRef, relPath)
		} else {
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

func pickWorktreePreloadPath(summary snapshot.DiffSummary, selectedPath string) (string, bool) {
	if summary.HeadRef != "WORKTREE" {
		return "", false
	}
	if selectedPath != "" {
		for _, f := range summary.Files {
			if f.Path == selectedPath || (f.OldPath != "" && f.OldPath == selectedPath) {
				if f.Status == "D" || f.Status == "T" || f.Binary || f.Truncated || f.Kind != snapshot.KindFile {
					return "", false
				}
				if snapshot.IsGeneratedOrLockfile(f.Path) && (f.Additions+f.Deletions > 80 || len(f.Hunks) > 5) {
					return "", false
				}
				return f.Path, true
			}
		}
		for _, p := range summary.AllFiles {
			if p == selectedPath {
				return p, true
			}
		}
	}
	if len(summary.Files) > 0 {
		f := summary.Files[0]
		if f.Status == "D" || f.Status == "T" || f.Binary || f.Truncated || f.Kind != snapshot.KindFile {
			return "", false
		}
		if snapshot.IsGeneratedOrLockfile(f.Path) && (f.Additions+f.Deletions > 80 || len(f.Hunks) > 5) {
			return "", false
		}
		return f.Path, true
	}
	if summary.Scope == snapshot.ScopeUncommitted && len(summary.AllFiles) > 0 {
		return summary.AllFiles[0], true
	}
	return "", false
}

func loadDiffCmdWithRange(
	seq uint64,
	repoDir string,
	scope snapshot.Scope,
	branchBase string,
	diffRange string,
	turnIdx int,
	commitHash string,
	selectedPath string,
	store *comments.Store,
	cachedHead string,
	cachedCommits []snapshot.CommitInfo,
	loadReviewed bool,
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
		case snapshot.ScopeBranch:
			summary, err = snapshot.ComputeBranchDiff(ctx, repoDir, branchBase)
		case snapshot.ScopeRange:
			summary, err = snapshot.ComputeRangeDiff(ctx, repoDir, diffRange)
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

		fp := snapshot.ComputeFingerprint(ctx, repoDir)
		var preview *filePreviewCache
		if preloadPath, ok := pickWorktreePreloadPath(summary, selectedPath); ok {
			lines, isBin, isTrunc, pErr := snapshot.ReadFilePreview(repoDir, preloadPath)
			preview = &filePreviewCache{
				key:     fmt.Sprintf("%s|%s|%s|%s", summary.Scope, summary.HeadRef, preloadPath, fp),
				lines:   lines,
				isBin:   isBin,
				isTrunc: isTrunc,
				err:     pErr,
			}
		}

		var (
			reviewedByScope map[snapshot.Scope]map[string]string
			hasReviewed     bool
		)
		if loadReviewed {
			reviewedByScope = loadReviewedByScope(ctx, repoDir)
			hasReviewed = true
		}

		return diffLoadedMsg{
			seq:             seq,
			hasSeq:          true,
			summary:         summary,
			comments:        cmts,
			turns:           hist.Turns,
			commits:         commits,
			headHash:        headHash,
			fingerprint:     fp,
			preview:         preview,
			reviewedByScope: reviewedByScope,
			hasReviewed:     hasReviewed,
			silent:          silent,
		}
	}
}

func (m *Model) triggerReload(silent bool) tea.Cmd {
	return m.triggerReloadWithCursor(silent, false)
}

func (m *Model) triggerReloadWithCursor(silent, preserveCursor bool) tea.Cmd {
	if m.reloading {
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
	return loadDiffCmdWithRange(seq, m.repoDir, m.scope, m.branchBase, m.diffRange, m.turnIdx, commitHash, m.selectedPath, m.commentStore, m.cachedHead, m.cachedCommits, m.shouldLoadReviewed(), silent)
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
		file := m.summary.Files[m.selectedIdx]
		if !m.fullContext || file.Status == "D" || file.Status == "T" || file.Binary || file.Truncated || file.Kind != snapshot.KindFile {
			return false
		}
		if snapshot.IsGeneratedOrLockfile(file.Path) && !m.expandedGenerated[file.Path] && (file.Additions+file.Deletions > 80 || len(file.Hunks) > 5) {
			return false
		}
		return true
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
	if m.watcher != nil {
		m.watchDegraded = m.watcher.Degraded()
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
		for id := range m.commentsSelected {
			if !live[id] {
				delete(m.commentsSelected, id)
			}
		}
	}
	m.turns = msg.turns
	switch {
	case len(m.turns) == 0:
		m.turnIdx = -1
		m.selectedTurnNumber = 0
	case m.selectedTurnNumber > 0:
		foundTurn := -1
		for idx, tr := range m.turns {
			if tr.Index == m.selectedTurnNumber {
				foundTurn = idx
				break
			}
		}
		if foundTurn >= 0 {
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
		foundCommit := -1
		for idx, c := range m.commits {
			if c.Hash == m.selectedCommitHash {
				foundCommit = idx
				break
			}
		}
		if foundCommit >= 0 {
			m.commitIdx = foundCommit
		} else {
			m.commitIdx = 0
			m.selectedCommitHash = m.commits[0].Hash
		}
	default:
		if m.commitIdx < 0 || m.commitIdx >= len(m.commits) {
			m.commitIdx = max(0, min(m.commitIdx, len(m.commits)-1))
		}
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
	case !m.reviewedLoaded && msg.hasReviewed:
		for sc, files := range msg.reviewedByScope {
			target := m.ensureScopeReviewedMap(sc)
			for p, d := range files {
				if _, exists := target[p]; !exists {
					target[p] = d
				}
			}
		}
		if len(m.reviewedFiles) > 0 {
			cur := m.ensureScopeReviewedMap(m.scope)
			for p, d := range m.reviewedFiles {
				cur[p] = d
			}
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
	if reloadCmd := m.flushQueuedReload(); reloadCmd != nil {
		return m, tea.Batch(previewCmd, reloadCmd)
	}
	return m, previewCmd
}

func (m Model) handleActionDone(msg actionDoneMsg) (tea.Model, tea.Cmd) {
	if msg.fromSend {
		m.sending = false
		if msg.err == nil && msg.reload && !msg.keepOverlay {
			m.commentsListMode = false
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
