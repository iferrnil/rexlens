package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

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
		return runHook(ctx, rest, stderr)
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

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parsing ui flags: %w", err)
	}

	return tui.Run(ctx, tui.Options{
		RepoDir: *repoDir,
		Scope:   snapshot.Scope(*scope),
	})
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

func runHook(ctx context.Context, args []string, stderr io.Writer) error {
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
	if err := hook.Handle(ctx, req); err != nil {
		_, _ = fmt.Fprintf(stderr, "rexeditor hook warning: %v\n", err)
	}

	return nil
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
	_, _ = fmt.Fprintln(w, "  rexeditor [ui]     [--scope last-turn|uncommitted|branch] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor diff     [--scope last-turn|uncommitted|branch] [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor comments [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor hook     --agent agy|claude|codex --event turn-start|turn-end|after-edit [--repo PATH]")
	_, _ = fmt.Fprintln(w, "  rexeditor version")
}
