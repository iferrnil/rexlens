package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunVersion(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"version"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}

	if got := strings.TrimSpace(stdout.String()); got != version {
		t.Fatalf("expected version %q, got %q", version, got)
	}
}

func TestRunUnknownCommand(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"does-not-exist"}, &stdout, &stderr)
	if !errors.Is(err, errUnknownCommand) {
		t.Fatalf("expected errUnknownCommand, got %v", err)
	}
}

func TestRunReviewMissingFileArgReturnsError(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"review"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "requires a file path") {
		t.Fatalf("expected missing file path error, got %v", err)
	}
}

func TestSubcommandHelpAndFlagPrefixedUI(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"ui", "--help"},
		{"review", "--help"},
		{"install", "--help"},
	} {
		var stdout, stderr bytes.Buffer
		if err := run(context.Background(), args, &stdout, &stderr); err != nil {
			t.Fatalf("expected %v to return nil error on --help, got %v", args, err)
		}
	}

	// Passing flags directly without explicit "ui" subcommand routes to runUI instead of unknown command.
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"--help"}, &stdout, &stderr); err != nil {
		t.Fatalf("expected --help to return nil, got %v", err)
	}
	err := run(context.Background(), []string{"--unknown-flag-for-ui"}, &stdout, &stderr)
	if err == nil || errors.Is(err, errUnknownCommand) || !strings.Contains(err.Error(), "parsing ui flags") {
		t.Fatalf("expected flag-prefixed arg to route to runUI flag parser, got %v", err)
	}
}
