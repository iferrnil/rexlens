package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lang/rexeditor/internal/fsatomic"
)

const (
	agentsFenceStart = "<!-- rexeditor:comments:start -->"
	agentsFenceEnd   = "<!-- rexeditor:comments:end -->"
)

// InstallResult describes what the idempotent hook installer wrote and any user action required.
type InstallResult struct {
	Agent        Agent    `json:"agent"`
	UpdatedFiles []string `json:"updatedFiles"`
	Notice       string   `json:"notice,omitempty"`
}

// Install configures hooks for the requested agent (agy, claude, or codex) and
// idempotently writes the fenced review-comment instructions into AGENTS.md.
func Install(repoDir string, agent Agent, binaryPath string) (InstallResult, error) {
	if binaryPath == "" {
		binaryPath = "rexeditor"
	}

	res := InstallResult{
		Agent:        agent,
		UpdatedFiles: []string{},
	}

	switch agent {
	case AgentClaude:
		cfgPath := filepath.Join(repoDir, ".claude", "settings.local.json")
		if err := mergeClaudeStyleHooks(cfgPath, agent, binaryPath, false); err != nil {
			return InstallResult{}, err
		}
		res.UpdatedFiles = append(res.UpdatedFiles, cfgPath)
	case AgentCodex:
		cfgPath := filepath.Join(repoDir, ".codex", "hooks.json")
		if err := mergeClaudeStyleHooks(cfgPath, agent, binaryPath, true); err != nil {
			return InstallResult{}, err
		}
		res.UpdatedFiles = append(res.UpdatedFiles, cfgPath)
		res.Notice = "Codex verifies local hook hashes: run /hooks inside Codex once to trust .codex/hooks.json."
	case AgentAgy:
		cfgPath := filepath.Join(repoDir, ".agents", "hooks.json")
		if err := mergeAgyHooks(cfgPath, binaryPath); err != nil {
			return InstallResult{}, err
		}
		res.UpdatedFiles = append(res.UpdatedFiles, cfgPath)
		res.Notice = "Installed native agy PreInvocation/Stop hooks into .agents/hooks.json."
	default:
		return InstallResult{}, fmt.Errorf("unsupported agent %q (supported: agy, claude, codex)", agent)
	}

	agentsPath := filepath.Join(repoDir, "AGENTS.md")
	if err := upsertAgentsInstructions(agentsPath); err != nil {
		return InstallResult{}, err
	}
	res.UpdatedFiles = append(res.UpdatedFiles, agentsPath)

	return res, nil
}

func mergeClaudeStyleHooks(cfgPath string, agent Agent, binaryPath string, includeMatcher bool) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return fmt.Errorf("creating hook config dir: %w", err)
	}

	root := map[string]any{}
	if data, err := os.ReadFile(cfgPath); err == nil && len(bytesTrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parsing existing %q: %w", cfgPath, err)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading %q: %w", cfgPath, err)
	}

	hooksMap, ok := root["hooks"].(map[string]any)
	if !ok || hooksMap == nil {
		hooksMap = map[string]any{}
	}

	startCmd := fmt.Sprintf("%s hook --agent %s --event turn-start", binaryPath, agent)
	endCmd := fmt.Sprintf("%s hook --agent %s --event turn-end", binaryPath, agent)

	hooksMap["UserPromptSubmit"] = upsertHookCommand(hooksMap["UserPromptSubmit"], startCmd, includeMatcher)
	hooksMap["Stop"] = upsertHookCommand(hooksMap["Stop"], endCmd, includeMatcher)
	root["hooks"] = hooksMap

	return writeJSONAtomic(cfgPath, root)
}

func upsertHookCommand(existing any, command string, includeMatcher bool) []any {
	entries := []any{}
	if list, ok := existing.([]any); ok {
		for _, item := range list {
			if !entryContainsRexeditor(item) {
				entries = append(entries, item)
			}
		}
	}

	hookObj := map[string]any{
		"type":    "command",
		"command": command,
	}
	wrapper := map[string]any{
		"hooks": []any{hookObj},
	}
	if includeMatcher {
		wrapper["matcher"] = ".*"
	}

	return append(entries, wrapper)
}

func entryContainsRexeditor(entry any) bool {
	m, ok := entry.(map[string]any)
	if !ok {
		return false
	}
	rawHooks, ok := m["hooks"].([]any)
	if !ok {
		return false
	}
	for _, h := range rawHooks {
		hm, ok := h.(map[string]any)
		if !ok {
			continue
		}
		if cmd, ok := hm["command"].(string); ok && strings.Contains(cmd, "rexeditor hook") {
			return true
		}
	}
	return false
}

func mergeAgyHooks(cfgPath, binaryPath string) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return fmt.Errorf("creating agy hooks dir: %w", err)
	}

	root := map[string]any{}
	if data, err := os.ReadFile(cfgPath); err == nil && len(bytesTrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parsing existing %q: %w", cfgPath, err)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading %q: %w", cfgPath, err)
	}

	// agy runs hook commands with cwd set to the directory containing hooks.json (.agents/),
	// so --repo .. targets the repository root directly.
	root["rexeditor"] = map[string]any{
		"PreInvocation": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf("%s hook --agent agy --event turn-start --repo ..", binaryPath),
				"timeout": 10,
			},
		},
		"Stop": []any{
			map[string]any{
				"type":    "command",
				"command": fmt.Sprintf("%s hook --agent agy --event turn-end --repo ..", binaryPath),
				"timeout": 10,
			},
		},
	}

	return writeJSONAtomic(cfgPath, root)
}

func upsertAgentsInstructions(agentsPath string) error {
	snippet := strings.Join([]string{
		agentsFenceStart,
		"## rexeditor 审查评论处理约定",
		"",
		"每轮开始或用户要求处理审查意见时，检查 `.git/rexeditor/comments.json` 中 `status` 为 `\"open\"` 的条目：",
		"1. 结合 `path`、`startLine`–`endLine`、`snippet` 与 `body` 逐条修改对应代码；",
		"2. 修改完成后，将该条目的 `status` 更新为 `\"resolved\"` 并保留其余条目；",
		"3. 若锚点代码片段已不存在，不要删除该条目，将其 `status` 标为 `\"stale\"` 并在回复中说明。",
		agentsFenceEnd,
	}, "\n")

	existing, err := os.ReadFile(agentsPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reading %q: %w", agentsPath, err)
	}

	content := string(existing)
	startIdx := strings.Index(content, agentsFenceStart)
	endIdx := strings.Index(content, agentsFenceEnd)

	var updated string
	switch {
	case startIdx >= 0 && endIdx > startIdx:
		updated = content[:startIdx] + snippet + content[endIdx+len(agentsFenceEnd):]
	case strings.TrimSpace(content) == "":
		updated = snippet + "\n"
	default:
		updated = strings.TrimRight(content, "\n") + "\n\n" + snippet + "\n"
	}

	_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:    agentsPath,
		Content: []byte(updated),
		Actor:   "install",
	})
	if err != nil {
		return fmt.Errorf("writing %q: %w", agentsPath, err)
	}

	return nil
}

func writeJSONAtomic(path string, v any) error {
	payload, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling json for %q: %w", path, err)
	}
	payload = append(payload, '\n')

	_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
		Path:    path,
		Content: payload,
		Actor:   "install",
	})
	if err != nil {
		return fmt.Errorf("writing %q: %w", path, err)
	}
	return nil
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}
