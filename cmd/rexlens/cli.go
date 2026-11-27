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
	"strings"
	"time"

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
	if len(args) == 0 {
		if preloaded, ok, err := tryReadImplicitPipedDiff(stdin); err != nil {
			return err
		} else if ok {
			return runDiffWithSummary(ctx, nil, preloaded, stdin, stdout, stderr, launchUI, openTTY)
		}
		return runUI(ctx, nil, stdout, stderr, launchUI, openTTY)
	}

	subcmd := args[0]
	rest := args[1:]

	switch subcmd {
	case "ui":
		return runUI(ctx, rest, stdout, stderr, launchUI, openTTY)
	case "diff":
		return runDiff(ctx, rest, stdin, stdout, stderr, launchUI, openTTY)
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
	default:
		if strings.HasPrefix(subcmd, "-") {
			if preloaded, ok, err := tryReadImplicitPipedDiff(stdin); err != nil {
				return err
			} else if ok {
				return runDiffWithSummary(ctx, args, preloaded, stdin, stdout, stderr, launchUI, openTTY)
			}
			return runUI(ctx, args, stdout, stderr, launchUI, openTTY)
		}
		printUsage(stderr)
		return fmt.Errorf("%w: %q", errUnknownCommand, subcmd)
	}
}

func bindThemeFlags(fs *flag.FlagSet) *tui.ThemeConfig {
	cfg := &tui.ThemeConfig{}
	fs.StringVar(&cfg.DiffTheme, "diff-theme", os.Getenv("REXLENS_DIFF_THEME"), "diff color preset: github|catppuccin|tokyo|nord|minimal")
	fs.StringVar(&cfg.Colors.AddLine, "add-line-bg", "", "hex background for added lines (or \"none\")")
	fs.StringVar(&cfg.Colors.AddWord, "add-word-bg", "", "hex background for added words (or \"none\")")
	fs.StringVar(&cfg.Colors.AddGutter, "add-gutter-bg", "", "hex background for added line gutter (or \"none\")")
	fs.StringVar(&cfg.Colors.AddSign, "add-sign-fg", "", "hex foreground for '+' marker")
	fs.StringVar(&cfg.Colors.DelLine, "del-line-bg", "", "hex background for deleted lines (or \"none\")")
	fs.StringVar(&cfg.Colors.DelWord, "del-word-bg", "", "hex background for deleted words (or \"none\")")
	fs.StringVar(&cfg.Colors.DelGutter, "del-gutter-bg", "", "hex background for deleted line gutter (or \"none\")")
	fs.StringVar(&cfg.Colors.DelSign, "del-sign-fg", "", "hex foreground for '-' marker")
	fs.StringVar(&cfg.Colors.VisualBg, "visual-bg", "", "hex background for multi-line visual selection")
	return cfg
}

type watchFlagOverrides struct {
	liveWatch  bool
	debounceMs int
}

func bindWatchFlags(fs *flag.FlagSet) *watchFlagOverrides {
	w := &watchFlagOverrides{liveWatch: true}
	fs.BoolVar(&w.liveWatch, "live-watch", true, "enable real-time filesystem watching for live pane updates")
	fs.IntVar(&w.debounceMs, "watch-debounce", 0, "filesystem watcher debounce window in milliseconds (default 200)")
	return w
}

func resolveWatchConfig(fs *flag.FlagSet, base tui.WatchConfig, ov *watchFlagOverrides) tui.WatchConfig {
	cfg := base
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "live-watch":
			cfg.LiveWatch = ov.liveWatch
		case "watch-debounce":
			if ov.debounceMs > 0 {
				cfg.DebounceMs = ov.debounceMs
			}
		}
	})
	return tui.NormalizeWatchConfig(cfg)
}

type exportFlagConfig struct {
	stdoutComments bool
	exportFormat   string
	exportFile     string
}

func bindExportFlags(fs *flag.FlagSet) *exportFlagConfig {
	cfg := &exportFlagConfig{}
	fs.BoolVar(&cfg.stdoutComments, "stdout-comments", false, "export open review comments to stdout on exit (q)")
	fs.StringVar(&cfg.exportFormat, "export-format", "markdown", "export format for --stdout-comments/--export-file: markdown|json")
	fs.StringVar(&cfg.exportFile, "export-file", "", "optional file path to write open review comments on exit")
	return cfg
}

func resolveExportConfig(cfg *exportFlagConfig, stdout io.Writer) (format string, out io.Writer, filePath string, err error) {
	if cfg == nil {
		return "", nil, "", nil
	}
	trimmedFile := strings.TrimSpace(cfg.exportFile)
	if !cfg.stdoutComments && trimmedFile == "" {
		return "", nil, "", nil
	}
	fmtNorm := strings.ToLower(strings.TrimSpace(cfg.exportFormat))
	if fmtNorm == "" {
		fmtNorm = "markdown"
	}
	switch fmtNorm {
	case "markdown", "json":
	default:
		return "", nil, "", fmt.Errorf("invalid --export-format %q (expected: markdown|json)", cfg.exportFormat)
	}
	if cfg.stdoutComments {
		out = stdout
	}
	return fmtNorm, out, trimmedFile, nil
}

type sourcePaneFlags struct {
	sourceSession  string
	sourceBlock    string
	sourceTmuxPane string
	keybindings    string
}

func bindSourceAndKeysFlags(fs *flag.FlagSet) *sourcePaneFlags {
	s := &sourcePaneFlags{}
	fs.StringVar(&s.sourceSession, "source-session", os.Getenv("REXLENS_SOURCE_SESSION"), "Rex session ID of the invoking pane")
	fs.StringVar(&s.sourceBlock, "source-block", os.Getenv("REXLENS_SOURCE_BLOCK"), "Rex block ID of the invoking pane")
	fs.StringVar(&s.sourceTmuxPane, "source-tmux-pane", os.Getenv("REXLENS_SOURCE_TMUX_PANE"), "tmux pane ID of the invoking pane")
	fs.StringVar(&s.keybindings, "keybindings", "", "optional JSON object overriding TUI keybindings")
	return s
}

func resolveKeyBindings(userCfg tui.UserConfig, rawCLI string) (tui.KeyBindingsConfig, error) {
	kb := userCfg.KeyBindings
	if strings.TrimSpace(rawCLI) == "" {
		return kb, nil
	}
	overrideKeys, err := tui.ParseKeyBindingsJSON(rawCLI)
	if err != nil {
		return tui.KeyBindingsConfig{}, err
	}
	return tui.MergeKeyBindingsConfig(kb, overrideKeys), nil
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
	data, err := io.ReadAll(io.LimitReader(r, maxStdinDiffBytes+1))
	if err != nil {
		return nil, false, fmt.Errorf("reading stdin diff: %w", err)
	}
	if allowEmpty && len(bytes.TrimSpace(data)) == 0 {
		return nil, false, nil
	}
	if len(data) > maxStdinDiffBytes {
		data = data[:maxStdinDiffBytes]
	}
	summary, err := snapshot.ParseDiffStream(bytes.NewReader(data), "stdin")
	if err != nil {
		return nil, false, err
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

type commonTUIFlags struct {
	repoDir     *string
	treeSide    *string
	iconsFlag   *string
	srcFlags    *sourcePaneFlags
	cliTheme    *tui.ThemeConfig
	cliWatch    *watchFlagOverrides
	exportFlags *exportFlagConfig
}

func bindCommonTUIFlags(fs *flag.FlagSet, includeWatch, includeTree bool) *commonTUIFlags {
	c := &commonTUIFlags{
		srcFlags:    bindSourceAndKeysFlags(fs),
		cliTheme:    bindThemeFlags(fs),
		exportFlags: bindExportFlags(fs),
	}
	if includeTree {
		c.repoDir = fs.String("repo", ".", "path to git repository")
		c.treeSide = fs.String("tree", string(tui.TreeRight), "file tree position: left|right")
		c.iconsFlag = fs.String("icons", os.Getenv("REXLENS_ICONS"), "sidebar icon style: unicode|nerd|none")
	}
	if includeWatch {
		c.cliWatch = bindWatchFlags(fs)
	}
	return c
}

type resolvedExport struct {
	format   string
	out      io.Writer
	filePath string
}

func (c *commonTUIFlags) validateAndExport(stdout io.Writer) (resolvedExport, error) {
	if c.treeSide != nil {
		switch tui.TreeSide(*c.treeSide) {
		case tui.TreeLeft, tui.TreeRight:
		default:
			return resolvedExport{}, fmt.Errorf("invalid --tree %q (expected: left|right)", *c.treeSide)
		}
	}
	exportFmt, exportOut, exportFile, err := resolveExportConfig(c.exportFlags, stdout)
	if err != nil {
		return resolvedExport{}, err
	}
	return resolvedExport{format: exportFmt, out: exportOut, filePath: exportFile}, nil
}

func (c *commonTUIFlags) prepareOptions(fs *flag.FlagSet, exp resolvedExport, stdout, stderr io.Writer, openTTY ttyOpener, needTTYIn bool) (tui.Options, func(), error) {
	userCfg := tui.LoadUserConfig()

	var iconMode string
	if c.iconsFlag != nil {
		iconMode = userCfg.Icons
		if v := strings.TrimSpace(*c.iconsFlag); v != "" {
			iconMode = v
		}
		iconMode = tui.NormalizeIconMode(iconMode)
	}

	keyBindings, err := resolveKeyBindings(userCfg, c.srcFlags.keybindings)
	if err != nil {
		return tui.Options{}, func() {}, err
	}

	needTTYOut := exp.out != nil || needTTYIn || (exp.format != "" && !isStdoutTTY(stdout))
	ttyIn, ttyOut, closeTTY, err := openTTY(needTTYIn, needTTYOut, stderr)
	if err != nil {
		return tui.Options{}, func() {}, err
	}

	opts := tui.Options{
		Icons:                iconMode,
		SourceSession:        c.srcFlags.sourceSession,
		SourceBlock:          c.srcFlags.sourceBlock,
		SourceTmuxPane:       c.srcFlags.sourceTmuxPane,
		ExportCommentsFormat: exp.format,
		ExportCommentsOut:    exp.out,
		ExportCommentsFile:   exp.filePath,
		TTYInput:             ttyIn,
		TTYOutput:            ttyOut,
		Theme:                tui.MergeThemeConfig(userCfg.Theme(), *c.cliTheme),
		KeyBindings:          keyBindings,
	}
	if c.repoDir != nil {
		opts.RepoDir = *c.repoDir
	}
	if c.treeSide != nil {
		opts.TreeSide = tui.TreeSide(*c.treeSide)
	}
	if c.cliWatch != nil {
		opts.Watch = resolveWatchConfig(fs, userCfg.Watch(), c.cliWatch)
	}
	return opts, closeTTY, nil
}

func runUI(ctx context.Context, args []string, stdout, stderr io.Writer, launchUI uiRunner, openTTY ttyOpener) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)

	scope := fs.String("scope", string(snapshot.ScopeUncommitted), "diff scope: last-turn|uncommitted|branch|commit")
	baseRef := fs.String("base", "", "override base git ref for branch diff (e.g. develop, origin/main)")
	treeMode := fs.String("tree-mode", "all", "file tree content: all|changed")
	common := bindCommonTUIFlags(fs, true, true)

	if err := parseFlagsFlexible(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parsing ui flags: %w", err)
	}

	scopeExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "scope" {
			scopeExplicit = true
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
	exp, err := common.validateAndExport(stdout)
	if err != nil {
		return err
	}
	switch *treeMode {
	case "all", "changed":
	default:
		return fmt.Errorf("invalid --tree-mode %q (expected: all|changed)", *treeMode)
	}

	opts, closeTTY, err := common.prepareOptions(fs, exp, stdout, stderr, openTTY, false)
	if err != nil {
		return err
	}
	defer closeTTY()

	opts.Scope = snapshot.Scope(*scope)
	opts.BranchBase = strings.TrimSpace(*baseRef)
	opts.TreeMode = *treeMode
	return launchUI(ctx, opts)
}

func runDiff(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, launchUI uiRunner, openTTY ttyOpener) error {
	return runDiffWithSummary(ctx, args, nil, stdin, stdout, stderr, launchUI, openTTY)
}

func runDiffWithSummary(ctx context.Context, args []string, preloaded *snapshot.DiffSummary, stdin io.Reader, stdout, stderr io.Writer, launchUI uiRunner, openTTY ttyOpener) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)

	common := bindCommonTUIFlags(fs, false, true)

	if err := parseFlagsFlexible(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parsing diff flags: %w", err)
	}

	exp, err := common.validateAndExport(stdout)
	if err != nil {
		return err
	}

	var diffRange string
	stdinSummary := preloaded
	consumedStdin := preloaded != nil

	if stdinSummary == nil {
		pos := fs.Args()
		switch len(pos) {
		case 0:
			if !isPipedInput(stdin) {
				return errors.New("diff requires a git range (e.g. rexlens diff main..HEAD) or piped unified diff on stdin")
			}
			stdinSummary, err = readDiffFromStdin(stdin)
			if err != nil {
				return err
			}
			consumedStdin = true
		case 1:
			if pos[0] == "-" {
				stdinSummary, err = readDiffFromStdin(stdin)
				if err != nil {
					return err
				}
				consumedStdin = true
			} else {
				diffRange = pos[0]
			}
		case 2:
			diffRange = pos[0] + ".." + pos[1]
		default:
			return errors.New("too many arguments for diff (expected [range | base head | -])")
		}
	}

	opts, closeTTY, err := common.prepareOptions(fs, exp, stdout, stderr, openTTY, consumedStdin)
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
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(stderr)

	common := bindCommonTUIFlags(fs, true, false)

	if err := parseFlagsFlexible(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parsing review flags: %w", err)
	}
	if fs.NArg() < 1 {
		return errors.New("review requires a file path: rexlens review <file>")
	}

	exp, err := common.validateAndExport(stdout)
	if err != nil {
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

	opts, closeTTY, err := common.prepareOptions(fs, exp, stdout, stderr, openTTY, false)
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
	hookCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(stderr)

	agent := fs.String("agent", "", "agent id: agy|claude|codex")
	event := fs.String("event", "", "hook event: turn-start|turn-end")
	repoDir := fs.String("repo", ".", "path to git repository")

	if err := fs.Parse(args); err != nil {
		_, _ = fmt.Fprintf(stderr, "rexlens hook flag warning: %v\n", err)
		for i, a := range args {
			if a == "agy" || a == "--agent=agy" || (a == "--agent" && i+1 < len(args) && args[i+1] == "agy") {
				_, _ = fmt.Fprintln(stdout, "{}")
				break
			}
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
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)

	agent := fs.String("agent", "all", "agent to configure: agy|claude|codex|all")
	repoDir := fs.String("repo", ".", "path to git repository")
	dryRun := fs.Bool("dry-run", false, "preview files to be modified without writing")
	uninstall := fs.Bool("uninstall", false, "remove rexlens hooks without affecting other settings")
	binFlag := fs.String("bin", "", "override binary path recorded in hook commands")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parsing install flags: %w", err)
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

	var targets []hook.Agent
	if *agent == "all" {
		targets = []hook.Agent{hook.AgentAgy, hook.AgentClaude, hook.AgentCodex}
	} else {
		targets = []hook.Agent{hook.Agent(*agent)}
	}

	results := make([]hook.InstallResult, 0, len(targets))
	for _, a := range targets {
		opts := hook.InstallOptions{
			RepoDir:    resolvedRepo,
			Agent:      a,
			BinaryPath: exePath,
			DryRun:     *dryRun,
		}
		var (
			res hook.InstallResult
			err error
		)
		if *uninstall {
			res, err = hook.Uninstall(opts)
			if err != nil {
				return fmt.Errorf("uninstalling %s hooks: %w", a, err)
			}
		} else {
			res, err = hook.Install(opts)
			if err != nil {
				return fmt.Errorf("installing %s hooks: %w", a, err)
			}
		}
		results = append(results, res)
	}

	return writeJSON(stdout, results)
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
	_, _ = fmt.Fprintln(w, "  rexlens [ui]     [--scope last-turn|uncommitted|branch|commit] [--base REF] [--tree left|right] [--tree-mode all|changed] [--stdout-comments] [--export-format markdown|json] [--export-file PATH] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens diff     [<range> | <base> <head> | -] [--stdout-comments] [--export-format markdown|json] [--export-file PATH] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens review   <file> [--stdout-comments] [--export-format markdown|json] [--export-file PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens hook     --agent agy|claude|codex --event turn-start|turn-end [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens install  --agent agy|claude|codex|all [--dry-run] [--uninstall] [--bin PATH] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexlens version")
}
