package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHandlesJSONNullCoLocatedHooksAndQuotedPaths(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	claudeCfg := filepath.Join(repo, ".claude", "settings.local.json")
	if err := os.MkdirAll(filepath.Dir(claudeCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	// Edge 1: existing config is literal JSON `null`.
	if err := os.WriteFile(claudeCfg, []byte("null\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	binWithSpace := "/Users/Jane Doe/bin/rex'editor"
	if _, err := Install(InstallOptions{RepoDir: repo, Agent: AgentClaude, BinaryPath: binWithSpace}); err != nil {
		t.Fatalf("install on null JSON failed: %v", err)
	}

	raw, err := os.ReadFile(claudeCfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	hooksMap := doc["hooks"].(map[string]any)
	ups := hooksMap["UserPromptSubmit"].([]any)
	wrapper := ups[0].(map[string]any)
	list := wrapper["hooks"].([]any)
	cmdStr := list[0].(map[string]any)["command"].(string)
	wantPrefix := `'/Users/Jane Doe/bin/rex'\''editor' hook --agent claude --event turn-start`
	if cmdStr != wantPrefix {
		t.Fatalf("expected shell-quoted binary path %q, got %q", wantPrefix, cmdStr)
	}

	// Edge 2: co-located user hook inside same wrapper must survive idempotent re-install.
	list = append([]any{map[string]any{"type": "command", "command": "echo keep-me"}}, list...)
	wrapper["hooks"] = list
	updatedRaw, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(claudeCfg, updatedRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := Install(InstallOptions{RepoDir: repo, Agent: AgentClaude, BinaryPath: binWithSpace}); err != nil {
		t.Fatalf("re-install failed: %v", err)
	}
	afterRaw, err := os.ReadFile(claudeCfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterRaw), "echo keep-me") {
		t.Fatalf("expected co-located user hook preserved, got:\n%s", string(afterRaw))
	}
	if cnt := strings.Count(string(afterRaw), "event turn-start"); cnt != 1 {
		t.Fatalf("expected idempotent single rexeditor turn-start hook, got %d", cnt)
	}

	// Edge 3: agy config is literal JSON `null`.
	agyCfg := filepath.Join(repo, ".agents", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(agyCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyCfg, []byte("null"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(InstallOptions{RepoDir: repo, Agent: AgentAgy, BinaryPath: binWithSpace}); err != nil {
		t.Fatalf("install agy on null JSON failed: %v", err)
	}

	// Edge 4: Install never leaves *.lock files inside the working tree config dirs.
	for _, lockPath := range []string{
		claudeCfg + ".lock",
		filepath.Join(repo, ".codex", "hooks.json.lock"),
		agyCfg + ".lock",
	} {
		if _, statErr := os.Stat(lockPath); !os.IsNotExist(statErr) {
			t.Fatalf("expected zero .lock pollution in repo working tree, found %q", lockPath)
		}
	}
}
