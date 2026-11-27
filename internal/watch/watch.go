// Package watch implements an adaptive, pure-Go filesystem watcher with
// two-tier debouncing, FD budget protection, and core Git metadata monitoring.
package watch

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
)

const (
	defaultDebounce = 200 * time.Millisecond
	defaultMaxWait  = 600 * time.Millisecond
	defaultMaxFiles = 2000
	defaultMaxDirs  = 300
	maxEventPaths   = 64
)

// EventKind distinguishes source-tree edits from Git/rexlens metadata updates.
type EventKind string

// Supported watcher event kinds.
const (
	EventWorktree EventKind = "worktree"
	EventGitMeta  EventKind = "git-meta"
)

// Event represents a coalesced batch of filesystem changes.
type Event struct {
	Kind  EventKind
	Paths []string
}

// Config configures the adaptive filesystem watcher.
type Config struct {
	RepoDir    string
	GitDir     string
	SingleFile string
	Debounce   time.Duration
	MaxWait    time.Duration
	MaxFiles   int
	MaxDirs    int
}

var errBudgetExceeded = errors.New("watch budget exceeded")

// Watcher monitors a Git repository (or single file) using fsnotify with FD
// budget limits, hot-path fallback, and Debounce+MaxWait coalescing.
type Watcher struct {
	cfg          Config
	repoDir      string
	gitDir       string
	commonGitDir string
	singleAbs    string
	singleBase   string
	singleDir    string

	fsw          *fsnotify.Watcher
	events       chan Event
	focusCh      chan string
	ctx          context.Context
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	degraded     atomic.Bool
	closed       atomic.Bool
	closeOnce    sync.Once
	coreDirs     map[string]bool
	watchedDirs  map[string]bool
	focusDir     string
	lastFocusRel string
	dirCount     int
	fileCount    int
}

// New initializes and starts an adaptive Watcher. Call Close to release OS resources.
func New(ctx context.Context, cfg Config) (*Watcher, error) {
	if cfg.Debounce <= 0 {
		cfg.Debounce = defaultDebounce
	}
	if cfg.MaxWait <= 0 {
		cfg.MaxWait = defaultMaxWait
	}
	if cfg.MaxWait < cfg.Debounce {
		cfg.MaxWait = cfg.Debounce * 3
	}
	if cfg.MaxFiles <= 0 {
		cfg.MaxFiles = defaultMaxFiles
	}
	if cfg.MaxDirs <= 0 {
		cfg.MaxDirs = defaultMaxDirs
	}

	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	wctx, cancel := context.WithCancel(ctx)
	w := &Watcher{
		cfg:         cfg,
		fsw:         fsw,
		events:      make(chan Event, 1),
		focusCh:     make(chan string, 1),
		ctx:         wctx,
		cancel:      cancel,
		coreDirs:    map[string]bool{},
		watchedDirs: map[string]bool{},
	}

	if err := w.initWatches(); err != nil {
		cancel()
		_ = fsw.Close()
		return nil, err
	}

	w.wg.Add(1)
	go w.loop()
	return w, nil
}

// Events returns the coalesced change notification channel (closed on shutdown).
func (w *Watcher) Events() <-chan Event {
	if w == nil {
		return nil
	}
	return w.events
}

// Degraded reports whether the repository exceeded the FD budget and switched
// to hot-path (.git + currently viewed file directory) monitoring.
func (w *Watcher) Degraded() bool {
	if w == nil {
		return false
	}
	return w.degraded.Load()
}

// FocusFile informs the watcher of the currently selected relative file path so
// degraded repositories still deliver live updates for that file's directory.
func (w *Watcher) FocusFile(relPath string) {
	if w == nil || w.closed.Load() || w.singleAbs != "" {
		return
	}
	// Replace any unread focus update so callers never block.
	select {
	case w.focusCh <- relPath:
	default:
		select {
		case <-w.focusCh:
		default:
		}
		select {
		case w.focusCh <- relPath:
		default:
		}
	}
}

// Close stops the watcher and waits for its background goroutine to exit.
func (w *Watcher) Close() error {
	if w == nil {
		return nil
	}
	var closeErr error
	w.closeOnce.Do(func() {
		w.closed.Store(true)
		w.cancel()
		closeErr = w.fsw.Close()
		w.wg.Wait()
	})
	return closeErr
}

func (w *Watcher) initWatches() error {
	if w.cfg.SingleFile != "" {
		abs, err := filepath.Abs(w.cfg.SingleFile)
		if err != nil {
			return err
		}
		w.singleAbs = filepath.Clean(abs)
		w.singleBase = filepath.Base(w.singleAbs)
		w.singleDir = filepath.Dir(w.singleAbs)
		w.coreDirs[w.singleDir] = true
		return w.fsw.Add(w.singleDir)
	}

	repoAbs, err := filepath.Abs(w.cfg.RepoDir)
	if err != nil {
		return err
	}
	w.repoDir = filepath.Clean(repoAbs)

	gitDir := w.cfg.GitDir
	if gitDir == "" {
		gitDir = filepath.Join(w.repoDir, ".git")
	} else if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(w.repoDir, gitDir)
	}
	w.gitDir = filepath.Clean(gitDir)
	w.commonGitDir = resolveCommonGitDir(w.gitDir)

	w.addCoreGitWatches()
	w.walkAndWatchRepo()
	return nil
}

func resolveCommonGitDir(gitDir string) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return ""
	}
	raw := strings.TrimSpace(string(data))
	if raw == "" {
		return ""
	}
	common := raw
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	common = filepath.Clean(common)
	if common == gitDir {
		return ""
	}
	if info, statErr := os.Stat(common); statErr != nil || !info.IsDir() {
		return ""
	}
	return common
}

func (w *Watcher) addGitDirWatches(baseDir string) {
	if baseDir == "" {
		return
	}
	candidates := []string{
		baseDir,
		filepath.Join(baseDir, "refs"),
		filepath.Join(baseDir, "rexlens"),
	}
	for _, dir := range candidates {
		info, err := os.Lstat(dir)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		clean := filepath.Clean(dir)
		if err := w.fsw.Add(clean); err == nil {
			w.coreDirs[clean] = true
		}
	}

	headsDir := filepath.Join(baseDir, "refs", "heads")
	if info, err := os.Lstat(headsDir); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
		_ = filepath.WalkDir(headsDir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || !d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			clean := filepath.Clean(path)
			if err := w.fsw.Add(clean); err == nil {
				w.coreDirs[clean] = true
			}
			return nil
		})
	}
}

func (w *Watcher) addCoreGitWatches() {
	w.addGitDirWatches(w.gitDir)
	if w.commonGitDir != "" && w.commonGitDir != w.gitDir {
		w.addGitDirWatches(w.commonGitDir)
	}
}

func (w *Watcher) walkAndWatchRepo() {
	candidates := make([]string, 0, min(64, w.cfg.MaxDirs))
	walkErr := filepath.WalkDir(w.repoDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		clean := filepath.Clean(path)
		if d.IsDir() {
			if clean != w.repoDir && (isIgnoredDirName(d.Name()) || (filepath.Dir(clean) == w.repoDir && isTopLevelIgnoredDirName(d.Name()))) {
				return filepath.SkipDir
			}
			w.dirCount++
			if w.dirCount > w.cfg.MaxDirs {
				return errBudgetExceeded
			}
			candidates = append(candidates, clean)
			return nil
		}

		w.fileCount++
		if w.fileCount > w.cfg.MaxFiles {
			return errBudgetExceeded
		}
		return nil
	})

	if errors.Is(walkErr, errBudgetExceeded) {
		w.degraded.Store(true)
		w.dirCount = 0
		return
	}

	for _, clean := range candidates {
		if addErr := w.fsw.Add(clean); addErr != nil {
			if isFDExhausted(addErr) {
				w.degradeOnFDExhaustion()
				return
			}
			continue
		}
		w.watchedDirs[clean] = true
	}
}

func (w *Watcher) loop() {
	defer w.wg.Done()
	defer close(w.events)
	defer func() { _ = w.fsw.Close() }()

	debounceTimer := time.NewTimer(time.Hour)
	stopAndDrainTimer(debounceTimer)
	maxWaitTimer := time.NewTimer(time.Hour)
	stopAndDrainTimer(maxWaitTimer)
	defer stopAndDrainTimer(debounceTimer)
	defer stopAndDrainTimer(maxWaitTimer)

	timerActive := false
	dirty := false
	dirtyKind := EventWorktree
	dirtyPaths := map[string]struct{}{}
	var toSend *Event

	flushDirty := func() {
		stopAndDrainTimer(debounceTimer)
		stopAndDrainTimer(maxWaitTimer)
		timerActive = false
		if !dirty {
			return
		}
		ev := buildEvent(dirtyKind, dirtyPaths)
		if toSend == nil {
			toSend = &ev
		} else {
			merged := mergeEvents(*toSend, ev)
			toSend = &merged
		}
		dirty = false
		dirtyKind = EventWorktree
		clear(dirtyPaths)
	}

	for {
		var outCh chan<- Event
		var outVal Event
		if toSend != nil {
			outCh = w.events
			outVal = *toSend
		}

		select {
		case <-w.ctx.Done():
			return

		case relPath := <-w.focusCh:
			w.updateFocusDir(relPath)

		case outCh <- outVal:
			toSend = nil

		case ev, ok := <-w.fsw.Events:
			if !ok {
				return
			}
			kind, cleanPath, relevant := w.handleFSEvent(ev)
			if !relevant {
				continue
			}
			dirty = true
			if kind == EventGitMeta {
				dirtyKind = EventGitMeta
			}
			if cleanPath != "" && len(dirtyPaths) < maxEventPaths {
				dirtyPaths[cleanPath] = struct{}{}
			}
			if !timerActive {
				debounceTimer.Reset(w.cfg.Debounce)
				maxWaitTimer.Reset(w.cfg.MaxWait)
				timerActive = true
			} else {
				stopAndDrainTimer(debounceTimer)
				debounceTimer.Reset(w.cfg.Debounce)
			}

		case watchErr, ok := <-w.fsw.Errors:
			if !ok {
				return
			}
			if errors.Is(watchErr, fsnotify.ErrEventOverflow) {
				dirty = true
				if !timerActive {
					debounceTimer.Reset(w.cfg.Debounce)
					maxWaitTimer.Reset(w.cfg.MaxWait)
					timerActive = true
				}
			}

		case <-debounceTimer.C:
			flushDirty()

		case <-maxWaitTimer.C:
			flushDirty()
		}
	}
}

func (w *Watcher) updateFocusDir(relPath string) {
	w.lastFocusRel = relPath
	if !w.degraded.Load() {
		return
	}
	targetDir := ""
	if relPath != "" {
		local := filepath.FromSlash(relPath)
		if filepath.IsLocal(local) {
			candidate := filepath.Clean(filepath.Dir(filepath.Join(w.repoDir, local)))
			if isWithinDir(candidate, w.repoDir) {
				targetDir = candidate
			}
		}
	}
	if targetDir == w.focusDir {
		return
	}
	if w.focusDir != "" && !w.coreDirs[w.focusDir] {
		_ = w.fsw.Remove(w.focusDir)
	}
	w.focusDir = ""
	if targetDir == "" {
		return
	}
	if info, err := os.Lstat(targetDir); err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() && isSafeNonSymlinkDirWithin(targetDir, w.repoDir) {
		if w.coreDirs[targetDir] {
			w.focusDir = targetDir
			return
		}
		if err := w.fsw.Add(targetDir); err == nil {
			w.focusDir = targetDir
		}
	}
}

func isSafeNonSymlinkDirWithin(targetDir, repoDir string) bool {
	if !isWithinDir(targetDir, repoDir) {
		return false
	}
	rel, err := filepath.Rel(repoDir, targetDir)
	if err != nil {
		return false
	}
	if rel == "." {
		info, statErr := os.Lstat(repoDir)
		return statErr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir()
	}
	cur := repoDir
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, statErr := os.Lstat(cur)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false
		}
	}
	return true
}

func (w *Watcher) handleFSEvent(ev fsnotify.Event) (EventKind, string, bool) {
	if ev.Op == fsnotify.Chmod {
		return "", "", false
	}

	clean := filepath.Clean(ev.Name)
	if w.singleAbs != "" {
		if filepath.Base(clean) == w.singleBase && filepath.Dir(clean) == w.singleDir {
			return EventWorktree, clean, true
		}
		return "", "", false
	}

	if isWithinDir(clean, w.gitDir) {
		return w.handleGitMetaEvent(ev, w.gitDir, clean)
	}
	if w.commonGitDir != "" && isWithinDir(clean, w.commonGitDir) {
		return w.handleGitMetaEvent(ev, w.commonGitDir, clean)
	}

	if !isWithinDir(clean, w.repoDir) {
		return "", "", false
	}

	rel, err := filepath.Rel(w.repoDir, clean)
	if err != nil {
		return "", "", false
	}
	relSlash := filepath.ToSlash(rel)
	if relSlash == "." || isIgnoredRelPath(relSlash) {
		return "", "", false
	}

	if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
		w.pruneWatchedSubtree(clean)
	}

	if ev.Has(fsnotify.Create) && !w.degraded.Load() && !w.watchedDirs[clean] {
		if info, statErr := os.Lstat(clean); statErr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
			w.maybeWatchNewDir(clean)
		}
	}

	return EventWorktree, relSlash, true
}

func (w *Watcher) pruneWatchedSubtree(clean string) {
	prefix := clean + string(filepath.Separator)
	for dir := range w.watchedDirs {
		if dir == clean || strings.HasPrefix(dir, prefix) {
			_ = w.fsw.Remove(dir)
			delete(w.watchedDirs, dir)
		}
	}
	w.dirCount = len(w.watchedDirs)
}

func (w *Watcher) pruneCoreSubtree(clean string) {
	prefix := clean + string(filepath.Separator)
	for dir := range w.coreDirs {
		if dir == clean || strings.HasPrefix(dir, prefix) {
			_ = w.fsw.Remove(dir)
			delete(w.coreDirs, dir)
		}
	}
}

func (w *Watcher) handleGitMetaEvent(ev fsnotify.Event, gitBase, clean string) (EventKind, string, bool) {
	rel, err := filepath.Rel(gitBase, clean)
	if err != nil {
		return "", "", false
	}
	relSlash := filepath.ToSlash(rel)

	if ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename) {
		w.pruneCoreSubtree(clean)
	}

	// Dynamically add core metadata subdirs created after startup (e.g. .git/rexlens, refs/heads/a/b).
	emittedNewState := false
	if ev.Has(fsnotify.Create) && (relSlash == "rexlens" || relSlash == "refs" || relSlash == "refs/heads" || strings.HasPrefix(relSlash, "refs/heads/")) {
		if info, statErr := os.Lstat(clean); statErr == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir() {
			_ = filepath.WalkDir(clean, func(path string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil || !d.IsDir() || d.Type()&os.ModeSymlink != 0 {
					return nil
				}
				sub := filepath.Clean(path)
				if !w.coreDirs[sub] {
					if addErr := w.fsw.Add(sub); addErr == nil {
						w.coreDirs[sub] = true
					}
				}
				return nil
			})
			if relSlash == "rexlens" {
				for _, f := range []string{"turns.json", "comments.json"} {
					if _, statFileErr := os.Stat(filepath.Join(clean, f)); statFileErr == nil {
						emittedNewState = true
						break
					}
				}
			}
		}
	}

	if emittedNewState {
		return EventGitMeta, relSlash, true
	}
	if strings.HasSuffix(relSlash, ".lock") {
		return "", "", false
	}

	switch relSlash {
	case "HEAD", "index", "packed-refs", "MERGE_HEAD", "REBASE_HEAD", "FETCH_HEAD", "CHERRY_PICK_HEAD", "ORIG_HEAD",
		"rexlens/turns.json", "rexlens/comments.json":
		return EventGitMeta, relSlash, true
	}
	if strings.HasPrefix(relSlash, "refs/heads/") {
		return EventGitMeta, relSlash, true
	}
	return "", "", false
}

func (w *Watcher) degradeOnFDExhaustion() {
	w.degraded.Store(true)
	for dir := range w.watchedDirs {
		if !w.coreDirs[dir] {
			_ = w.fsw.Remove(dir)
		}
	}
	w.watchedDirs = map[string]bool{}
	w.dirCount = 0
	if w.lastFocusRel != "" {
		w.updateFocusDir(w.lastFocusRel)
	}
}

func (w *Watcher) maybeWatchNewDir(dir string) {
	if w.dirCount >= w.cfg.MaxDirs {
		w.degradeOnFDExhaustion()
		return
	}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || !d.IsDir() {
			return nil
		}
		clean := filepath.Clean(path)
		if d.Type()&os.ModeSymlink != 0 || isIgnoredDirName(d.Name()) || (filepath.Dir(clean) == w.repoDir && isTopLevelIgnoredDirName(d.Name())) {
			return filepath.SkipDir
		}
		if w.watchedDirs[clean] {
			return nil
		}
		if w.dirCount >= w.cfg.MaxDirs {
			w.degradeOnFDExhaustion()
			return errBudgetExceeded
		}
		if err := w.fsw.Add(clean); err != nil {
			if isFDExhausted(err) {
				w.degradeOnFDExhaustion()
				return errBudgetExceeded
			}
			return nil
		}
		w.dirCount++
		w.watchedDirs[clean] = true
		return nil
	})
}

func buildEvent(kind EventKind, pathSet map[string]struct{}) Event {
	paths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		paths = append(paths, p)
	}
	return Event{Kind: kind, Paths: paths}
}

func mergeEvents(a, b Event) Event {
	kind := a.Kind
	if b.Kind == EventGitMeta {
		kind = EventGitMeta
	}
	seen := make(map[string]struct{}, len(a.Paths)+len(b.Paths))
	merged := make([]string, 0, len(a.Paths)+len(b.Paths))
	for _, p := range a.Paths {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			merged = append(merged, p)
		}
	}
	for _, p := range b.Paths {
		if len(merged) >= maxEventPaths {
			break
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			merged = append(merged, p)
		}
	}
	return Event{Kind: kind, Paths: merged}
}

func stopAndDrainTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func isWithinDir(path, dir string) bool {
	if path == dir {
		return true
	}
	return strings.HasPrefix(path, dir+string(filepath.Separator))
}

func isIgnoredDirName(name string) bool {
	switch name {
	case ".git", "node_modules", ".next", "target", "vendor",
		".cache", ".venv", "venv", "__pycache__", ".mypy_cache", ".ruff_cache", ".tox", ".nox",
		".idea", ".vscode", ".nuxt", ".turbo", ".svelte-kit", ".output", ".parcel-cache", ".angular",
		".gradle", ".cxx", ".build", "DerivedData", "Pods", ".dart_tool",
		"zig-out", ".zig-cache", "_build", ".bundle", ".terraform",
		".pytest_cache":
		return true
	}
	return strings.HasSuffix(name, ".egg-info")
}

func isTopLevelIgnoredDirName(name string) bool {
	switch name {
	case "dist", "build", "obj", "deps", "coverage", "tmp":
		return true
	}
	return false
}

func isIgnoredRelPath(relSlash string) bool {
	base := filepath.Base(relSlash)
	if base == ".DS_Store" || strings.HasSuffix(base, ".swp") || strings.HasSuffix(base, ".swo") || base == "4913" {
		return true
	}
	segs := strings.Split(relSlash, "/")
	if len(segs) > 0 && isTopLevelIgnoredDirName(segs[0]) {
		return true
	}
	for _, seg := range segs {
		if isIgnoredDirName(seg) {
			return true
		}
	}
	return false
}

func isFDExhausted(err error) bool {
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) || errors.Is(err, syscall.ENOSPC)
}
