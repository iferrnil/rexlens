package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lang/rexlens/internal/snapshot"
	"github.com/lang/rexlens/internal/tui"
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

func TestRunInstallUninstallAndBinFlag(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"install", "--agent", "agy", "--bin", "/opt/bin/rexlens", "--repo", repo}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("install failed: %v (stderr=%s)", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), ".agents/hooks.json") {
		t.Fatalf("expected install output to mention .agents/hooks.json, got %s", stdout.String())
	}
	raw, err := os.ReadFile(filepath.Join(repo, ".agents", "hooks.json"))
	if err != nil {
		t.Fatalf("reading agy hooks.json: %v", err)
	}
	if !strings.Contains(string(raw), "/opt/bin/rexlens hook --agent agy --event turn-start") {
		t.Fatalf("expected --bin path recorded in hooks.json, got:\n%s", string(raw))
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{"install", "--agent", "agy", "--uninstall", "--repo", repo}, &stdout, &stderr); err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".agents", "hooks.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected .agents/hooks.json removed on uninstall, got err=%v", statErr)
	}
}

func TestRunUIValidatesFlags(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"ui", "--scope", "bogus"},
		{"ui", "--tree", "top"},
		{"ui", "--tree-mode", "none"},
		{"ui", "--stdout-comments", "--export-format", "xml"},
		{"diff", "--export-file", "/tmp/out.txt", "--export-format", "yaml"},
	} {
		var stdout, stderr bytes.Buffer
		err := run(context.Background(), args, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "invalid --") {
			t.Fatalf("expected invalid flag error for %v, got %v", args, err)
		}
	}
}

func TestRunDiffAndBaseAndExportRouting(t *testing.T) {
	t.Parallel()

	stubTTY := func(_, _ bool, stderr io.Writer) (io.Reader, io.Writer, func(), error) {
		return nil, stderr, func() {}, nil
	}

	// 1. --base auto-selects ScopeBranch when --scope is omitted.
	var captured tui.Options
	fakeRun := func(_ context.Context, opts tui.Options) error {
		captured = opts
		return nil
	}
	var stdout, stderr bytes.Buffer
	if err := runWithDeps(context.Background(), []string{"ui", "--base", "develop"}, nil, &stdout, &stderr, fakeRun, stubTTY); err != nil {
		t.Fatalf("ui --base develop failed: %v", err)
	}
	if captured.Scope != snapshot.ScopeBranch || captured.BranchBase != "develop" {
		t.Fatalf("expected ScopeBranch + BranchBase=develop, got scope=%s base=%q", captured.Scope, captured.BranchBase)
	}

	// 2. `rexlens diff main..HEAD` sets DiffRange and export flags.
	stdout.Reset()
	stderr.Reset()
	captured = tui.Options{}
	if err := runWithDeps(
		context.Background(),
		[]string{"diff", "main..HEAD", "--stdout-comments", "--export-format", "json"},
		nil, &stdout, &stderr, fakeRun, stubTTY,
	); err != nil {
		t.Fatalf("diff main..HEAD failed: %v", err)
	}
	if captured.DiffRange != "main..HEAD" || captured.ExportCommentsFormat != "json" || captured.ExportCommentsOut != &stdout {
		t.Fatalf("unexpected options from diff range: %+v", captured)
	}

	// 3. Implicit piped unified diff on stdin routes straight to StdinSummary.
	rawPatch := `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -1 +1 @@
-old
+new
`
	captured = tui.Options{}
	var ttyNeedIn, ttyNeedOut bool
	spyTTY := func(needIn, needOut bool, stderr io.Writer) (io.Reader, io.Writer, func(), error) {
		ttyNeedIn = needIn
		ttyNeedOut = needOut
		return strings.NewReader(""), stderr, func() {}, nil
	}
	if err := runWithDeps(
		context.Background(),
		[]string{"--stdout-comments"},
		strings.NewReader(rawPatch), &stdout, &stderr, fakeRun, spyTTY,
	); err != nil {
		t.Fatalf("implicit piped diff failed: %v", err)
	}
	if captured.StdinSummary == nil || captured.StdinSummary.TotalFiles != 1 || captured.StdinSummary.Files[0].Path != "main.go" {
		t.Fatalf("expected parsed StdinSummary with main.go, got %+v", captured.StdinSummary)
	}
	if !ttyNeedIn || !ttyNeedOut {
		t.Fatalf("expected TTY input and output requested when stdin piped and --stdout-comments set, got in=%v out=%v", ttyNeedIn, ttyNeedOut)
	}
}

func TestRunSubcommandsRejectUnexpectedPositionalArgs(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()

	// `rexlens install agy --dry-run` must NOT silently ignore --dry-run and write hooks for all agents.
	for _, args := range [][]string{
		{"install", "agy", "--dry-run", "--repo", repo},
		{"install", "claude", "--uninstall", "--repo", repo},
	} {
		var stdout, stderr bytes.Buffer
		err := run(context.Background(), args, &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "unexpected positional") {
			t.Fatalf("expected unexpected positional error for %v, got %v", args, err)
		}
	}
	for _, rel := range []string{".agents/hooks.json", ".claude/settings.local.json", ".codex/hooks.json"} {
		if _, statErr := os.Stat(filepath.Join(repo, rel)); !os.IsNotExist(statErr) {
			t.Fatalf("expected no hook file written at %s on invalid install args, statErr=%v", rel, statErr)
		}
	}

	// `ui`, `review`, and implicit piped diff reject extra positional arguments.
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"ui", "main..HEAD"}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "unexpected positional") {
		t.Fatalf("expected ui positional arg error, got %v", err)
	}
	if err := run(context.Background(), []string{"review", "a.go", "b.go"}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "single file path") {
		t.Fatalf("expected review extra arg error, got %v", err)
	}

	stubTTY := func(_, _ bool, stderr io.Writer) (io.Reader, io.Writer, func(), error) {
		return nil, stderr, func() {}, nil
	}
	noopUI := func(_ context.Context, _ tui.Options) error { return nil }
	rawPatch := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-a\n+b\n"
	if err := runWithDeps(
		context.Background(),
		[]string{"--tree", "left", "extra-arg"},
		strings.NewReader(rawPatch), &stdout, &stderr, noopUI, stubTTY,
	); err == nil || !strings.Contains(err.Error(), "unexpected positional") {
		t.Fatalf("expected piped diff extra arg error, got %v", err)
	}
}

func TestReadBoundedDiffStreamSetsTruncatedWhenOverLimit(t *testing.T) {
	t.Parallel()

	rawPatch := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n"

	summary, ok, err := readBoundedDiffStreamWithLimit(strings.NewReader(rawPatch), false, int64(len(rawPatch)))
	if err != nil || !ok || summary.Truncated {
		t.Fatalf("expected exact-limit diff not truncated, got ok=%v truncated=%v err=%v", ok, summary != nil && summary.Truncated, err)
	}

	truncSummary, ok, err := readBoundedDiffStreamWithLimit(strings.NewReader(rawPatch), false, int64(len(rawPatch)-1))
	if err != nil || !ok || !truncSummary.Truncated {
		t.Fatalf("expected over-limit diff marked Truncated=true, got ok=%v truncated=%v err=%v", ok, truncSummary != nil && truncSummary.Truncated, err)
	}
}
