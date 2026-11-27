package hook

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
