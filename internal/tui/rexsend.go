package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/lang/rexlens/internal/snapshot"
)

const (
	bracketedPasteStart = "\x1b[200~"
	bracketedPasteEnd   = "\x1b[201~"
)

type sourcePaneInfo struct {
	SessionID string `json:"session_id"`
	BlockID   string `json:"block_id"`
}

func resolveRexBin() (string, error) {
	bin, err := exec.LookPath("rex")
	if err == nil {
		return bin, nil
	}
	if dir := strings.TrimSpace(os.Getenv("REX_BIN_DIR")); dir != "" {
		cand := filepath.Join(dir, "rex")
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
			return cand, nil
		}
	}
	return "", err
}

func isInsideRex() bool {
	return os.Getenv("REX_BLOCK") != "" || os.Getenv("REX_SESSION") != ""
}

func querySelfRexSession(ctx context.Context) string {
	rexBin, err := resolveRexBin()
	if err != nil {
		return ""
	}
	out, err := exec.CommandContext(ctx, rexBin, "whoami", "--json").Output()
	if err != nil {
		return ""
	}
	var resp struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return ""
	}
	sid := strings.TrimSpace(resp.SessionID)
	if sid == "" || validateTargetID(sid, "session ID") != nil {
		return ""
	}
	return sid
}

func resolveSelfRexSession(ctx context.Context, fallbackSession string) string {
	if s := strings.TrimSpace(os.Getenv("REX_SESSION")); s != "" && validateTargetID(s, "session ID") == nil {
		return s
	}
	if s := strings.TrimSpace(fallbackSession); s != "" && validateTargetID(s, "session ID") == nil {
		return s
	}
	if isInsideRex() {
		return querySelfRexSession(ctx)
	}
	return ""
}

// loadSourcePane resolves the most recent invoking Rex pane from <git-dir>/rexlens/source-pane.json
// when running inside Rex, rejecting self-references and validating recorded blocks against session.view.
func loadSourcePane(ctx context.Context, repoDir, fallbackSession, fallbackBlock string) (string, string) {
	selfBlock := os.Getenv("REX_BLOCK")
	inRex := isInsideRex() || (fallbackSession != "" && fallbackBlock != "")
	selfSession := os.Getenv("REX_SESSION")

	views := map[string][]byte{}
	queried := map[string]bool{}
	queryView := func(sessionID string) []byte {
		if sessionID == "" {
			return nil
		}
		if queried[sessionID] {
			return views[sessionID]
		}
		queried[sessionID] = true
		rexBin, err := resolveRexBin()
		if err != nil {
			return nil
		}
		out, err := exec.CommandContext(ctx, rexBin, "api", "call", "-s", sessionID, "session.view", "{}").Output()
		if err == nil {
			views[sessionID] = out
		}
		return views[sessionID]
	}

	if inRex {
		if selfSession == "" {
			selfSession = resolveSelfRexSession(ctx, fallbackSession)
		}
		stateDir := snapshot.StateDir(ctx, repoDir)
		data, err := os.ReadFile(filepath.Join(stateDir, "source-pane.json"))
		if err == nil {
			var info sourcePaneInfo
			if json.Unmarshal(data, &info) == nil &&
				validateTargetID(info.SessionID, "session ID") == nil &&
				validateTargetID(info.BlockID, "block ID") == nil &&
				info.BlockID != selfBlock {
				if selfSession != "" && info.SessionID != selfSession {
					if vj := queryView(info.SessionID); len(vj) > 0 && blockExistsInView(vj, info.BlockID) {
						return info.SessionID, info.BlockID
					}
				} else if selfSession == "" {
					return info.SessionID, info.BlockID
				} else if vj := queryView(selfSession); len(vj) == 0 || blockExistsInView(vj, info.BlockID) {
					return info.SessionID, info.BlockID
				}
			}
		}
	}

	if fallbackSession != "" && fallbackBlock != "" && fallbackBlock != selfBlock {
		if selfSession == "" || fallbackSession != selfSession {
			return fallbackSession, fallbackBlock
		}
		if vj := queryView(selfSession); len(vj) == 0 || blockExistsInView(vj, fallbackBlock) {
			return fallbackSession, fallbackBlock
		}
	}
	if selfSession == "" && isInsideRex() {
		selfSession = resolveSelfRexSession(ctx, fallbackSession)
	}
	if selfSession != "" && selfBlock != "" {
		if vj := queryView(selfSession); len(vj) > 0 {
			if peer := findPeerBlockID(vj, selfBlock); peer != "" {
				return selfSession, peer
			}
		}
	}
	return "", ""
}

func blockExistsInView(viewJSON []byte, blockID string) bool {
	if blockID == "" {
		return false
	}
	var view rexSessionView
	if err := json.Unmarshal(viewJSON, &view); err != nil {
		return false
	}
	for _, win := range view.Windows {
		for _, layer := range win.Layers {
			for _, blk := range layer.Blocks {
				if blk.BlockID == blockID {
					return true
				}
			}
		}
	}
	return false
}

func validateTargetID(id, label string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || trimmed != id {
		return fmt.Errorf("invalid %s", label)
	}
	if strings.HasPrefix(trimmed, "-") {
		return fmt.Errorf("invalid %s starting with '-'", label)
	}
	for _, r := range trimmed {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("invalid control or whitespace in %s", label)
		}
	}
	return nil
}

// formatBracketedPaste wraps text in ANSI bracketed-paste sequences so target TUI
// agents (agy, claude, codex) insert multi-line review comments into their input box
// without prematurely submitting on embedded newlines.
func formatBracketedPaste(text string) string {
	return bracketedPasteStart + sanitizePastePayload(text) + bracketedPasteEnd
}

// sendToRexPaneWithMode writes text into the target Rex terminal block, optionally
// disabling bracketed paste framing when the target terminal reports mode 2004 off.
func sendToRexPaneWithMode(ctx context.Context, sessionID, blockID, text string, useBracketedPaste bool) error {
	if sessionID == "" || blockID == "" {
		return errors.New("no Rex source pane configured")
	}
	if err := validateTargetID(sessionID, "Rex session ID"); err != nil {
		return err
	}
	if err := validateTargetID(blockID, "Rex block ID"); err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to send")
	}
	rexBin, err := resolveRexBin()
	if err != nil {
		return fmt.Errorf("rex CLI not found in PATH: %w", err)
	}

	payload := sanitizePastePayload(text)
	if useBracketedPaste {
		payload = formatBracketedPaste(text)
	}

	cmd := exec.CommandContext(ctx, rexBin, "send", "-s", sessionID, "-b", blockID)
	cmd.Stdin = strings.NewReader(payload)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("rex send failed (%s): %w", msg, err)
		}
		return fmt.Errorf("rex send failed: %w", err)
	}
	return nil
}

type rexTerminalModesResp struct {
	Modes []struct {
		ANSI   bool   `json:"ansi"`
		Name   string `json:"name"`
		Number int    `json:"number"`
		Set    bool   `json:"set"`
	} `json:"modes"`
}

func parseRexTerminalModes(modesJSON []byte) (bool, bool) {
	var parsed rexTerminalModesResp
	if err := json.Unmarshal(modesJSON, &parsed); err != nil {
		return true, false
	}
	for _, mode := range parsed.Modes {
		if (!mode.ANSI && mode.Number == 2004) || mode.Name == "bracketed_paste" {
			return mode.Set, true
		}
	}
	return true, false
}

func rexPaneBracketedPaste(ctx context.Context, sessionID, blockID string) (bool, bool) {
	if validateTargetID(sessionID, "session ID") != nil || validateTargetID(blockID, "block ID") != nil {
		return true, false
	}
	rexBin, err := resolveRexBin()
	if err != nil {
		return true, false
	}
	out, err := exec.CommandContext(ctx, rexBin, "block", "call", "-s", sessionID, "-b", blockID, "modes", "{}").Output()
	if err != nil {
		return true, false
	}
	return parseRexTerminalModes(out)
}

type rexProgramStatusResp struct {
	Records []struct {
		App          string `json:"app"`
		EffectiveApp string `json:"effective_app"`
		State        string `json:"state"`
	} `json:"records"`
}

func parseRexProgramStatus(statusJSON []byte) (string, string, bool) {
	var parsed rexProgramStatusResp
	if err := json.Unmarshal(statusJSON, &parsed); err != nil || len(parsed.Records) == 0 {
		return "", "", false
	}
	chosen := parsed.Records[0]
	for _, rec := range parsed.Records {
		if rec.State == "working" {
			chosen = rec
			break
		}
		if rec.State == "blocked" && chosen.State != "working" && chosen.State != "blocked" {
			chosen = rec
		}
	}
	if strings.TrimSpace(chosen.State) == "" {
		return "", "", false
	}
	app := strings.TrimSpace(chosen.EffectiveApp)
	if app == "" {
		app = strings.TrimSpace(chosen.App)
	}
	return chosen.State, app, true
}

func rexPaneProgramStatus(ctx context.Context, sessionID, blockID string) (string, string, bool) {
	if validateTargetID(sessionID, "session ID") != nil || validateTargetID(blockID, "block ID") != nil {
		return "", "", false
	}
	rexBin, err := resolveRexBin()
	if err != nil {
		return "", "", false
	}
	out, err := exec.CommandContext(ctx, rexBin, "block", "call", "-s", sessionID, "-b", blockID, "program_status", "{}").Output()
	if err != nil {
		return "", "", false
	}
	return parseRexProgramStatus(out)
}

type rexSessionView struct {
	ActiveWindowID string `json:"active_window_id"`
	Windows        []struct {
		WindowID       string `json:"window_id"`
		FocusedBlockID string `json:"focused_block_id"`
		Layers         []struct {
			LayerID        string `json:"layer_id"`
			Kind           string `json:"kind"`
			FocusedBlockID string `json:"focused_block_id"`
			Blocks         []struct {
				BlockID string `json:"block_id"`
				Label   string `json:"label"`
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

type rexProcEntry struct {
	Name        string   `json:"name"`
	ProcessName string   `json:"process_name"`
	Comm        string   `json:"comm"`
	Command     string   `json:"command"`
	Argv0       string   `json:"argv0"`
	Argv        []string `json:"argv"`
}

type rexTerminalProcess struct {
	Foreground        *rexProcEntry `json:"foreground"`
	Name              string        `json:"name"`
	ProcessName       string        `json:"process_name"`
	Comm              string        `json:"comm"`
	ForegroundProcess string        `json:"foreground_process"`
}

func isRexlensBlockLabel(label string) bool {
	return label == "rexlens" || strings.HasPrefix(label, "rexlens · ")
}

func findPeerBlockID(viewJSON []byte, selfBlockID string) string {
	var view rexSessionView
	if err := json.Unmarshal(viewJSON, &view); err != nil {
		return ""
	}
	searchWindows := func(activeOnly bool) string {
		// Pass 1: prefer focused tiled block in window (window.focused_block_id or legacy layer.focused_block_id).
		for _, win := range view.Windows {
			if activeOnly && view.ActiveWindowID != "" && win.WindowID != view.ActiveWindowID {
				continue
			}
			for _, layer := range win.Layers {
				if layer.Kind != "tiled" {
					continue
				}
				if win.FocusedBlockID != "" && win.FocusedBlockID != selfBlockID {
					for _, blk := range layer.Blocks {
						if blk.BlockID == win.FocusedBlockID && !isRexlensBlockLabel(blk.Label) {
							return win.FocusedBlockID
						}
					}
				}
				if layer.FocusedBlockID != "" && layer.FocusedBlockID != selfBlockID {
					for _, blk := range layer.Blocks {
						if blk.BlockID == layer.FocusedBlockID && !isRexlensBlockLabel(blk.Label) {
							return layer.FocusedBlockID
						}
					}
				}
			}
		}
		// Pass 2: any tiled block other than self or another rexlens pane.
		for _, win := range view.Windows {
			if activeOnly && view.ActiveWindowID != "" && win.WindowID != view.ActiveWindowID {
				continue
			}
			for _, layer := range win.Layers {
				if layer.Kind != "tiled" {
					continue
				}
				for _, blk := range layer.Blocks {
					if blk.BlockID != "" && blk.BlockID != selfBlockID && !isRexlensBlockLabel(blk.Label) {
						return blk.BlockID
					}
				}
			}
		}
		// Pass 3: any non-self block that is not another rexlens pane.
		for _, win := range view.Windows {
			if activeOnly && view.ActiveWindowID != "" && win.WindowID != view.ActiveWindowID {
				continue
			}
			for _, layer := range win.Layers {
				for _, blk := range layer.Blocks {
					if blk.BlockID != "" && blk.BlockID != selfBlockID && !isRexlensBlockLabel(blk.Label) {
						return blk.BlockID
					}
				}
			}
		}
		return ""
	}
	if id := searchWindows(true); id != "" {
		return id
	}
	return searchWindows(false)
}

func parseIdleShellName(procJSON []byte) (string, bool) {
	var proc rexTerminalProcess
	if err := json.Unmarshal(procJSON, &proc); err != nil {
		return "", false
	}
	var raw string
	fromCommandLine := false
	if proc.Foreground != nil {
		if len(proc.Foreground.Argv) > 0 && strings.TrimSpace(proc.Foreground.Argv[0]) != "" {
			raw = proc.Foreground.Argv[0]
		} else {
			for _, cand := range []struct {
				val     string
				cmdLine bool
			}{
				{proc.Foreground.Argv0, false},
				{proc.Foreground.Name, false},
				{proc.Foreground.ProcessName, false},
				{proc.Foreground.Comm, false},
				{proc.Foreground.Command, true},
			} {
				if strings.TrimSpace(cand.val) != "" {
					raw = cand.val
					fromCommandLine = cand.cmdLine
					break
				}
			}
		}
	}
	if raw == "" {
		for _, cand := range []struct {
			val     string
			cmdLine bool
		}{
			{proc.ForegroundProcess, true},
			{proc.Name, false},
			{proc.ProcessName, false},
			{proc.Comm, false},
		} {
			if strings.TrimSpace(cand.val) != "" {
				raw = cand.val
				fromCommandLine = cand.cmdLine
				break
			}
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	exe := raw
	if fromCommandLine || (!strings.ContainsRune(raw, '/') && !strings.ContainsRune(raw, '\\')) {
		words := splitShellWords(raw)
		if len(words) == 0 {
			return "", false
		}
		exe = words[0]
	}
	return classifyShellName(exe)
}

func classifyShellName(exe string) (string, bool) {
	base := strings.ToLower(strings.TrimPrefix(filepath.Base(strings.TrimSpace(exe)), "-"))
	switch base {
	case "zsh", "bash", "sh", "fish", "dash", "tcsh", "csh", "ksh", "mksh", "ash", "nu", "pwsh", "elvish", "xonsh":
		return base, true
	default:
		return base, false
	}
}

func isRexPaneIdleShell(ctx context.Context, sessionID, blockID string) (string, bool) {
	if err := validateTargetID(sessionID, "session ID"); err != nil {
		return "", false
	}
	if err := validateTargetID(blockID, "block ID"); err != nil {
		return "", false
	}
	rexBin, err := resolveRexBin()
	if err != nil {
		return "", false
	}
	cmd := exec.CommandContext(ctx, rexBin, "block", "call", "-s", sessionID, "-b", blockID, "process", "{}")
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return parseIdleShellName(out)
}

func findSelfFloatLayerID(viewJSON []byte, selfBlockID string) string {
	if selfBlockID == "" {
		return ""
	}
	var view rexSessionView
	if err := json.Unmarshal(viewJSON, &view); err != nil {
		return ""
	}
	for _, win := range view.Windows {
		for _, layer := range win.Layers {
			if layer.Kind == "tiled" {
				continue
			}
			for _, blk := range layer.Blocks {
				if blk.BlockID == selfBlockID {
					return layer.LayerID
				}
			}
		}
	}
	return ""
}

// minimizeSelfAndFocusSource minimizes this floating rexlens layer (if running in a Rex float)
// and returns focus to the invoking agent pane using native `rex api call`. Best-effort only.
func minimizeSelfAndFocusSource(ctx context.Context, sourceSession, sourceBlock string) (minimized bool, focused bool) {
	rexBin, err := resolveRexBin()
	if err != nil {
		return false, false
	}

	selfSession := resolveSelfRexSession(ctx, sourceSession)
	selfBlock := os.Getenv("REX_BLOCK")

	if selfSession != "" && selfBlock != "" {
		cmd := exec.CommandContext(ctx, rexBin, "api", "call", "-s", selfSession, "session.view", "{}")
		if out, err := cmd.Output(); err == nil {
			if layerID := findSelfFloatLayerID(out, selfBlock); layerID != "" {
				payload, mErr := json.Marshal(map[string]any{
					"layer_id": layerID,
					"state":    "minimized",
				})
				if mErr == nil {
					if runErr := exec.CommandContext(ctx, rexBin, "api", "call", "-s", selfSession, "session.set_layer_state", string(payload)).Run(); runErr == nil {
						minimized = true
					}
				}
			}
		}
	}

	if sourceSession != "" && sourceBlock != "" {
		payload, mErr := json.Marshal(map[string]any{
			"block_id": sourceBlock,
		})
		if mErr == nil {
			if runErr := exec.CommandContext(ctx, rexBin, "api", "call", "-s", sourceSession, "session.focus_block", string(payload)).Run(); runErr == nil {
				focused = true
			}
		}
	}
	return minimized, focused
}

func isTmuxPaneIdleShell(ctx context.Context, paneID string) (string, bool) {
	if err := validateTargetID(paneID, "tmux pane ID"); err != nil {
		return "", false
	}
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		return "", false
	}
	out, err := exec.CommandContext(ctx, tmuxBin, "display-message", "-t", paneID, "-p", "#{pane_current_command}").Output()
	if err != nil {
		return "", false
	}
	return classifyShellName(string(out))
}

// resolveTmuxTargetPane returns an explicit tmux pane ID or auto-detects the previously active
// tmux pane (`{last}`) when running inside a tmux session/popup.
func resolveTmuxTargetPane(ctx context.Context, explicitPane string) string {
	if p := strings.TrimSpace(explicitPane); p != "" {
		return p
	}
	if os.Getenv("TMUX") == "" {
		return ""
	}
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		return ""
	}

	selfOut, selfErr := exec.CommandContext(ctx, tmuxBin, "display-message", "-p", "#{pane_id}").Output()
	selfPane := ""
	if selfErr == nil {
		selfPane = strings.TrimSpace(string(selfOut))
	}

	lastOut, err := exec.CommandContext(ctx, tmuxBin, "display-message", "-t", "{last}", "-p", "#{pane_id}").Output()
	if err != nil {
		return ""
	}
	lastPane := strings.TrimSpace(string(lastOut))
	if lastPane != "" && lastPane != selfPane {
		return lastPane
	}
	return ""
}

// sendToTmuxPane pastes sanitized text into the target tmux pane using tmux's native
// bracketed paste buffer (`paste-buffer -p -d -r`) without automatically submitting Enter.
func sendToTmuxPane(ctx context.Context, paneID, text string) error {
	if err := validateTargetID(strings.TrimSpace(paneID), "tmux pane ID"); err != nil {
		return errors.New("no valid tmux target pane configured")
	}
	paneID = strings.TrimSpace(paneID)
	sanitized := sanitizePastePayload(text)
	if strings.TrimSpace(sanitized) == "" {
		return errors.New("nothing to send")
	}
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		return fmt.Errorf("tmux CLI not found in PATH: %w", err)
	}

	bufName := fmt.Sprintf("rexlens-%d-%d", os.Getpid(), time.Now().UnixNano())
	loadCmd := exec.CommandContext(ctx, tmuxBin, "load-buffer", "-b", bufName, "-")
	loadCmd.Stdin = strings.NewReader(sanitized)
	var stderr bytes.Buffer
	loadCmd.Stderr = &stderr
	if err := loadCmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("tmux load-buffer failed (%s): %w", msg, err)
		}
		return fmt.Errorf("tmux load-buffer failed: %w", err)
	}

	pasteCmd := exec.CommandContext(ctx, tmuxBin, "paste-buffer", "-p", "-d", "-r", "-b", bufName, "-t", paneID)
	stderr.Reset()
	pasteCmd.Stderr = &stderr
	if err := pasteCmd.Run(); err != nil {
		_ = exec.CommandContext(ctx, tmuxBin, "delete-buffer", "-b", bufName).Run()
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("tmux paste-buffer failed (%s): %w", msg, err)
		}
		return fmt.Errorf("tmux paste-buffer failed: %w", err)
	}

	if selErr := exec.CommandContext(ctx, tmuxBin, "select-pane", "-t", paneID).Run(); selErr != nil {
		return nil
	}
	return nil
}
