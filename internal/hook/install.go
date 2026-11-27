package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lang/rexlens/internal/fsatomic"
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

type agentConfigSpec struct {
	relPath         string
	installNotice   string
	uninstallNotice string
	isAgy           bool
	includeMatcher  bool
}

func specForAgent(agent Agent) (agentConfigSpec, error) {
	switch agent {
	case AgentClaude:
		return agentConfigSpec{
			relPath:         filepath.Join(".claude", "settings.local.json"),
			installNotice:   "Opt-in Turn hooks for Claude Code (AGENTS.md is never modified).",
			uninstallNotice: "Removed rexlens hooks from Claude Code settings.",
		}, nil
	case AgentCodex:
		return agentConfigSpec{
			relPath:         filepath.Join(".codex", "hooks.json"),
			installNotice:   "Codex verifies local hook hashes: run /hooks inside Codex once to trust .codex/hooks.json (AGENTS.md is never modified).",
			uninstallNotice: "Removed rexlens hooks from Codex hooks config.",
			includeMatcher:  true,
		}, nil
	case AgentAgy:
		return agentConfigSpec{
			relPath:         filepath.Join(".agents", "hooks.json"),
			installNotice:   "Opt-in agy PreInvocation/Stop hooks for Per Turn snapshots (AGENTS.md is never modified).",
			uninstallNotice: "Removed rexlens hooks from agy hooks config.",
			isAgy:           true,
		}, nil
	default:
		return agentConfigSpec{}, fmt.Errorf("unsupported agent %q (supported: agy, claude, codex)", agent)
	}
}

// Install configures opt-in lifecycle hooks for the requested agent (agy, claude, or codex).
// It never modifies project source files or AGENTS.md; under DryRun it only reports planned paths.
func Install(opts InstallOptions) (InstallResult, error) {
	spec, err := specForAgent(opts.Agent)
	if err != nil {
		return InstallResult{}, err
	}

	binaryPath := opts.BinaryPath
	if binaryPath == "" {
		binaryPath = "rexlens"
	}

	cfgPath := filepath.Join(opts.RepoDir, spec.relPath)
	res := InstallResult{
		Agent:        opts.Agent,
		DryRun:       opts.DryRun,
		UpdatedFiles: []string{cfgPath},
		Notice:       spec.installNotice,
	}
	if opts.DryRun {
		return res, nil
	}

	if spec.isAgy {
		err = mergeAgyHooks(cfgPath, binaryPath)
	} else {
		err = mergeClaudeStyleHooks(cfgPath, opts.Agent, binaryPath, spec.includeMatcher)
	}
	if err != nil {
		return InstallResult{}, err
	}
	return res, nil
}

// Uninstall removes rexlens (and legacy rexeditor) lifecycle hooks for the requested agent
// without altering unrelated user settings or hooks. Under DryRun it only reports planned changes.
func Uninstall(opts InstallOptions) (InstallResult, error) {
	spec, err := specForAgent(opts.Agent)
	if err != nil {
		return InstallResult{}, err
	}

	cfgPath := filepath.Join(opts.RepoDir, spec.relPath)
	var changed bool
	if spec.isAgy {
		changed, err = uninstallAgyHooks(cfgPath, opts.DryRun)
	} else {
		changed, err = uninstallClaudeStyleHooks(cfgPath, opts.DryRun)
	}
	if err != nil {
		return InstallResult{}, err
	}

	res := InstallResult{
		Agent:        opts.Agent,
		DryRun:       opts.DryRun,
		UpdatedFiles: []string{},
		Notice:       "No rexlens hooks found.",
	}
	if changed {
		res.UpdatedFiles = append(res.UpdatedFiles, cfgPath)
		res.Notice = spec.uninstallNotice
	}
	return res, nil
}

func installLockPath(cfgPath string) string {
	abs, err := filepath.Abs(cfgPath)
	if err != nil {
		abs = filepath.Clean(cfgPath)
	}
	sum := fsatomic.HashBytes([]byte(abs))
	if len(sum) > 16 {
		sum = sum[:16]
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("rexlens-install-%d-%s.lock", os.Getuid(), sum))
}

func withLockedJSONConfig(cfgPath string, createIfMissing, dryRun bool, mutate func(root map[string]any) (bool, error)) (bool, error) {
	changed := false
	err := fsatomic.WithLock(installLockPath(cfgPath), func() error {
		if createIfMissing {
			if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
				return fmt.Errorf("creating hook config dir: %w", err)
			}
		}

		root, exists, err := readJSONConfigIfPresent(cfgPath)
		if err != nil {
			return err
		}
		if !exists {
			if !createIfMissing {
				return nil
			}
			root = map[string]any{}
		}

		mutated, err := mutate(root)
		if err != nil || !mutated {
			return err
		}
		changed = true
		if dryRun {
			return nil
		}
		if len(root) == 0 && !createIfMissing {
			if err := os.Remove(cfgPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("removing empty %q: %w", cfgPath, err)
			}
			return nil
		}
		return fsatomic.WriteJSON(cfgPath, "install", root)
	})
	return changed, err
}

func mergeClaudeStyleHooks(cfgPath string, agent Agent, binaryPath string, includeMatcher bool) error {
	_, err := withLockedJSONConfig(cfgPath, true, false, func(root map[string]any) (bool, error) {
		hooksMap, ok := root["hooks"].(map[string]any)
		if !ok || hooksMap == nil {
			hooksMap = map[string]any{}
		}

		quotedBin := shellQuote(binaryPath)
		startCmd := fmt.Sprintf("%s hook --agent %s --event turn-start", quotedBin, agent)
		endCmd := fmt.Sprintf("%s hook --agent %s --event turn-end", quotedBin, agent)

		hooksMap["UserPromptSubmit"] = upsertHookCommand(hooksMap["UserPromptSubmit"], startCmd, includeMatcher)
		hooksMap["Stop"] = upsertHookCommand(hooksMap["Stop"], endCmd, includeMatcher)
		root["hooks"] = hooksMap
		return true, nil
	})
	return err
}

func upsertHookCommand(existing any, command string, includeMatcher bool) []any {
	entries := []any{}
	if list, ok := existing.([]any); ok {
		for _, item := range list {
			kept, ok, _ := filterWrapperEntryDetailed(item)
			if ok {
				entries = append(entries, kept)
			}
		}
	}

	hookObj := map[string]any{
		"type":    "command",
		"command": command,
		"timeout": 10,
	}
	wrapper := map[string]any{
		"hooks": []any{hookObj},
	}
	if includeMatcher {
		wrapper["matcher"] = ".*"
	}

	return append(entries, wrapper)
}

func filterWrapperEntryDetailed(entry any) (any, bool, bool) {
	m, ok := entry.(map[string]any)
	if !ok {
		return entry, true, false
	}
	rawHooks, hasHooks := m["hooks"].([]any)
	if !hasHooks {
		return entry, true, false
	}
	keptHooks := make([]any, 0, len(rawHooks))
	for _, h := range rawHooks {
		if !hookIsRexlens(h) {
			keptHooks = append(keptHooks, h)
		}
	}
	if len(keptHooks) == 0 {
		return nil, false, len(rawHooks) > 0
	}
	if len(keptHooks) == len(rawHooks) {
		return entry, true, false
	}
	cloned := make(map[string]any, len(m))
	for k, v := range m {
		cloned[k] = v
	}
	cloned["hooks"] = keptHooks
	return cloned, true, true
}

func hookIsRexlens(h any) bool {
	hm, ok := h.(map[string]any)
	if !ok {
		return false
	}
	cmd, ok := hm["command"].(string)
	if !ok {
		return false
	}
	if (strings.Contains(cmd, "rexlens") || strings.Contains(cmd, "rexeditor")) && strings.Contains(cmd, " hook ") {
		return true
	}
	return strings.Contains(cmd, " hook --agent ") && strings.Contains(cmd, "--event turn-")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '/' || c == '@' || c == ':' || c == '-' {
			continue
		}
		safe = false
		break
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func mergeAgyHooks(cfgPath, binaryPath string) error {
	_, err := withLockedJSONConfig(cfgPath, true, false, func(root map[string]any) (bool, error) {
		delete(root, "rexeditor")
		quotedBin := shellQuote(binaryPath)
		// agy runs hook commands with cwd set to the directory containing hooks.json (.agents/),
		// so --repo .. targets the repository root directly.
		root["rexlens"] = map[string]any{
			"PreInvocation": []any{
				map[string]any{
					"type":    "command",
					"command": fmt.Sprintf("%s hook --agent agy --event turn-start --repo ..", quotedBin),
					"timeout": 10,
				},
			},
			"Stop": []any{
				map[string]any{
					"type":    "command",
					"command": fmt.Sprintf("%s hook --agent agy --event turn-end --repo ..", quotedBin),
					"timeout": 10,
				},
			},
		}
		return true, nil
	})
	return err
}

func readJSONConfigIfPresent(cfgPath string) (map[string]any, bool, error) {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("reading %q: %w", cfgPath, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, false, nil
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, false, fmt.Errorf("parsing existing %q: %w", cfgPath, err)
	}
	if root == nil {
		return nil, false, nil
	}
	return root, true, nil
}

func uninstallClaudeStyleHooks(cfgPath string, dryRun bool) (bool, error) {
	return withLockedJSONConfig(cfgPath, false, dryRun, func(root map[string]any) (bool, error) {
		hooksMap, ok := root["hooks"].(map[string]any)
		if !ok || hooksMap == nil {
			return false, nil
		}

		changed := false
		for _, ev := range []string{"UserPromptSubmit", "Stop"} {
			list, hasEv := hooksMap[ev].([]any)
			if !hasEv {
				continue
			}
			kept := make([]any, 0, len(list))
			evChanged := false
			for _, item := range list {
				nextItem, keepWrapper, removed := filterWrapperEntryDetailed(item)
				if removed {
					evChanged = true
				}
				if keepWrapper {
					kept = append(kept, nextItem)
				}
			}
			if !evChanged {
				continue
			}
			changed = true
			if len(kept) == 0 {
				delete(hooksMap, ev)
			} else {
				hooksMap[ev] = kept
			}
		}

		if !changed {
			return false, nil
		}
		if len(hooksMap) == 0 {
			delete(root, "hooks")
		}
		return true, nil
	})
}

func uninstallAgyHooks(cfgPath string, dryRun bool) (bool, error) {
	return withLockedJSONConfig(cfgPath, false, dryRun, func(root map[string]any) (bool, error) {
		_, hasNew := root["rexlens"]
		_, hasLegacy := root["rexeditor"]
		if !hasNew && !hasLegacy {
			return false, nil
		}
		delete(root, "rexlens")
		delete(root, "rexeditor")
		return true, nil
	})
}
