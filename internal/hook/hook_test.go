package hook

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lang/rexlens/internal/snapshot"
)

func TestInstallDryRunWritesNothingAndNeverTouchesAgentsMD(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	res, err := Install(InstallOptions{
		RepoDir:    repo,
		Agent:      AgentAgy,
		BinaryPath: "/usr/local/bin/rexlens",
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("Install dry-run failed: %v", err)
	}
	if !res.DryRun || len(res.UpdatedFiles) != 1 {
		t.Fatalf("expected dry-run with 1 planned file, got %+v", res)
	}
	if _, err := os.Stat(res.UpdatedFiles[0]); !os.IsNotExist(err) {
		t.Fatalf("expected dry-run not to create %s", res.UpdatedFiles[0])
	}
}

func TestInstallIdempotentForAllThreeAgents(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()

	// Seed an existing AGENTS.md and existing .claude/settings.local.json.
	// AGENTS.md must remain completely untouched; claude settings must merge non-destructively.
	origAgents := "# Existing Rules\n"
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte(origAgents), 0o644); err != nil {
		t.Fatalf("seed AGENTS.md: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".claude"), 0o755); err != nil {
		t.Fatalf("mkdir .claude: %v", err)
	}
	existingClaude := `{"permissions":{"allow":["Bash(go test:*)"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo keep-me"}]}]}}`
	if err := os.WriteFile(filepath.Join(repo, ".claude", "settings.local.json"), []byte(existingClaude), 0o644); err != nil {
		t.Fatalf("seed claude settings: %v", err)
	}

	for _, agent := range []Agent{AgentAgy, AgentClaude, AgentCodex} {
		// Install twice to guarantee idempotency.
		for range 2 {
			res, err := Install(InstallOptions{
				RepoDir:    repo,
				Agent:      agent,
				BinaryPath: "/usr/local/bin/rexlens",
			})
			if err != nil {
				t.Fatalf("Install(%s) failed: %v", agent, err)
			}
			if len(res.UpdatedFiles) != 1 {
				t.Fatalf("Install(%s) expected exactly 1 updated file, got %v", agent, res.UpdatedFiles)
			}
			if agent == AgentCodex && !strings.Contains(res.Notice, "/hooks") {
				t.Fatalf("expected Codex trust notice mentioning /hooks, got %q", res.Notice)
			}
		}
	}

	// Verify Claude config preserved existing permissions and non-rexlens hooks without duplicating rexlens.
	claudeData, err := os.ReadFile(filepath.Join(repo, ".claude", "settings.local.json"))
	if err != nil {
		t.Fatalf("read claude settings: %v", err)
	}
	claudeText := string(claudeData)
	if !strings.Contains(claudeText, "echo keep-me") || !strings.Contains(claudeText, "permissions") {
		t.Fatalf("expected existing claude settings preserved, got:\n%s", claudeText)
	}
	if got := strings.Count(claudeText, "rexlens hook --agent claude --event turn-end"); got != 1 {
		t.Fatalf("expected exactly 1 rexlens Stop hook, got %d:\n%s", got, claudeText)
	}

	// Verify AGENTS.md was NOT modified at all (zero project-doc intrusion).
	agentsData, err := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if string(agentsData) != origAgents {
		t.Fatalf("expected AGENTS.md untouched, got %q", string(agentsData))
	}
}

func TestHandleRejectsAfterEditAndWritesNoLastEvent(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	err := Handle(context.Background(), Request{
		Agent:   AgentAgy,
		Event:   Event("after-edit"),
		RepoDir: repo,
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported hook event") {
		t.Fatalf("expected unsupported hook event error for after-edit, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".git", "rexlens", "last-event")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no last-event file created, got statErr=%v", statErr)
	}
}

func TestUninstallAllThreeAgentsPreservesUserSettingsAndCleansEmptyFiles(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()

	// Seed existing user config + legacy rexeditor entry.
	claudeCfg := filepath.Join(repo, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(claudeCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	existingClaude := `{"permissions":{"allow":["Bash(go test:*)"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo keep-me"}]}]}}`
	if err := os.WriteFile(claudeCfg, []byte(existingClaude), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, agent := range []Agent{AgentAgy, AgentClaude, AgentCodex} {
		if _, err := Install(InstallOptions{
			RepoDir:    repo,
			Agent:      agent,
			BinaryPath: "/usr/local/bin/rexlens",
		}); err != nil {
			t.Fatalf("Install(%s) failed: %v", agent, err)
		}
	}

	// Inject a legacy "rexeditor" section into .agents/hooks.json to confirm full cleanup.
	agyCfg := filepath.Join(repo, ".agents", "hooks.json")
	agyRaw, err := os.ReadFile(agyCfg)
	if err != nil {
		t.Fatal(err)
	}
	agyText := strings.Replace(string(agyRaw), "{", `{"rexeditor": {"Stop": []}, `, 1)
	if err := os.WriteFile(agyCfg, []byte(agyText), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry-run uninstall reports files without modifying them.
	dryRes, err := Uninstall(InstallOptions{RepoDir: repo, Agent: AgentCodex, DryRun: true})
	if err != nil {
		t.Fatalf("Uninstall dry-run failed: %v", err)
	}
	codexCfg := filepath.Join(repo, ".codex", "hooks.json")
	if !dryRes.DryRun || len(dryRes.UpdatedFiles) != 1 || dryRes.UpdatedFiles[0] != codexCfg {
		t.Fatalf("unexpected dry-run uninstall result: %+v", dryRes)
	}
	if _, err := os.Stat(codexCfg); err != nil {
		t.Fatalf("expected %s to still exist after dry-run: %v", codexCfg, err)
	}

	// Real uninstall removes rexlens hooks across all 3 agents.
	for _, agent := range []Agent{AgentAgy, AgentClaude, AgentCodex} {
		res, err := Uninstall(InstallOptions{RepoDir: repo, Agent: agent})
		if err != nil {
			t.Fatalf("Uninstall(%s) failed: %v", agent, err)
		}
		if len(res.UpdatedFiles) != 1 {
			t.Fatalf("expected 1 updated file for %s, got %+v", agent, res)
		}
	}

	// Claude preserves user permissions & non-rexlens Stop hook.
	claudeAfter, err := os.ReadFile(claudeCfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(claudeAfter), "echo keep-me") || !strings.Contains(string(claudeAfter), "permissions") {
		t.Fatalf("expected user settings/hook preserved, got:\n%s", string(claudeAfter))
	}
	if strings.Contains(string(claudeAfter), "rexlens hook") {
		t.Fatalf("expected rexlens hook removed from claude config, got:\n%s", string(claudeAfter))
	}

	// Codex & agy files were rexlens/rexeditor-only and should be removed cleanly.
	for _, gone := range []string{codexCfg, agyCfg} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected empty hook file %s to be deleted, statErr=%v", gone, err)
		}
	}

	// Second uninstall is an idempotent no-op.
	for _, agent := range []Agent{AgentAgy, AgentClaude, AgentCodex} {
		res, err := Uninstall(InstallOptions{RepoDir: repo, Agent: agent})
		if err != nil {
			t.Fatalf("second Uninstall(%s) failed: %v", agent, err)
		}
		if len(res.UpdatedFiles) != 0 {
			t.Fatalf("expected idempotent 0 updated files for %s, got %+v", agent, res.UpdatedFiles)
		}
	}
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("v0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "file.txt")
	runGit("commit", "-q", "-m", "init")
	return repo
}

func TestHandleAgyReusesOpenTurnAcrossPreInvocationCalls(t *testing.T) {
	t.Parallel()

	repo := initTestGitRepo(t)
	ctx := context.Background()

	// 1. First PreInvocation opens turn #1 at baseline v0.
	if err := Handle(ctx, Request{Agent: AgentAgy, Event: EventTurnStart, RepoDir: repo}); err != nil {
		t.Fatalf("first agy turn-start failed: %v", err)
	}
	hist1, err := snapshot.LoadTurnHistory(repo)
	if err != nil || len(hist1.Turns) != 1 || hist1.Turns[0].EndTree != "" {
		t.Fatalf("expected 1 open agy turn, got %+v (err=%v)", hist1.Turns, err)
	}
	origStartTree := hist1.Turns[0].StartTree

	// 2. Agent edits file mid-turn and fires PreInvocation again: must reuse open turn #1.
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Handle(ctx, Request{Agent: AgentAgy, Event: EventTurnStart, RepoDir: repo}); err != nil {
		t.Fatalf("second agy turn-start failed: %v", err)
	}
	hist2, err := snapshot.LoadTurnHistory(repo)
	if err != nil || len(hist2.Turns) != 1 || hist2.Turns[0].StartTree != origStartTree || hist2.Turns[0].EndTree != "" {
		t.Fatalf("expected mid-turn agy PreInvocation to reuse turn #1 without splitting, got %+v (err=%v)", hist2.Turns, err)
	}

	// 3. Stop closes turn #1, and subsequent PreInvocation starts turn #2.
	if err := Handle(ctx, Request{Agent: AgentAgy, Event: EventTurnEnd, RepoDir: repo}); err != nil {
		t.Fatalf("agy turn-end failed: %v", err)
	}
	if err := Handle(ctx, Request{Agent: AgentAgy, Event: EventTurnStart, RepoDir: repo}); err != nil {
		t.Fatalf("next agy turn-start failed: %v", err)
	}
	hist3, err := snapshot.LoadTurnHistory(repo)
	if err != nil || len(hist3.Turns) != 2 || hist3.Turns[0].EndTree == "" || hist3.Turns[1].EndTree != "" {
		t.Fatalf("expected closed turn #1 and open turn #2, got %+v (err=%v)", hist3.Turns, err)
	}

	// 4. Stale open turn older than agyOpenTurnMaxAge is not treated as active.
	if hasActiveAgyTurn(repo, hist3.Turns[1].StartedAt.Add(agyOpenTurnMaxAge+time.Second)) {
		t.Fatalf("expected open turn older than %s not to be reused", agyOpenTurnMaxAge)
	}

	// 5. Claude UserPromptSubmit still opens a fresh turn (self-healing any earlier open turn).
	if err := Handle(ctx, Request{Agent: AgentClaude, Event: EventTurnStart, RepoDir: repo}); err != nil {
		t.Fatalf("claude turn-start failed: %v", err)
	}
	hist4, err := snapshot.LoadTurnHistory(repo)
	if err != nil || len(hist4.Turns) != 3 || hist4.Turns[1].EndTree == "" || hist4.Turns[2].Agent != string(AgentClaude) {
		t.Fatalf("expected claude turn-start to close previous open turn and open turn #3, got %+v (err=%v)", hist4.Turns, err)
	}
}
