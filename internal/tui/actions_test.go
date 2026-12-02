package tui

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/comments"
	"github.com/lang/rexlens/internal/snapshot"
)

func TestReviewedPersistenceScopeIsolationAndVisibleOrderNavigation(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "a.go")
	runGit("commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n\nvar x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	loaded := loadDiffCmdWithRange(diffLoadParams{
		repoDir:      repo,
		scope:        snapshot.ScopeUncommitted,
		turnIdx:      -1,
		store:        m.commentStore,
		loadReviewed: true,
	})()
	next, _ := m.Update(loaded)
	m = next.(Model)

	next, cmd := m.toggleCurrentFileReviewed()
	m = next.(Model)
	if cmd == nil {
		t.Fatalf("expected toggleCurrentFileReviewed to emit saveReviewedEntryCmd")
	}
	_ = cmd()

	if !m.isFileReviewed("a.go") {
		t.Fatalf("expected a.go marked reviewed in ScopeUncommitted")
	}

	next, _ = m.switchScope(snapshot.ScopeBranch)
	m = next.(Model)
	if m.isFileReviewed("a.go") {
		t.Fatalf("expected a.go NOT marked reviewed in ScopeBranch")
	}

	m2 := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	loaded2 := loadDiffCmdWithRange(diffLoadParams{
		repoDir:      repo,
		scope:        snapshot.ScopeUncommitted,
		turnIdx:      -1,
		store:        m2.commentStore,
		loadReviewed: m2.shouldLoadReviewed(),
	})()
	next, _ = m2.Update(loaded2)
	m2 = next.(Model)
	if !m2.isFileReviewed("a.go") {
		t.Fatalf("expected persisted reviewed state for a.go restored on reload")
	}

	nonGit := t.TempDir()
	m3 := newModel(Options{RepoDir: nonGit, Scope: snapshot.ScopeUncommitted, MemoryComments: true})
	m3.summary.Files = []snapshot.FileChange{{Path: "note.md", Status: "M", Kind: snapshot.KindFile}}
	m3.selectedIdx = 0
	m3.selectedPath = "note.md"
	_, saveCmd3 := m3.toggleCurrentFileReviewed()
	if saveCmd3 != nil {
		_ = saveCmd3()
	}
	if _, err := os.Stat(filepath.Join(nonGit, ".git")); !os.IsNotExist(err) {
		t.Fatalf("expected no .git directory created in MemoryComments/non-git mode, stat err=%v", err)
	}

	// P1 #7: '['/']' follows Risk/HideReviewed sidebar order, and Space pushes jump point for Ctrl+O.
	orderSum := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			{Path: "a_small.go", Status: "M", Kind: snapshot.KindFile, Additions: 1, Hunks: []snapshot.Hunk{{Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 1, Text: "a"}}}}},
			{Path: "b_large.go", Status: "M", Kind: snapshot.KindFile, Additions: 50, Hunks: []snapshot.Hunk{{Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 2, Text: "b"}}}}},
			{Path: "c_risk.go", Status: "M", Kind: snapshot.KindFile, Additions: 2, Hunks: []snapshot.Hunk{{Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, NewLine: 3, Text: `tok = "ghp_1234567890abcdef1234"`}}}}},
		},
	}
	navM := newSizedTestModel(t, 120, 30, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, MemoryComments: true}, orderSum)
	next, _ = navM.Update(tea.KeyPressMsg{Text: "O"}) // TreeSortRisk -> [c_risk.go, b_large.go, a_small.go]
	navM = next.(Model)
	_ = navM.selectChangedFile(2, "c_risk.go")
	navM.syncTreeCursorToSelected()
	next, _ = navM.Update(tea.KeyPressMsg{Text: "]"})
	navM = next.(Model)
	if navM.selectedPath != "b_large.go" {
		t.Fatalf("expected ']' in TreeSortRisk to step c_risk.go -> b_large.go, got %q", navM.selectedPath)
	}
	// Space marks b_large.go reviewed and advances to a_small.go, pushing jumpStack for Ctrl+O.
	next, _ = navM.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	navM = next.(Model)
	if navM.selectedPath != "a_small.go" || len(navM.jumpStack) == 0 {
		t.Fatalf("expected Space to advance to a_small.go and push jumpStack, got path=%q stack=%d", navM.selectedPath, len(navM.jumpStack))
	}
	next, _ = navM.Update(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	navM = next.(Model)
	if navM.selectedPath != "b_large.go" {
		t.Fatalf("expected Ctrl+O to return to b_large.go after Space jump, got %q", navM.selectedPath)
	}
}

func TestRiskSortAndHideReviewedPreserveOriginalFileIdx(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			{Path: "a_clean.go", Status: "M", Additions: 2, Deletions: 1},
			{Path: "b_huge.go", Status: "M", Additions: 100, Deletions: 20},
			{Path: "c_secret.go", Status: "M", Additions: 1, Hunks: []snapshot.Hunk{{Lines: []snapshot.DiffLine{{Kind: snapshot.LineAdd, Text: `k = "sk-ant-1234567890abcdef"`}}}}},
		},
	}
	m := newSizedTestModel(t, 120, 36, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "changed"}, summary)

	next, _ := m.Update(tea.KeyPressMsg{Text: "O"})
	nm := next.(Model)
	if nm.treeSortMode != TreeSortRisk || len(nm.treeRows) != 3 {
		t.Fatalf("expected TreeSortRisk with 3 rows, got mode=%v rows=%d", nm.treeSortMode, len(nm.treeRows))
	}
	if nm.treeRows[0].path != "c_secret.go" || nm.treeRows[0].fileIdx != 2 {
		t.Fatalf("expected c_secret.go with original fileIdx=2 first, got %+v", nm.treeRows[0])
	}
	if nm.treeRows[1].path != "b_huge.go" || nm.treeRows[1].fileIdx != 1 {
		t.Fatalf("expected b_huge.go with original fileIdx=1 second, got %+v", nm.treeRows[1])
	}

	next, _ = nm.Update(tea.KeyPressMsg{Text: "O"})
	nm = next.(Model)
	if nm.treeSortMode != TreeSortChurn || nm.treeRows[0].path != "b_huge.go" || nm.treeRows[0].fileIdx != 1 {
		t.Fatalf("expected TreeSortChurn with b_huge.go first, got mode=%v row0=%+v", nm.treeSortMode, nm.treeRows[0])
	}

	next, _ = nm.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	nm = next.(Model)
	next, _ = nm.Update(tea.KeyPressMsg{Text: "H"})
	nm = next.(Model)
	if !nm.hideReviewed || len(nm.treeRows) != 2 {
		t.Fatalf("expected hideReviewed=true with 2 remaining rows, got hide=%v rows=%d", nm.hideReviewed, len(nm.treeRows))
	}
	for _, r := range nm.treeRows {
		if r.path == "a_clean.go" {
			t.Fatalf("expected reviewed a_clean.go hidden, got %+v", nm.treeRows)
		}
	}
}

func TestExportOpenCommentsMarkdownJSONAndAbort(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := comments.NewStore(repo)
	now := time.Now().UTC()
	initial := []comments.Comment{
		{
			ID: "c-open", Path: "main.go", Side: comments.SideNew, StartLine: 10, EndLine: 10,
			Kind: comments.KindIssue, Snippet: "return nil", Body: "handle error", Status: comments.StatusOpen,
			CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "c-sent", Path: "main.go", Side: comments.SideNew, StartLine: 20, EndLine: 20,
			Kind: comments.KindNit, Body: "already sent", Status: comments.StatusSent,
			CreatedAt: now, UpdatedAt: now,
		},
	}
	if err := store.Save(initial); err != nil {
		t.Fatal(err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	m.comments = initial

	var jsonBuf bytes.Buffer
	exportPath := filepath.Join(t.TempDir(), "review.json")
	if err := exportOpenComments(m, "json", &jsonBuf, exportPath); err != nil {
		t.Fatalf("exportOpenComments(json) failed: %v", err)
	}

	var decoded []comments.Comment
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("decoding exported json: %v (raw=%s)", err, jsonBuf.String())
	}
	if len(decoded) != 1 || decoded[0].ID != "c-open" {
		t.Fatalf("expected only c-open exported, got %+v", decoded)
	}
	fileBytes, err := os.ReadFile(exportPath)
	if err != nil || !bytes.Equal(fileBytes, jsonBuf.Bytes()) {
		t.Fatalf("expected identical export file, err=%v", err)
	}

	reloaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded[0].Status != comments.StatusSent {
		t.Fatalf("expected exported open comment marked StatusSent, got %s", reloaded[0].Status)
	}

	next, _ := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	nm := next.(Model)
	if !nm.aborted {
		t.Fatal("expected Ctrl+C to mark m.aborted=true")
	}
}

func TestStartCommentMixedDelAddPrefersNewSideAndLexerCache(t *testing.T) {
	t.Parallel()

	summary := snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files: []snapshot.FileChange{{
			Path:   "mix.go",
			Status: "M",
			Kind:   snapshot.KindFile,
			Hunks: []snapshot.Hunk{{
				Header:   "@@ -1,1 +1,2 @@",
				OldStart: 1, OldCount: 1, NewStart: 1, NewCount: 2,
				Lines: []snapshot.DiffLine{
					{Kind: snapshot.LineDel, OldLine: 1, Text: "oldLine"},
					{Kind: snapshot.LineAdd, NewLine: 1, Text: "newLine1"},
					{Kind: snapshot.LineAdd, NewLine: 2, Text: "newLine2"},
				},
			}},
		}},
	}
	m := newSizedTestModel(t, 120, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, summary)

	m.visualMode = true
	m.visualAnchor = 1
	m.cursorRow = 3
	next, _ := m.Update(tea.KeyPressMsg{Text: "c"})
	m = next.(Model)
	if m.mode != modeComment || m.commentTarget == nil {
		t.Fatalf("expected commentMode open")
	}
	if m.commentTarget.Kind != snapshot.LineAdd || m.commentTarget.NewLine != 1 || m.commentEndLine != 2 {
		t.Fatalf("expected mixed selection to anchor to new side L1-2, got target=%+v end=%d", m.commentTarget, m.commentEndLine)
	}
	if m.commentRangeSnippet != "newLine1\nnewLine2" {
		t.Fatalf("expected new-side snippet preserved, got %q", m.commentRangeSnippet)
	}

	hl := newSyntaxHighlighter()
	lex1 := hl.lexerFor("sample.go", "")
	lex2 := hl.lexerFor("sample.go", "")
	if lex1 == nil || lex1 != lex2 {
		t.Fatalf("expected cached Go lexer hit")
	}
	_ = hl.lexerFor("extensionless_script", "#!/usr/bin/env python3")
	if v, ok := hl.lexerCache["base:extensionless_script"]; !ok || v != nil {
		t.Fatalf("expected negative cache entry for extensionless path, got ok=%v val=%v", ok, v)
	}
	if !strings.Contains(codeFenceLangForFile("mix.go", ""), "go") {
		t.Fatalf("expected go code fence language")
	}
}

func TestVisibleChangedFileIndicesFollowsVisualSidebarOrder(t *testing.T) {
	t.Parallel()

	// Git ASCII order puts README.md before dir/a.go; 2-level grouped sidebar puts dir/a.go, dir/b.go before README.md.
	summary := snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{
			{Path: "README.md", Status: "M", Kind: snapshot.KindFile},
			{Path: "dir/b.go", Status: "M", Kind: snapshot.KindFile},
			{Path: "dir/a.go", Status: "M", Kind: snapshot.KindFile},
		},
	}
	m := newSizedTestModel(t, 120, 24, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted, TreeMode: "changed", MemoryComments: true}, summary)
	// Start at README.md (bottom of sidebar), ']' wraps to top visual file dir/a.go -> dir/b.go -> README.md.
	next, _ := m.Update(tea.KeyPressMsg{Text: "]"})
	m = next.(Model)
	if m.selectedPath != "dir/a.go" {
		t.Fatalf("expected ']' from bottom root file README.md to wrap to first visual file dir/a.go, got %q", m.selectedPath)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "]"})
	m = next.(Model)
	if m.selectedPath != "dir/b.go" {
		t.Fatalf("expected second ']' to step to dir/b.go, got %q", m.selectedPath)
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "["})
	m = next.(Model)
	if m.selectedPath != "dir/a.go" {
		t.Fatalf("expected '[' to step back to dir/a.go, got %q", m.selectedPath)
	}
}

func TestReviewedSaveGatePreventsOutOfOrderOverwrite(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	m := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	m.summary = snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{{Path: "a.go", Status: "M", Kind: snapshot.KindFile}},
	}
	m.recomputeDerivedCaches()
	m.selectedIdx = 0
	m.selectedPath = "a.go"

	// Rapid toggle: mark reviewed (seq=1), then immediately unmark (seq=2).
	next, cmd1 := m.toggleCurrentFileReviewed()
	m = next.(Model)
	next, cmd2 := m.toggleCurrentFileReviewed()
	m = next.(Model)
	if cmd1 == nil || cmd2 == nil {
		t.Fatalf("expected both reviewed toggles to return save cmds")
	}

	// Execute out of order: newer seq=2 finishes first, then stale seq=1 runs second.
	_ = cmd2()
	_ = cmd1()

	loaded := loadReviewedByScope(t.Context(), repo)
	if len(loaded[snapshot.ScopeUncommitted]) != 0 {
		t.Fatalf("expected stale seq=1 write to be skipped so final unmarked state persists, got %+v", loaded)
	}

	// Cross-scope saves use independent per-scope sequences so ScopeBranch never cancels ScopeUncommitted.
	next, cmdA := m.toggleCurrentFileReviewed()
	m = next.(Model)
	m.scope = snapshot.ScopeBranch
	m.summary.Scope = snapshot.ScopeBranch
	m.reviewedFiles = m.ensureScopeReviewedMap(snapshot.ScopeBranch)
	m.recomputeDerivedCaches()
	next, cmdB := m.toggleCurrentFileReviewed()
	m = next.(Model)
	_ = cmdB()
	_ = cmdA()
	crossLoaded := loadReviewedByScope(t.Context(), repo)
	if len(crossLoaded[snapshot.ScopeUncommitted]) != 1 || len(crossLoaded[snapshot.ScopeBranch]) != 1 {
		t.Fatalf("expected both uncommitted and branch reviewed states persisted, got %+v", crossLoaded)
	}
}

func TestAgentNotesExcludedFromDefaultSendExportAndQuit(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := comments.NewStore(repo)
	now := time.Now().UTC()
	initial := []comments.Comment{
		{
			ID: "a-open", Path: "main.go", Side: comments.SideNew, StartLine: 5, EndLine: 5,
			Kind: comments.KindNote, Author: "agy", Body: "leftover agent note", Status: comments.StatusOpen,
			CreatedAt: now, UpdatedAt: now,
		},
		{
			ID: "h-open", Path: "main.go", Side: comments.SideNew, StartLine: 12, EndLine: 12,
			Kind: comments.KindIssue, Author: "human", Body: "fix nil check", Status: comments.StatusOpen,
			CreatedAt: now, UpdatedAt: now,
		},
	}
	if err := store.Save(initial); err != nil {
		t.Fatal(err)
	}

	// 1. Agent-only open notes do not trigger quitConfirm and are skipped by sendOpenCommentsToPane.
	agentOnly := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	agentOnly.comments = []comments.Comment{initial[0]}
	agentOnly.recomputeDerivedCaches()

	sentM, cmd := agentOnly.sendOpenCommentsToPane()
	sm := sentM.(Model)
	if cmd != nil || !strings.Contains(sm.statusMsg, "agent note(s) skipped") {
		t.Fatalf("expected agent-only sendOpenCommentsToPane to skip with guidance, cmd=%v status=%q", cmd, sm.statusMsg)
	}
	copyM, copyCmd := agentOnly.copyOpenCommentsMarkdown()
	if copyCmd != nil || copyM.(Model).statusMsg != "No open comments to copy" {
		t.Fatalf("expected agent-only copyOpenCommentsMarkdown to report no open comments, status=%q", copyM.(Model).statusMsg)
	}

	quitM, quitCmd := agentOnly.Update(tea.KeyPressMsg{Text: "q"})
	qm := quitM.(Model)
	if qm.quitConfirm || !qm.quitting || quitCmd == nil {
		t.Fatalf("expected 'q' with only agent notes to quit immediately without quitConfirm, confirm=%v quitting=%v cmd=%v", qm.quitConfirm, qm.quitting, quitCmd)
	}

	// 2. Explicit send of an agent note works when selected via Space or send one (S).
	agentOnly.sourceSession = "sess-1"
	agentOnly.sourceBlock = "blk-1"
	selM, selCmd := agentOnly.sendCommentsToPane([]comments.Comment{initial[0]}, "selected")
	if selCmd == nil || !selM.(Model).sending {
		t.Fatalf("expected explicit sendCommentsToPane on agent note to send, cmd=%v sending=%v", selCmd, selM.(Model).sending)
	}

	// 3. exportOpenComments exports only human open comments and leaves agent open notes StatusOpen.
	mixed := newModel(Options{RepoDir: repo, Scope: snapshot.ScopeUncommitted})
	mixed.comments = initial
	mixed.recomputeDerivedCaches()

	var mdBuf bytes.Buffer
	if err := exportOpenComments(mixed, "markdown", &mdBuf, ""); err != nil {
		t.Fatalf("exportOpenComments(markdown) failed: %v", err)
	}
	out := mdBuf.String()
	if !strings.Contains(out, "fix nil check") || strings.Contains(out, "leftover agent note") {
		t.Fatalf("expected exported markdown to include only human open comment, got:\n%s", out)
	}

	reloaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded[0].Status != comments.StatusOpen || reloaded[1].Status != comments.StatusSent {
		t.Fatalf("expected agent note to remain open and human comment marked sent, got agent=%s human=%s", reloaded[0].Status, reloaded[1].Status)
	}
}

func TestChangesFilterCyclesGuardsRevertAndEmitsAgentContext(t *testing.T) {
	t.Parallel()

	m := newSizedTestModel(t, 120, 26, Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted}, snapshot.DiffSummary{
		Scope: snapshot.ScopeUncommitted,
		Files: []snapshot.FileChange{{Path: "app.go", Status: "M", Kind: snapshot.KindFile}},
	})
	if m.changesFilter != snapshot.ChangesAll || !m.canRevert() || m.agentReviewContextBlock() != "" {
		t.Fatalf("expected default ChangesAll revertable with empty context, filter=%q revert=%v", m.changesFilter, m.canRevert())
	}

	// Pressing 'S' cycles all -> staged -> unstaged -> all.
	next, cmd := m.Update(tea.KeyPressMsg{Text: "S"})
	m = next.(Model)
	if cmd == nil || m.changesFilter != snapshot.ChangesStaged || m.canRevert() {
		t.Fatalf("expected S to switch to ChangesStaged with canRevert=false, filter=%q revert=%v", m.changesFilter, m.canRevert())
	}
	if m.validateRevertAllowed() || !strings.Contains(m.statusMsg, "Staged/unstaged view is read-only") {
		t.Fatalf("expected validateRevertAllowed blocked with guidance, status=%q", m.statusMsg)
	}
	if ctx := m.agentReviewContextBlock(); !strings.Contains(ctx, "`staged` (HEAD vs Git index)") {
		t.Fatalf("expected staged agentReviewContextBlock, got %q", ctx)
	}

	next, _ = m.Update(tea.KeyPressMsg{Text: "S"})
	m = next.(Model)
	if m.changesFilter != snapshot.ChangesUnstaged || m.canRevert() {
		t.Fatalf("expected second S to switch to ChangesUnstaged, filter=%q", m.changesFilter)
	}
	if ctx := m.agentReviewContextBlock(); !strings.Contains(ctx, "`unstaged` (Git index vs working tree)") {
		t.Fatalf("expected unstaged agentReviewContextBlock, got %q", ctx)
	}

	next, _ = m.Update(tea.KeyPressMsg{Text: "S"})
	m = next.(Model)
	if m.changesFilter != snapshot.ChangesAll || !m.canRevert() {
		t.Fatalf("expected third S to cycle back to ChangesAll, filter=%q", m.changesFilter)
	}

	// Switching via palette action changes-staged from ScopeBranch lands directly in ScopeUncommitted + ChangesStaged.
	m.scope = snapshot.ScopeBranch
	bm, bmCmd := m.executePaletteAction("changes-staged")
	bModel := bm.(Model)
	if bmCmd == nil || bModel.scope != snapshot.ScopeUncommitted || bModel.changesFilter != snapshot.ChangesStaged {
		t.Fatalf("expected changes-staged palette action from 3:Branch to switch to 1:Changes staged, scope=%s filter=%q", bModel.scope, bModel.changesFilter)
	}
}
