package main

import (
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

	"github.com/lang/rexeditor/internal/hook"
	"github.com/lang/rexeditor/internal/snapshot"
	"github.com/lang/rexeditor/internal/tui"
)

var errUnknownCommand = errors.New("unknown command")

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return runUI(ctx, nil, stderr)
	}

	subcmd := args[0]
	rest := args[1:]

	switch subcmd {
	case "ui":
		return runUI(ctx, rest, stderr)
	case "review":
		return runReview(ctx, rest, stderr)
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
			return runUI(ctx, args, stderr)
		}
		printUsage(stderr)
		return fmt.Errorf("%w: %q", errUnknownCommand, subcmd)
	}
}

func bindThemeFlags(fs *flag.FlagSet) *tui.ThemeConfig {
	cfg := &tui.ThemeConfig{}
	fs.StringVar(&cfg.DiffTheme, "diff-theme", os.Getenv("REXEDITOR_DIFF_THEME"), "diff color preset: github|catppuccin|tokyo|nord|minimal")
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

func runUI(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)

	scope := fs.String("scope", string(snapshot.ScopeUncommitted), "diff scope: last-turn|uncommitted|branch")
	repoDir := fs.String("repo", ".", "path to git repository")
	treeSide := fs.String("tree", string(tui.TreeRight), "file tree position: left|right")
	treeMode := fs.String("tree-mode", "all", "file tree content: all|changed")
	iconsFlag := fs.String("icons", os.Getenv("REXEDITOR_ICONS"), "sidebar icon style: unicode|nerd|none")
	sourceSession := fs.String("source-session", os.Getenv("REXEDITOR_SOURCE_SESSION"), "Rex session ID of the invoking pane")
	sourceBlock := fs.String("source-block", os.Getenv("REXEDITOR_SOURCE_BLOCK"), "Rex block ID of the invoking pane")
	sourceTmuxPane := fs.String("source-tmux-pane", os.Getenv("REXEDITOR_SOURCE_TMUX_PANE"), "tmux pane ID of the invoking pane")
	cliTheme := bindThemeFlags(fs)
	cliWatch := bindWatchFlags(fs)
	cliKeys := fs.String("keybindings", "", "optional JSON object overriding TUI keybindings")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parsing ui flags: %w", err)
	}

	userCfg := tui.LoadUserConfig()
	iconMode := userCfg.Icons
	if v := strings.TrimSpace(*iconsFlag); v != "" {
		iconMode = v
	}
	iconMode = tui.NormalizeIconMode(iconMode)

	keyBindings := userCfg.KeyBindings
	if strings.TrimSpace(*cliKeys) != "" {
		overrideKeys, err := tui.ParseKeyBindingsJSON(*cliKeys)
		if err != nil {
			return err
		}
		keyBindings = tui.MergeKeyBindingsConfig(keyBindings, overrideKeys)
	}

	return tui.Run(ctx, tui.Options{
		RepoDir:        *repoDir,
		Scope:          snapshot.Scope(*scope),
		TreeSide:       tui.TreeSide(*treeSide),
		TreeMode:       *treeMode,
		Icons:          iconMode,
		SourceSession:  *sourceSession,
		SourceBlock:    *sourceBlock,
		SourceTmuxPane: *sourceTmuxPane,
		Theme:          tui.MergeThemeConfig(userCfg.Theme(), *cliTheme),
		Watch:          resolveWatchConfig(fs, userCfg.Watch(), cliWatch),
		KeyBindings:    keyBindings,
	})
}

func runReview(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(stderr)

	sourceSession := fs.String("source-session", os.Getenv("REXEDITOR_SOURCE_SESSION"), "Rex session ID of the invoking pane")
	sourceBlock := fs.String("source-block", os.Getenv("REXEDITOR_SOURCE_BLOCK"), "Rex block ID of the invoking pane")
	sourceTmuxPane := fs.String("source-tmux-pane", os.Getenv("REXEDITOR_SOURCE_TMUX_PANE"), "tmux pane ID of the invoking pane")
	cliTheme := bindThemeFlags(fs)
	cliWatch := bindWatchFlags(fs)
	cliKeys := fs.String("keybindings", "", "optional JSON object overriding TUI keybindings")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parsing review flags: %w", err)
	}
	if fs.NArg() < 1 {
		return errors.New("review requires a file path: rexeditor review <file>")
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

	userCfg := tui.LoadUserConfig()
	keyBindings := userCfg.KeyBindings
	if strings.TrimSpace(*cliKeys) != "" {
		overrideKeys, err := tui.ParseKeyBindingsJSON(*cliKeys)
		if err != nil {
			return err
		}
		keyBindings = tui.MergeKeyBindingsConfig(keyBindings, overrideKeys)
	}

	opts := tui.Options{
		SourceSession:  *sourceSession,
		SourceBlock:    *sourceBlock,
		SourceTmuxPane: *sourceTmuxPane,
		Theme:          tui.MergeThemeConfig(userCfg.Theme(), *cliTheme),
		Watch:          resolveWatchConfig(fs, userCfg.Watch(), cliWatch),
		KeyBindings:    keyBindings,
	}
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

	return tui.Run(ctx, opts)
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
		_, _ = fmt.Fprintf(stderr, "rexeditor hook flag warning: %v\n", err)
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
		_, _ = fmt.Fprintf(stderr, "rexeditor hook warning: %v\n", err)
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

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parsing install flags: %w", err)
	}

	resolvedRepo := snapshot.ResolveRepoRoot(ctx, *repoDir)
	exePath, err := os.Executable()
	if err != nil {
		exePath = "rexeditor"
	}

	var targets []hook.Agent
	if *agent == "all" {
		targets = []hook.Agent{hook.AgentAgy, hook.AgentClaude, hook.AgentCodex}
	} else {
		targets = []hook.Agent{hook.Agent(*agent)}
	}

	results := make([]hook.InstallResult, 0, len(targets))
	for _, a := range targets {
		res, err := hook.Install(hook.InstallOptions{
			RepoDir:    resolvedRepo,
			Agent:      a,
			BinaryPath: exePath,
			DryRun:     *dryRun,
		})
		if err != nil {
			return fmt.Errorf("installing %s hooks: %w", a, err)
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
	_, _ = fmt.Fprintln(w, "rexeditor - Rex translucent Diff viewer & Agent review sidebar")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Usage:")
	_, _ = fmt.Fprintln(w, "  rexeditor [ui]     [--scope last-turn|uncommitted|branch] [--tree left|right] [--tree-mode all|changed] [--diff-theme github|catppuccin|tokyo|nord|minimal] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor review   <file>")
	_, _ = fmt.Fprintln(w, "  rexeditor hook     --agent agy|claude|codex --event turn-start|turn-end [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor install  --agent agy|claude|codex|all [--dry-run] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor version")
}
