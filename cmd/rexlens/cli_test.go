package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lang/rexlens/internal/comments"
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
		{"ui", "--changes", "bogus"},
		{"ui", "--scope", "branch", "--changes", "staged"},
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

	stdout.Reset()
	stderr.Reset()
	captured = tui.Options{}
	if err := runWithDeps(context.Background(), []string{"ui", "--changes", "staged"}, nil, &stdout, &stderr, fakeRun, stubTTY); err != nil {
		t.Fatalf("ui --changes staged failed: %v", err)
	}
	if captured.Scope != snapshot.ScopeUncommitted || captured.ChangesFilter != snapshot.ChangesStaged {
		t.Fatalf("expected ScopeUncommitted + ChangesStaged, got scope=%s changes=%q", captured.Scope, captured.ChangesFilter)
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

func TestRunCommentAddListAndValidation(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package pkg\n\nfunc run() int {\n\treturn 42\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "pkg", "app.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Agent line-anchored annotation auto-extracts snippet, computes ContextHash, and defaults Kind to KindNote.
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{
		"comment", "add",
		"--repo", repo,
		"--path", "pkg/app.go",
		"--line", "3",
		"--end-line", "5",
		"--author", "@Agy",
		"--body", "kept non-blocking return constant intentional",
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("comment add failed: %v (stderr=%s)", err, stderr.String())
	}
	var created comments.Comment
	if err := json.Unmarshal(stdout.Bytes(), &created); err != nil {
		t.Fatalf("unmarshaling comment add JSON: %v\n%s", err, stdout.String())
	}
	wantSnippet := "func run() int {\n\treturn 42\n}"
	if created.Author != "agy" || created.Kind != comments.KindNote || created.Status != comments.StatusOpen ||
		created.Path != "pkg/app.go" || created.StartLine != 3 || created.EndLine != 5 ||
		created.Snippet != wantSnippet || created.ContextHash != comments.HashContext(wantSnippet) {
		t.Fatalf("unexpected created agent comment: %+v", created)
	}

	// 2. General human comment via positional body defaults Kind to KindIssue.
	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{
		"comment", "add", "--repo", repo, "--author", "human", "remember", "changelog",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("comment add general failed: %v", err)
	}
	var humanComment comments.Comment
	if err := json.Unmarshal(stdout.Bytes(), &humanComment); err != nil {
		t.Fatalf("unmarshaling general comment JSON: %v", err)
	}
	if humanComment.Author != comments.AuthorHuman || humanComment.Kind != comments.KindIssue || humanComment.Body != "remember changelog" {
		t.Fatalf("unexpected created human comment: %+v", humanComment)
	}

	// 2b. Positional body containing '-' tokens (e.g. "-1", "->", "--side old") is preserved verbatim,
	// and explicit --snippet normalizes CRLF/trailing newline so ReconcileStale stays open.
	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{
		"comment", "add", "--repo", repo, "--path", "pkg/app.go", "--line", "3",
		"--snippet", "func run() int {\r\n",
		"returns", "-1", "->", "check", "--side", "old",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("comment add with dash positional tokens failed: %v (stderr=%s)", err, stderr.String())
	}
	var dashComment comments.Comment
	if err := json.Unmarshal(stdout.Bytes(), &dashComment); err != nil {
		t.Fatalf("unmarshaling dash comment JSON: %v", err)
	}
	if dashComment.Side != comments.SideNew || dashComment.Body != "returns -1 -> check --side old" || dashComment.Snippet != "func run() int {" {
		t.Fatalf("unexpected dash/snippet comment: %+v", dashComment)
	}
	if rec, staleChanged := comments.ReconcileStale(repo, []comments.Comment{dashComment}); staleChanged || rec[0].Status != comments.StatusOpen {
		t.Fatalf("expected normalized --snippet comment to stay open on ReconcileStale, changed=%v status=%s", staleChanged, rec[0].Status)
	}

	// 2c. Binary file snippet extraction returns empty snippet, and non-git --repo fails without creating .git/rexlens.
	if err := os.WriteFile(filepath.Join(repo, "bin.dat"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, '\n'}, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{
		"comment", "add", "--repo", repo, "--path", "bin.dat", "--line", "1", "--body", "replace binary",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("comment add on binary file failed: %v", err)
	}
	var binComment comments.Comment
	if err := json.Unmarshal(stdout.Bytes(), &binComment); err != nil {
		t.Fatalf("unmarshaling binary comment JSON: %v", err)
	}
	if binComment.Snippet != "" {
		t.Fatalf("expected empty snippet for binary file, got %q", binComment.Snippet)
	}

	nonGit := t.TempDir()
	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{"comment", "add", "--repo", nonGit, "--body", "orphan"}, &stdout, &stderr); err == nil {
		t.Fatalf("expected comment add outside git repo to fail")
	}
	if _, statErr := os.Stat(filepath.Join(nonGit, ".git")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no .git directory created in non-git dir, statErr=%v", statErr)
	}

	// 3. comment list filters accurately and returns [] when empty.
	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{
		"comment", "list", "--repo", repo, "--author", "agy", "--status", "open", "--path", "pkg/app.go",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("comment list failed: %v", err)
	}
	var listed []comments.Comment
	if err := json.Unmarshal(stdout.Bytes(), &listed); err != nil {
		t.Fatalf("unmarshaling comment list JSON: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("expected 1 filtered comment, got %+v", listed)
	}

	stdout.Reset()
	if err := run(context.Background(), []string{
		"comment", "list", "--repo", repo, "--status", "resolved",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("comment list resolved failed: %v", err)
	}
	if strings.TrimSpace(stdout.String()) != "[]" {
		t.Fatalf("expected JSON empty array [], got %q", stdout.String())
	}

	// 4. Help and invalid inputs.
	stdout.Reset()
	stderr.Reset()
	for _, helpArgs := range [][]string{{"comment", "--help"}, {"comment", "add", "--help"}, {"comment", "list", "--help"}} {
		if err := run(context.Background(), helpArgs, &stdout, &stderr); err != nil {
			t.Fatalf("expected %v to succeed, got %v", helpArgs, err)
		}
	}

	badCases := [][]string{
		{"comment"},
		{"comment", "bogus"},
		{"comment", "add", "--repo", repo, "--path", "../etc/passwd", "--body", "bad"},
		{"comment", "add", "--repo", repo, "--line", "5", "--body", "missing path"},
		{"comment", "add", "--repo", repo, "--path", "pkg/app.go", "--line", "5", "--end-line", "2", "--body", "bad range"},
		{"comment", "add", "--repo", repo, "--side", "left", "--body", "bad side"},
		{"comment", "add", "--repo", repo, "--kind", "bogus", "--body", "bad kind"},
		{"comment", "add", "--repo", repo, "--body", "x", "extra"},
		{"comment", "add", "--repo", repo},
		{"comment", "list", "--repo", repo, "--status", "bogus"},
		{"comment", "list", "--repo", repo, "--path", "/abs/path.go"},
		{"comment", "list", "--repo", repo, "unexpected-pos"},
	}
	for _, args := range badCases {
		stdout.Reset()
		stderr.Reset()
		if err := run(context.Background(), args, &stdout, &stderr); err == nil {
			t.Fatalf("expected error for invalid args %v, got nil", args)
		}
	}
}
