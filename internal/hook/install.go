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

func installLockPath(cfgPath string) string {
	abs, err := filepath.Abs(cfgPath)
	if err != nil {
		abs = filepath.Clean(cfgPath)
	}
	sum := fsatomic.HashBytes([]byte(abs))
	if len(sum) > 16 {
		sum = sum[:16]
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("rexeditor-install-%d-%s.lock", os.Getuid(), sum))
}

func mergeClaudeStyleHooks(cfgPath string, agent Agent, binaryPath string, includeMatcher bool) error {
	return fsatomic.WithLock(installLockPath(cfgPath), func() error {
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			return fmt.Errorf("creating hook config dir: %w", err)
		}

		root := map[string]any{}
		if data, err := os.ReadFile(cfgPath); err == nil && len(bytesTrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &root); err != nil {
				return fmt.Errorf("parsing existing %q: %w", cfgPath, err)
			}
			if root == nil {
				root = map[string]any{}
			}
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("reading %q: %w", cfgPath, err)
		}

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

		return writeJSONAtomic(cfgPath, root)
	})
}

func upsertHookCommand(existing any, command string, includeMatcher bool) []any {
	entries := []any{}
	if list, ok := existing.([]any); ok {
		for _, item := range list {
			kept, ok := filterWrapperEntry(item)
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

func filterWrapperEntry(entry any) (any, bool) {
	m, ok := entry.(map[string]any)
	if !ok {
		return entry, true
	}
	rawHooks, hasHooks := m["hooks"].([]any)
	if !hasHooks {
		return entry, true
	}
	keptHooks := make([]any, 0, len(rawHooks))
	for _, h := range rawHooks {
		if !hookIsRexeditor(h) {
			keptHooks = append(keptHooks, h)
		}
	}
	if len(keptHooks) == 0 {
		return nil, false
	}
	if len(keptHooks) == len(rawHooks) {
		return entry, true
	}
	cloned := make(map[string]any, len(m))
	for k, v := range m {
		cloned[k] = v
	}
	cloned["hooks"] = keptHooks
	return cloned, true
}

func hookIsRexeditor(h any) bool {
	hm, ok := h.(map[string]any)
	if !ok {
		return false
	}
	cmd, ok := hm["command"].(string)
	if !ok {
		return false
	}
	if strings.Contains(cmd, "rexeditor") && strings.Contains(cmd, " hook ") {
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
	return fsatomic.WithLock(installLockPath(cfgPath), func() error {
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			return fmt.Errorf("creating agy hooks dir: %w", err)
		}

		root := map[string]any{}
		if data, err := os.ReadFile(cfgPath); err == nil && len(bytesTrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &root); err != nil {
				return fmt.Errorf("parsing existing %q: %w", cfgPath, err)
			}
			if root == nil {
				root = map[string]any{}
			}
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("reading %q: %w", cfgPath, err)
		}

		quotedBin := shellQuote(binaryPath)
		// agy runs hook commands with cwd set to the directory containing hooks.json (.agents/),
		// so --repo .. targets the repository root directly.
		root["rexeditor"] = map[string]any{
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

		return writeJSONAtomic(cfgPath, root)
	})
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
