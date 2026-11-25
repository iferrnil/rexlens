package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallIdempotentForAllThreeAgents(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()

	// Seed an existing AGENTS.md and existing .claude/settings.local.json to verify non-destructive merge.
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# Existing Rules\n"), 0o644); err != nil {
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
			res, err := Install(repo, agent, "/usr/local/bin/rexeditor")
			if err != nil {
				t.Fatalf("Install(%s) failed: %v", agent, err)
			}
			if len(res.UpdatedFiles) < 2 {
				t.Fatalf("Install(%s) expected >=2 updated files, got %v", agent, res.UpdatedFiles)
			}
			if agent == AgentCodex && !strings.Contains(res.Notice, "/hooks") {
				t.Fatalf("expected Codex trust notice mentioning /hooks, got %q", res.Notice)
			}
		}
	}

	// Verify Claude config preserved existing permissions and non-rexeditor hooks without duplicating rexeditor.
	claudeData, err := os.ReadFile(filepath.Join(repo, ".claude", "settings.local.json"))
	if err != nil {
		t.Fatalf("read claude settings: %v", err)
	}
	claudeText := string(claudeData)
	if !strings.Contains(claudeText, "echo keep-me") || !strings.Contains(claudeText, "permissions") {
		t.Fatalf("expected existing claude settings preserved, got:\n%s", claudeText)
	}
	if got := strings.Count(claudeText, "rexeditor hook --agent claude --event turn-end"); got != 1 {
		t.Fatalf("expected exactly 1 rexeditor Stop hook, got %d:\n%s", got, claudeText)
	}

	// Verify AGENTS.md fenced block appears exactly once.
	agentsData, err := os.ReadFile(filepath.Join(repo, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if got := strings.Count(string(agentsData), agentsFenceStart); got != 1 {
		t.Fatalf("expected exactly 1 AGENTS.md fenced block, got %d", got)
	}
}
