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

// InstallOptions configures opt-in lifecycle hook installation for a coding agent.
type InstallOptions struct {
	RepoDir    string
	Agent      Agent
	BinaryPath string
	DryRun     bool
}

// InstallResult describes what the idempotent hook installer wrote (or would write under DryRun).
type InstallResult struct {
	Agent        Agent    `json:"agent"`
	DryRun       bool     `json:"dryRun,omitempty"`
	UpdatedFiles []string `json:"updatedFiles"`
	Notice       string   `json:"notice,omitempty"`
}

// Install configures opt-in lifecycle hooks for the requested agent (agy, claude, or codex).
// It never modifies project source files or AGENTS.md; under DryRun it only reports planned paths.
func Install(opts InstallOptions) (InstallResult, error) {
	binaryPath := opts.BinaryPath
	if binaryPath == "" {
		binaryPath = "rexeditor"
	}

	res := InstallResult{
		Agent:        opts.Agent,
		DryRun:       opts.DryRun,
		UpdatedFiles: []string{},
	}

	switch opts.Agent {
	case AgentClaude:
		cfgPath := filepath.Join(opts.RepoDir, ".claude", "settings.local.json")
		res.UpdatedFiles = append(res.UpdatedFiles, cfgPath)
		if !opts.DryRun {
			if err := mergeClaudeStyleHooks(cfgPath, opts.Agent, binaryPath, false); err != nil {
				return InstallResult{}, err
			}
		}
		res.Notice = "Opt-in Turn hooks for Claude Code (AGENTS.md is never modified)."
	case AgentCodex:
		cfgPath := filepath.Join(opts.RepoDir, ".codex", "hooks.json")
		res.UpdatedFiles = append(res.UpdatedFiles, cfgPath)
		if !opts.DryRun {
			if err := mergeClaudeStyleHooks(cfgPath, opts.Agent, binaryPath, true); err != nil {
				return InstallResult{}, err
			}
		}
		res.Notice = "Codex verifies local hook hashes: run /hooks inside Codex once to trust .codex/hooks.json (AGENTS.md is never modified)."
	case AgentAgy:
		cfgPath := filepath.Join(opts.RepoDir, ".agents", "hooks.json")
		res.UpdatedFiles = append(res.UpdatedFiles, cfgPath)
		if !opts.DryRun {
			if err := mergeAgyHooks(cfgPath, binaryPath); err != nil {
				return InstallResult{}, err
			}
		}
		res.Notice = "Opt-in agy PreInvocation/Stop hooks for Per Turn snapshots (AGENTS.md is never modified)."
	default:
		return InstallResult{}, fmt.Errorf("unsupported agent %q (supported: agy, claude, codex)", opts.Agent)
	}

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
