package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/hook"
	"github.com/lang/rexlens/internal/snapshot"
	"github.com/lang/rexlens/internal/tui"
)

const maxStdinDiffBytes = 32 * 1024 * 1024

var errUnknownCommand = errors.New("unknown command")

type uiRunner func(context.Context, tui.Options) error
type ttyOpener func(needInput, needOutput bool, stderr io.Writer) (io.Reader, io.Writer, func(), error)

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runWithDeps(ctx, args, os.Stdin, stdout, stderr, tui.Run, openTTYForBubbleTea)
}

func runWithDeps(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, launchUI uiRunner, openTTY ttyOpener) error {
	runImplicit := func(flagArgs []string) error {
		if preloaded, ok, err := tryReadImplicitPipedDiff(stdin); err != nil {
			return err
		} else if ok {
			return runDiff(ctx, flagArgs, preloaded, stdin, stdout, stderr, launchUI, openTTY)
		}
		return runUI(ctx, flagArgs, stdout, stderr, launchUI, openTTY)
	}

	if len(args) == 0 {
		return runImplicit(nil)
	}

	subcmd := args[0]
	rest := args[1:]

	switch subcmd {
	case "ui":
		return runUI(ctx, rest, stdout, stderr, launchUI, openTTY)
	case "diff":
		return runDiff(ctx, rest, nil, stdin, stdout, stderr, launchUI, openTTY)
	case "review":
		return runReview(ctx, rest, stdout, stderr, launchUI, openTTY)
	case "version", "-v", "--version":
		_, err := fmt.Fprintln(stdout, version)
		return err
	case "help", "-h", "--help":
		printUsage(stdout)
		return nil
	case "hook":
		return runHook(ctx, rest, stdout, stderr)
	case "install":
		return runInstall(ctx, rest, stdout, stderr)
	case "comment":
		return runComment(ctx, rest, stdout, stderr)
	default:
		if strings.HasPrefix(subcmd, "-") {
			return runImplicit(args)
		}
		printUsage(stderr)
		return fmt.Errorf("%w: %q", errUnknownCommand, subcmd)
	}
}

func isPipedInput(r io.Reader) bool {
	if r == nil {
		return false
	}
	f, ok := r.(*os.File)
	if !ok {
		return true
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	mode := info.Mode()
	if mode&os.ModeCharDevice != 0 {
		return false
	}
	return mode&os.ModeNamedPipe != 0 || info.Size() > 0
}

func readBoundedDiffStream(r io.Reader, allowEmpty bool) (*snapshot.DiffSummary, bool, error) {
	return readBoundedDiffStreamWithLimit(r, allowEmpty, maxStdinDiffBytes)
}

func readBoundedDiffStreamWithLimit(r io.Reader, allowEmpty bool, limit int64) (*snapshot.DiffSummary, bool, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, fmt.Errorf("reading stdin diff: %w", err)
	}
	truncated := int64(len(data)) > limit
	if truncated {
		data = data[:limit]
	}
	if allowEmpty && len(bytes.TrimSpace(data)) == 0 {
		return nil, false, nil
	}
	summary, err := snapshot.ParseDiffStream(bytes.NewReader(data), "stdin")
	if err != nil {
		return nil, false, err
	}
	if truncated {
		summary.Truncated = true
	}
	return &summary, true, nil
}

func tryReadImplicitPipedDiff(r io.Reader) (*snapshot.DiffSummary, bool, error) {
	if !isPipedInput(r) {
		return nil, false, nil
	}
	return readBoundedDiffStream(r, true)
}

func readDiffFromStdin(r io.Reader) (*snapshot.DiffSummary, error) {
	if r == nil {
		return nil, errors.New("stdin is unavailable")
	}
	summary, _, err := readBoundedDiffStream(r, false)
	return summary, err
}

func isStdoutTTY(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func openTTYForBubbleTea(needInput, needOutput bool, stderr io.Writer) (io.Reader, io.Writer, func(), error) {
	if !needInput && !needOutput {
		return nil, nil, func() {}, nil
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		if needInput {
			return nil, nil, func() {}, fmt.Errorf("opening /dev/tty for interactive input after reading stdin diff: %w", err)
		}
		return nil, stderr, func() {}, nil
	}
	var in io.Reader
	var out io.Writer
	if needInput {
		in = tty
	}
	if needOutput {
		out = tty
	}
	return in, out, func() { _ = tty.Close() }, nil
}

type boolFlag interface {
	IsBoolFlag() bool
}

// parseFlagsFlexible allows flags to appear before or after positional arguments
// (e.g. `rexlens diff main..HEAD --stdout-comments` or `rexlens review PLAN.md --stdout-comments`).
func parseFlagsFlexible(fs *flag.FlagSet, args []string) error {
	flagArgs := make([]string, 0, len(args))
	posArgs := make([]string, 0, 4)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posArgs = append(posArgs, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			trimmed := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
			name, _, hasEq := strings.Cut(trimmed, "=")
			if !hasEq && name != "h" && name != "help" {
				isBool := false
				if f := fs.Lookup(name); f != nil {
					if bf, ok := f.Value.(boolFlag); ok && bf.IsBoolFlag() {
						isBool = true
					}
				}
				if !isBool && i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
			}
			continue
		}
		posArgs = append(posArgs, arg)
	}
	return fs.Parse(append(flagArgs, posArgs...))
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func parseSubcmdFlags(fs *flag.FlagSet, args []string, flexible bool) (help bool, err error) {
	if flexible {
		err = parseFlagsFlexible(fs, args)
	} else {
		err = fs.Parse(args)
	}
	if errors.Is(err, flag.ErrHelp) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("parsing %s flags: %w", fs.Name(), err)
	}
	return false, nil
}

type commonTUIFlags struct {
	hasTree        bool
	hasWatch       bool
	repoDir        string
	treeSide       string
	icons          string
	sourceSession  string
	sourceBlock    string
	sourceTmuxPane string
	keybindings    string
	theme          tui.ThemeConfig
	liveWatch      bool
	debounceMs     int
	stdoutComments bool
	exportFormat   string
	exportFile     string

	resolvedExportFmt  string
	resolvedExportOut  io.Writer
	resolvedExportFile string
}

func bindCommonTUIFlags(fs *flag.FlagSet, includeWatch, includeTree bool) *commonTUIFlags {
	c := &commonTUIFlags{
		hasTree:   includeTree,
		hasWatch:  includeWatch,
		liveWatch: true,
	}
	fs.StringVar(&c.sourceSession, "source-session", os.Getenv("REXLENS_SOURCE_SESSION"), "Rex session ID of the invoking pane")
	fs.StringVar(&c.sourceBlock, "source-block", os.Getenv("REXLENS_SOURCE_BLOCK"), "Rex block ID of the invoking pane")
	fs.StringVar(&c.sourceTmuxPane, "source-tmux-pane", os.Getenv("REXLENS_SOURCE_TMUX_PANE"), "tmux pane ID of the invoking pane")
	fs.StringVar(&c.keybindings, "keybindings", "", "optional JSON object overriding TUI keybindings")

	fs.StringVar(&c.theme.DiffTheme, "diff-theme", os.Getenv("REXLENS_DIFF_THEME"), "diff color preset: github|catppuccin|tokyo|nord|minimal")
	fs.StringVar(&c.theme.Colors.AddLine, "add-line-bg", "", "hex background for added lines (or \"none\")")
	fs.StringVar(&c.theme.Colors.AddWord, "add-word-bg", "", "hex background for added words (or \"none\")")
	fs.StringVar(&c.theme.Colors.AddGutter, "add-gutter-bg", "", "hex background for added line gutter (or \"none\")")
	fs.StringVar(&c.theme.Colors.AddSign, "add-sign-fg", "", "hex foreground for '+' marker")
	fs.StringVar(&c.theme.Colors.DelLine, "del-line-bg", "", "hex background for deleted lines (or \"none\")")
	fs.StringVar(&c.theme.Colors.DelWord, "del-word-bg", "", "hex background for deleted words (or \"none\")")
	fs.StringVar(&c.theme.Colors.DelGutter, "del-gutter-bg", "", "hex background for deleted line gutter (or \"none\")")
	fs.StringVar(&c.theme.Colors.DelSign, "del-sign-fg", "", "hex foreground for '-' marker")
	fs.StringVar(&c.theme.Colors.VisualBg, "visual-bg", "", "hex background for multi-line visual selection")

	fs.BoolVar(&c.stdoutComments, "stdout-comments", false, "export open review comments to stdout on exit (q)")
	fs.StringVar(&c.exportFormat, "export-format", "markdown", "export format for --stdout-comments/--export-file: markdown|json")
	fs.StringVar(&c.exportFile, "export-file", "", "optional file path to write open review comments on exit")

	if includeTree {
		fs.StringVar(&c.repoDir, "repo", ".", "path to git repository")
		fs.StringVar(&c.treeSide, "tree", string(tui.TreeRight), "file tree position: left|right")
		fs.StringVar(&c.icons, "icons", os.Getenv("REXLENS_ICONS"), "sidebar icon style: unicode|nerd|none")
	}
	if includeWatch {
		fs.BoolVar(&c.liveWatch, "live-watch", true, "enable real-time filesystem watching for live pane updates")
		fs.IntVar(&c.debounceMs, "watch-debounce", 0, "filesystem watcher debounce window in milliseconds (default 200)")
	}
	return c
}

func (c *commonTUIFlags) validate(stdout io.Writer) error {
	if c.hasTree {
		switch tui.TreeSide(c.treeSide) {
		case tui.TreeLeft, tui.TreeRight:
		default:
			return fmt.Errorf("invalid --tree %q (expected: left|right)", c.treeSide)
		}
	}
	trimmedFile := strings.TrimSpace(c.exportFile)
	if !c.stdoutComments && trimmedFile == "" {
		return nil
	}
	fmtNorm := strings.ToLower(strings.TrimSpace(c.exportFormat))
	if fmtNorm == "" {
		fmtNorm = "markdown"
	}
	switch fmtNorm {
	case "markdown", "json":
	default:
		return fmt.Errorf("invalid --export-format %q (expected: markdown|json)", c.exportFormat)
	}
	c.resolvedExportFmt = fmtNorm
	c.resolvedExportFile = trimmedFile
	if c.stdoutComments {
		c.resolvedExportOut = stdout
	}
	return nil
}

func (c *commonTUIFlags) prepareOptions(fs *flag.FlagSet, stdout, stderr io.Writer, openTTY ttyOpener, needTTYIn bool) (tui.Options, func(), error) {
	userCfg := tui.LoadUserConfig()

	var iconMode string
	if c.hasTree {
		iconMode = userCfg.Icons
		if v := strings.TrimSpace(c.icons); v != "" {
			iconMode = v
		}
		iconMode = tui.NormalizeIconMode(iconMode)
	}

	keyBindings := userCfg.KeyBindings
	if strings.TrimSpace(c.keybindings) != "" {
		overrideKeys, err := tui.ParseKeyBindingsJSON(c.keybindings)
		if err != nil {
			return tui.Options{}, func() {}, err
		}
		keyBindings = tui.MergeKeyBindingsConfig(keyBindings, overrideKeys)
	}

	needTTYOut := c.resolvedExportOut != nil || needTTYIn || (c.resolvedExportFmt != "" && !isStdoutTTY(stdout))
	ttyIn, ttyOut, closeTTY, err := openTTY(needTTYIn, needTTYOut, stderr)
	if err != nil {
		return tui.Options{}, func() {}, err
	}

	opts := tui.Options{
		Icons:                iconMode,
		SourceSession:        c.sourceSession,
		SourceBlock:          c.sourceBlock,
		SourceTmuxPane:       c.sourceTmuxPane,
		ExportCommentsFormat: c.resolvedExportFmt,
		ExportCommentsOut:    c.resolvedExportOut,
		ExportCommentsFile:   c.resolvedExportFile,
		TTYInput:             ttyIn,
		TTYOutput:            ttyOut,
		Theme:                tui.MergeThemeConfig(userCfg.Theme(), c.theme),
		KeyBindings:          keyBindings,
	}
	if c.hasTree {
		opts.RepoDir = c.repoDir
		opts.TreeSide = tui.TreeSide(c.treeSide)
	}
	if c.hasWatch {
		watchCfg := userCfg.Watch()
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "live-watch":
				watchCfg.LiveWatch = c.liveWatch
			case "watch-debounce":
				if c.debounceMs > 0 {
					watchCfg.DebounceMs = c.debounceMs
				}
			}
		})
		opts.Watch = tui.NormalizeWatchConfig(watchCfg)
	}
	return opts, closeTTY, nil
}

func runUI(ctx context.Context, args []string, stdout, stderr io.Writer, launchUI uiRunner, openTTY ttyOpener) error {
	fs := newFlagSet("ui", stderr)
	scope := fs.String("scope", string(snapshot.ScopeUncommitted), "diff scope: last-turn|uncommitted|branch|commit")
	changes := fs.String("changes", string(snapshot.ChangesAll), "filter for 1:Changes scope: all|staged|unstaged")
	baseRef := fs.String("base", "", "override base git ref for branch diff (e.g. develop, origin/main)")
	treeMode := fs.String("tree-mode", "all", "file tree content: all|changed")
	common := bindCommonTUIFlags(fs, true, true)

	if help, err := parseSubcmdFlags(fs, args, true); help || err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional argument(s) for ui: %s", strings.Join(fs.Args(), " "))
	}

	scopeExplicit := false
	changesExplicit := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "scope":
			scopeExplicit = true
		case "changes":
			changesExplicit = true
		}
	})
	if strings.TrimSpace(*baseRef) != "" && !scopeExplicit {
		*scope = string(snapshot.ScopeBranch)
	}

	switch snapshot.Scope(*scope) {
	case snapshot.ScopeLastTurn, snapshot.ScopeUncommitted, snapshot.ScopeBranch, snapshot.ScopeCommit:
	default:
		return fmt.Errorf("invalid --scope %q (expected: last-turn|uncommitted|branch|commit)", *scope)
	}
	parsedChanges, ok := snapshot.ParseChangesFilter(*changes)
	if !ok {
		return fmt.Errorf("invalid --changes %q (expected: all|staged|unstaged)", *changes)
	}
	if changesExplicit && parsedChanges != snapshot.ChangesAll && snapshot.Scope(*scope) != snapshot.ScopeUncommitted {
		return errors.New("invalid --changes: only supported with --scope uncommitted")
	}
	if err := common.validate(stdout); err != nil {
		return err
	}
	switch *treeMode {
	case "all", "changed":
	default:
		return fmt.Errorf("invalid --tree-mode %q (expected: all|changed)", *treeMode)
	}

	opts, closeTTY, err := common.prepareOptions(fs, stdout, stderr, openTTY, false)
	if err != nil {
		return err
	}
	defer closeTTY()

	opts.Scope = snapshot.Scope(*scope)
	opts.ChangesFilter = parsedChanges
	opts.BranchBase = strings.TrimSpace(*baseRef)
	opts.TreeMode = *treeMode
	return launchUI(ctx, opts)
}

func runDiff(ctx context.Context, args []string, preloaded *snapshot.DiffSummary, stdin io.Reader, stdout, stderr io.Writer, launchUI uiRunner, openTTY ttyOpener) error {
	fs := newFlagSet("diff", stderr)
	common := bindCommonTUIFlags(fs, false, true)

	if help, err := parseSubcmdFlags(fs, args, true); help || err != nil {
		return err
	}
	if err := common.validate(stdout); err != nil {
		return err
	}

	var diffRange string
	stdinSummary := preloaded
	consumedStdin := preloaded != nil

	if stdinSummary != nil {
		if fs.NArg() > 0 {
			return fmt.Errorf("unexpected positional argument(s) for piped diff: %s", strings.Join(fs.Args(), " "))
		}
	} else {
		pos := fs.Args()
		var err error
		switch {
		case len(pos) == 0 && !isPipedInput(stdin):
			return errors.New("diff requires a git range (e.g. rexlens diff main..HEAD) or piped unified diff on stdin")
		case len(pos) == 0 || (len(pos) == 1 && pos[0] == "-"):
			stdinSummary, err = readDiffFromStdin(stdin)
			if err != nil {
				return err
			}
			consumedStdin = true
		case len(pos) == 1:
			diffRange = pos[0]
		case len(pos) == 2:
			diffRange = pos[0] + ".." + pos[1]
		default:
			return errors.New("too many arguments for diff (expected [range | base head | -])")
		}
	}

	opts, closeTTY, err := common.prepareOptions(fs, stdout, stderr, openTTY, consumedStdin)
	if err != nil {
		return err
	}
	defer closeTTY()

	opts.DiffRange = diffRange
	opts.StdinSummary = stdinSummary
	opts.TreeMode = "changed"
	return launchUI(ctx, opts)
}

func runReview(ctx context.Context, args []string, stdout, stderr io.Writer, launchUI uiRunner, openTTY ttyOpener) error {
	fs := newFlagSet("review", stderr)
	common := bindCommonTUIFlags(fs, true, false)

	if help, err := parseSubcmdFlags(fs, args, true); help || err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("review requires a file path: rexlens review <file>")
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("review accepts a single file path, got %d arguments", fs.NArg())
	}
	if err := common.validate(stdout); err != nil {
		return err
	}

	absFile, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return fmt.Errorf("resolving file path: %w", err)
	}
	if evalFile, evalErr := filepath.EvalSymlinks(absFile); evalErr == nil {
		absFile = evalFile
	}
	info, err := os.Stat(absFile)
	if err != nil {
		return fmt.Errorf("stat %q: %w", absFile, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%q is a directory; pass a file path to review", absFile)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%q is not a regular file", absFile)
	}

	opts, closeTTY, err := common.prepareOptions(fs, stdout, stderr, openTTY, false)
	if err != nil {
		return err
	}
	defer closeTTY()

	fileDir := filepath.Dir(absFile)
	root := snapshot.ResolveRepoRoot(ctx, fileDir)
	if evalRoot, evalErr := filepath.EvalSymlinks(root); evalErr == nil {
		root = evalRoot
	}
	rel, relErr := filepath.Rel(root, absFile)
	_, gitErr := os.Stat(filepath.Join(root, ".git"))

	if gitErr == nil && relErr == nil && filepath.IsLocal(rel) {
		opts.RepoDir = root
		opts.ReviewFile = filepath.ToSlash(rel)
		opts.MemoryComments = false
	} else {
		opts.RepoDir = fileDir
		opts.ReviewFile = filepath.Base(absFile)
		opts.MemoryComments = true
	}

	return launchUI(ctx, opts)
}

func runHook(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	hookCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	fs := newFlagSet("hook", stderr)
	agent := fs.String("agent", "", "agent id: agy|claude|codex")
	event := fs.String("event", "", "hook event: turn-start|turn-end")
	repoDir := fs.String("repo", ".", "path to git repository")

	if err := fs.Parse(args); err != nil {
		_, _ = fmt.Fprintf(stderr, "rexlens hook flag warning: %v\n", err)
		if slices.ContainsFunc(args, func(a string) bool {
			return a == "agy" || a == "--agent=agy" || a == "-agent=agy"
		}) {
			_, _ = fmt.Fprintln(stdout, "{}")
		}
		return nil
	}

	req := hook.Request{
		Agent:   hook.Agent(*agent),
		Event:   hook.Event(*event),
		RepoDir: *repoDir,
	}

	// Hook discipline: never block or fail the agent harness; diagnostics go to stderr.
	if err := hook.Handle(hookCtx, req); err != nil {
		_, _ = fmt.Fprintf(stderr, "rexlens hook warning: %v\n", err)
	}
	if req.Agent == hook.AgentAgy {
		// agy expects valid JSON on stdout from lifecycle hooks.
		_, _ = fmt.Fprintln(stdout, "{}")
	}

	return nil
}

func runInstall(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("install", stderr)
	agent := fs.String("agent", "all", "agent to configure: agy|claude|codex|all")
	repoDir := fs.String("repo", ".", "path to git repository")
	dryRun := fs.Bool("dry-run", false, "preview files to be modified without writing")
	uninstall := fs.Bool("uninstall", false, "remove rexlens hooks without affecting other settings")
	binFlag := fs.String("bin", "", "override binary path recorded in hook commands")

	if help, err := parseSubcmdFlags(fs, args, true); help || err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional argument(s) for install: %s", strings.Join(fs.Args(), " "))
	}

	resolvedRepo := snapshot.ResolveRepoRoot(ctx, *repoDir)
	exePath := strings.TrimSpace(*binFlag)
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			exePath = "rexlens"
		}
		tmpDir := filepath.Clean(os.TempDir())
		if !*uninstall && (strings.Contains(exePath, "go-build") || strings.HasPrefix(filepath.Clean(exePath), tmpDir+string(filepath.Separator))) {
			_, _ = fmt.Fprintf(stderr, "rexlens install warning: binary path %q looks ephemeral; pass --bin or run `make install` first\n", exePath)
		}
	}

	targets := []hook.Agent{hook.Agent(*agent)}
	if *agent == "all" {
		targets = hook.AllAgents
	}
	op, verb := hook.Install, "installing"
	if *uninstall {
		op, verb = hook.Uninstall, "uninstalling"
	}

	results := make([]hook.InstallResult, 0, len(targets))
	for _, a := range targets {
		res, err := op(hook.InstallOptions{
			RepoDir:    resolvedRepo,
			Agent:      a,
			BinaryPath: exePath,
			DryRun:     *dryRun,
		})
		if err != nil {
			return fmt.Errorf("%s %s hooks: %w", verb, a, err)
		}
		results = append(results, res)
	}

	return writeJSON(stdout, results)
}

func runComment(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printCommentUsage(stderr)
		return errors.New("comment requires a subcommand: add or list")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "help", "-h", "--help":
		printCommentUsage(stdout)
		return nil
	case "add":
		return runCommentAdd(ctx, rest, stdout, stderr)
	case "list":
		return runCommentList(ctx, rest, stdout, stderr)
	default:
		printCommentUsage(stderr)
		return fmt.Errorf("unknown comment subcommand: %q (use add or list)", sub)
	}
}

func runCommentAdd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("comment add", stderr)
	repoDir := fs.String("repo", ".", "path to git repository")
	pathFlag := fs.String("path", "", "repository-relative file path (omit for general comment)")
	lineFlag := fs.Int("line", 0, "1-based start line number (requires --path)")
	endLineFlag := fs.Int("end-line", 0, "1-based end line number (defaults to --line)")
	sideFlag := fs.String("side", string(comments.SideNew), "diff side: new|old")
	authorFlag := fs.String("author", "agent", "comment author id (e.g. agy, claude, codex, human)")
	kindFlag := fs.String("kind", "", "comment kind: note|issue|question|suggestion|nit (defaults to note for agents, issue for human)")
	bodyFlag := fs.String("body", "", "comment body text (or pass as positional args)")
	snippetFlag := fs.String("snippet", "", "optional code snippet override for anchoring")

	// Use strict flag parsing so positional body text containing '-' tokens (e.g. "-1", "->", "--flag")
	// is never mistaken for CLI flags.
	if help, err := parseSubcmdFlags(fs, args, false); help || err != nil {
		return err
	}

	if *bodyFlag != "" && fs.NArg() > 0 {
		return errors.New("cannot combine --body with positional comment text")
	}
	body := strings.TrimSpace(*bodyFlag)
	if body == "" {
		body = strings.TrimSpace(strings.Join(fs.Args(), " "))
	}
	if body == "" {
		return errors.New("comment body is required (pass --body or positional text)")
	}

	side, ok := comments.ParseSide(*sideFlag)
	if !ok {
		return fmt.Errorf("invalid --side %q: expected new or old", *sideFlag)
	}
	author := comments.NormalizeAuthor(*authorFlag)

	kind := comments.KindIssue
	if comments.IsAgentAuthor(author) {
		kind = comments.KindNote
	}
	if strings.TrimSpace(*kindFlag) != "" {
		parsedKind, kindOK := comments.ParseKind(*kindFlag)
		if !kindOK {
			return fmt.Errorf("invalid --kind %q: expected issue, question, suggestion, nit, or note", *kindFlag)
		}
		kind = parsedKind
	}

	startLine := *lineFlag
	endLine := *endLineFlag
	if startLine < 0 || endLine < 0 {
		return errors.New("--line and --end-line must be non-negative")
	}
	if endLine > 0 && startLine == 0 {
		return errors.New("--end-line requires --line > 0")
	}
	if startLine > 0 && endLine == 0 {
		endLine = startLine
	}
	if endLine < startLine {
		return fmt.Errorf("invalid line range: --end-line (%d) must be >= --line (%d)", endLine, startLine)
	}

	relPath := ""
	if trimmedPath := strings.TrimSpace(*pathFlag); trimmedPath == "" {
		if startLine > 0 || endLine > 0 {
			return errors.New("--line requires --path")
		}
	} else {
		local, err := snapshot.ValidateRelPath(trimmedPath)
		if err != nil {
			return fmt.Errorf("invalid --path %q: %w", trimmedPath, err)
		}
		relPath = filepath.ToSlash(local)
	}

	resolvedRepo := snapshot.ResolveRepoRoot(ctx, *repoDir)
	if strings.TrimSpace(os.Getenv("GIT_DIR")) == "" {
		if _, statErr := os.Stat(filepath.Join(resolvedRepo, ".git")); statErr != nil {
			return fmt.Errorf("%q is not a git repository", *repoDir)
		}
	}
	snippet := strings.TrimSuffix(strings.ReplaceAll(strings.ReplaceAll(*snippetFlag, "\r\n", "\n"), "\r", "\n"), "\n")
	if snippet == "" && relPath != "" && startLine > 0 && side == comments.SideNew {
		snippet = extractRepoSnippet(resolvedRepo, relPath, startLine, endLine)
	}
	contextHash := ""
	if snippet != "" {
		contextHash = comments.HashContext(snippet)
	}

	var created comments.Comment
	store := comments.NewStore(resolvedRepo)
	if err := store.Update(func(existing []comments.Comment) ([]comments.Comment, bool, error) {
		now := time.Now().UTC()
		baseID := fmt.Sprintf("c-%d", now.UnixNano())
		id := baseID
		used := make(map[string]bool, len(existing))
		for _, c := range existing {
			used[c.ID] = true
		}
		for suffix := 2; used[id]; suffix++ {
			id = fmt.Sprintf("%s-%d", baseID, suffix)
		}
		created = comments.Comment{
			ID:          id,
			Path:        relPath,
			Side:        side,
			StartLine:   startLine,
			EndLine:     endLine,
			Kind:        kind,
			Snippet:     snippet,
			ContextHash: contextHash,
			Body:        body,
			Status:      comments.StatusOpen,
			Author:      author,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		return append(existing, created), true, nil
	}); err != nil {
		return err
	}

	return writeJSON(stdout, created)
}

func extractRepoSnippet(repoDir, relPath string, startLine, endLine int) string {
	const maxSnippetFileBytes = 2 * 1024 * 1024
	data, truncated, err := snapshot.ReadRepoFileLimited(repoDir, relPath, maxSnippetFileBytes)
	if err != nil || truncated || len(data) == 0 {
		return ""
	}
	if bytes.IndexByte(data[:min(len(data), 8192)], 0) >= 0 {
		return ""
	}
	text := strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	lines := strings.Split(text, "\n")
	if startLine < 1 || endLine < startLine || endLine > len(lines) {
		return ""
	}
	return strings.Join(lines[startLine-1:endLine], "\n")
}

func runCommentList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("comment list", stderr)
	repoDir := fs.String("repo", ".", "path to git repository")
	statusFlag := fs.String("status", "", "filter by status: open|sent|resolved|stale")
	authorFlag := fs.String("author", "", "filter by normalized author id")
	pathFlag := fs.String("path", "", "filter by repository-relative file path")

	if help, err := parseSubcmdFlags(fs, args, true); help || err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected positional argument(s) for comment list: %s", strings.Join(fs.Args(), " "))
	}

	var filterStatus comments.Status
	if strings.TrimSpace(*statusFlag) != "" {
		st, ok := comments.ParseStatus(*statusFlag)
		if !ok {
			return fmt.Errorf("invalid --status %q: expected open, sent, resolved, or stale", *statusFlag)
		}
		filterStatus = st
	}

	filterAuthor := ""
	if strings.TrimSpace(*authorFlag) != "" {
		filterAuthor = comments.NormalizeAuthor(*authorFlag)
	}

	filterPath := ""
	if strings.TrimSpace(*pathFlag) != "" {
		local, err := snapshot.ValidateRelPath(strings.TrimSpace(*pathFlag))
		if err != nil {
			return fmt.Errorf("invalid --path %q: %w", *pathFlag, err)
		}
		filterPath = filepath.ToSlash(local)
	}

	resolvedRepo := snapshot.ResolveRepoRoot(ctx, *repoDir)
	all, err := comments.NewStore(resolvedRepo).Load()
	if err != nil {
		return err
	}

	filtered := make([]comments.Comment, 0, len(all))
	for _, c := range all {
		if filterStatus != "" && c.Status != filterStatus {
			continue
		}
		if filterAuthor != "" && c.AuthorLabel() != filterAuthor {
			continue
		}
		if filterPath != "" && c.Path != filterPath {
			continue
		}
		filtered = append(filtered, c)
	}
	return writeJSON(stdout, filtered)
}

func printCommentUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  rexlens comment add   [--repo PATH] [--path RELPATH] [--line N] [--end-line M] [--side new|old] [--author NAME] [--kind note|issue|question|suggestion|nit] [--snippet CODE] (--body TEXT | TEXT...)")
	_, _ = fmt.Fprintln(w, "  rexlens comment list  [--repo PATH] [--status open|sent|resolved|stale] [--author NAME] [--path RELPATH]")
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("encoding json: %w", err)
	}
	return nil
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "rexlens - Rex translucent Diff viewer & Agent review sidebar")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  rexlens [ui]     [--scope last-turn|uncommitted|branch|commit] [--changes all|staged|unstaged] [--base REF] [--tree left|right] [--tree-mode all|changed] [--stdout-comments] [--export-format markdown|json] [--export-file PATH] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens diff     [<range> | <base> <head> | -] [--stdout-comments] [--export-format markdown|json] [--export-file PATH] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens review   <file> [--stdout-comments] [--export-format markdown|json] [--export-file PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens hook     --agent agy|claude|codex --event turn-start|turn-end [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens install  --agent agy|claude|codex|all [--dry-run] [--uninstall] [--bin PATH] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens comment  add|list [--repo PATH] ...")
	_, _ = fmt.Fprintln(w, "  rexlens version")
}
