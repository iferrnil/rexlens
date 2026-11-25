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

	"github.com/lang/rexeditor/internal/comments"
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
	case "diff":
		return runDiff(ctx, rest, stdout, stderr)
	case "comments":
		return runComments(rest, stdout, stderr)
	case "hook":
		return runHook(ctx, rest, stdout, stderr)
	case "install":
		return runInstall(rest, stdout, stderr)
	default:
		printUsage(stderr)
		return fmt.Errorf("%w: %q", errUnknownCommand, subcmd)
	}
}

func runUI(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)

	scope := fs.String("scope", string(snapshot.ScopeUncommitted), "diff scope: last-turn|uncommitted|branch")
	repoDir := fs.String("repo", ".", "path to git repository")
	treeSide := fs.String("tree", string(tui.TreeRight), "file tree position: left|right")
	treeMode := fs.String("tree-mode", "all", "file tree content: all|changed")
	sourceSession := fs.String("source-session", os.Getenv("REXEDITOR_SOURCE_SESSION"), "Rex session ID of the invoking pane")
	sourceBlock := fs.String("source-block", os.Getenv("REXEDITOR_SOURCE_BLOCK"), "Rex block ID of the invoking pane")
	sourceTmuxPane := fs.String("source-tmux-pane", os.Getenv("REXEDITOR_SOURCE_TMUX_PANE"), "tmux pane ID of the invoking pane")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing ui flags: %w", err)
	}

	return tui.Run(ctx, tui.Options{
		RepoDir:        *repoDir,
		Scope:          snapshot.Scope(*scope),
		TreeSide:       tui.TreeSide(*treeSide),
		TreeMode:       *treeMode,
		SourceSession:  *sourceSession,
		SourceBlock:    *sourceBlock,
		SourceTmuxPane: *sourceTmuxPane,
	})
}

func runReview(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(stderr)

	sourceSession := fs.String("source-session", os.Getenv("REXEDITOR_SOURCE_SESSION"), "Rex session ID of the invoking pane")
	sourceBlock := fs.String("source-block", os.Getenv("REXEDITOR_SOURCE_BLOCK"), "Rex block ID of the invoking pane")
	sourceTmuxPane := fs.String("source-tmux-pane", os.Getenv("REXEDITOR_SOURCE_TMUX_PANE"), "tmux pane ID of the invoking pane")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing review flags: %w", err)
	}
	if fs.NArg() < 1 {
		return errors.New("review requires a file path: rexeditor review <file>")
	}

	absFile, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return fmt.Errorf("resolving file path: %w", err)
	}
	info, err := os.Stat(absFile)
	if err != nil {
		return fmt.Errorf("stat %q: %w", absFile, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%q is a directory; pass a file path to review", absFile)
	}

	opts := tui.Options{
		SourceSession:  *sourceSession,
		SourceBlock:    *sourceBlock,
		SourceTmuxPane: *sourceTmuxPane,
	}
	fileDir := filepath.Dir(absFile)
	root := snapshot.ResolveRepoRoot(ctx, fileDir)
	rel, relErr := filepath.Rel(root, absFile)
	_, gitErr := os.Stat(filepath.Join(root, ".git"))

	if gitErr == nil && relErr == nil && !strings.HasPrefix(rel, "..") {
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

func runDiff(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)

	scope := fs.String("scope", string(snapshot.ScopeLastTurn), "diff scope: last-turn|uncommitted|branch")
	repoDir := fs.String("repo", ".", "path to git repository")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing diff flags: %w", err)
	}

	summary, err := snapshot.ComputeDiff(ctx, *repoDir, snapshot.Scope(*scope))
	if err != nil {
		return fmt.Errorf("computing diff: %w", err)
	}

	return writeJSON(stdout, summary)
}

func runComments(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("comments", flag.ContinueOnError)
	fs.SetOutput(stderr)

	repoDir := fs.String("repo", ".", "path to git repository")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing comments flags: %w", err)
	}

	store := comments.NewStore(*repoDir)
	list, err := store.Load()
	if err != nil {
		return fmt.Errorf("loading comments: %w", err)
	}

	return writeJSON(stdout, list)
}

func runHook(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(stderr)

	agent := fs.String("agent", "", "agent id: agy|claude|codex")
	event := fs.String("event", "", "hook event: turn-start|turn-end|after-edit")
	repoDir := fs.String("repo", ".", "path to git repository")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing hook flags: %w", err)
	}

	req := hook.Request{
		Agent:   hook.Agent(*agent),
		Event:   hook.Event(*event),
		RepoDir: *repoDir,
	}

	// Hook discipline: never block the agent harness; diagnostics go to stderr.
	res, err := hook.Handle(ctx, req)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "rexeditor hook warning: %v\n", err)
		if req.Agent == hook.AgentAgy {
			_, _ = fmt.Fprintln(stdout, "{}")
		}
		return nil
	}
	if req.Agent == hook.AgentAgy {
		// agy expects valid JSON on stdout from lifecycle hooks.
		_, _ = fmt.Fprintln(stdout, "{}")
		return nil
	}
	if res.Reminder != "" {
		_, _ = fmt.Fprintln(stdout, res.Reminder)
	}

	return nil
}

func runInstall(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	fs.SetOutput(stderr)

	agent := fs.String("agent", "all", "agent to configure: agy|claude|codex|all")
	repoDir := fs.String("repo", ".", "path to git repository")
	dryRun := fs.Bool("dry-run", false, "preview files to be modified without writing")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing install flags: %w", err)
	}

	exePath, err := os.Executable()
	if err != nil {
		exePath = "rexeditor"
	}

	targets := []hook.Agent{}
	if *agent == "all" {
		targets = []hook.Agent{hook.AgentAgy, hook.AgentClaude, hook.AgentCodex}
	} else {
		targets = []hook.Agent{hook.Agent(*agent)}
	}

	results := make([]hook.InstallResult, 0, len(targets))
	for _, a := range targets {
		res, err := hook.Install(hook.InstallOptions{
			RepoDir:    *repoDir,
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
	_, _ = fmt.Fprintln(w, "  rexeditor [ui]     [--scope last-turn|uncommitted|branch] [--tree left|right] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor review   <file> [--source-session ID] [--source-block ID]")
	_, _ = fmt.Fprintln(w, "  rexeditor diff     [--scope last-turn|uncommitted|branch] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor comments [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor hook     --agent agy|claude|codex --event turn-start|turn-end|after-edit [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor install  --agent agy|claude|codex|all [--dry-run] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor version")
}
