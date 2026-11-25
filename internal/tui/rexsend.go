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

	"github.com/lang/rexeditor/internal/snapshot"
)

const (
	bracketedPasteStart = "\x1b[200~"
	bracketedPasteEnd   = "\x1b[201~"
)

type sourcePaneInfo struct {
	SessionID string `json:"session_id"`
	BlockID   string `json:"block_id"`
}

// loadSourcePane resolves the most recent invoking Rex pane from <git-dir>/rexeditor/source-pane.json,
// falling back to startup CLI flags or auto-detecting a peer block in the current Rex session.
func loadSourcePane(ctx context.Context, repoDir, fallbackSession, fallbackBlock string) (string, string) {
	stateDir := snapshot.StateDir(ctx, repoDir)
	data, err := os.ReadFile(filepath.Join(stateDir, "source-pane.json"))
	if err == nil {
		var info sourcePaneInfo
		if json.Unmarshal(data, &info) == nil && info.SessionID != "" && info.BlockID != "" {
			return info.SessionID, info.BlockID
		}
	}
	if fallbackSession != "" && fallbackBlock != "" {
		return fallbackSession, fallbackBlock
	}
	selfSession := os.Getenv("REX_SESSION")
	selfBlock := os.Getenv("REX_BLOCK")
	if selfSession != "" && selfBlock != "" {
		if rexBin, err := exec.LookPath("rex"); err == nil {
			cmd := exec.CommandContext(ctx, rexBin, "api", "call", "-s", selfSession, "session.view", "{}")
			if out, err := cmd.Output(); err == nil {
				if peer := findPeerBlockID(out, selfBlock); peer != "" {
					return selfSession, peer
				}
			}
		}
	}
	return fallbackSession, fallbackBlock
}

// formatBracketedPaste wraps text in ANSI bracketed-paste sequences so target TUI
// agents (agy, claude, codex) insert multi-line review comments into their input box
// without prematurely submitting on embedded newlines.
func formatBracketedPaste(text string) string {
	sanitized := strings.ReplaceAll(text, bracketedPasteEnd, "")
	return bracketedPasteStart + sanitized + bracketedPasteEnd
}

// sendToRexPane writes text into the target Rex terminal block using the native
// `rex send` CLI wrapped in bracketed paste.
func sendToRexPane(ctx context.Context, sessionID, blockID, text string) error {
	if sessionID == "" || blockID == "" {
		return errors.New("no Rex source pane configured")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to send")
	}
	rexBin, err := exec.LookPath("rex")
	if err != nil {
		return fmt.Errorf("rex CLI not found in PATH: %w", err)
	}

	cmd := exec.CommandContext(ctx, rexBin, "send", "-s", sessionID, "-b", blockID)
	cmd.Stdin = strings.NewReader(formatBracketedPaste(text))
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

type rexSessionView struct {
	ActiveWindowID string `json:"active_window_id"`
	Windows        []struct {
		WindowID string `json:"window_id"`
		Layers   []struct {
			LayerID        string `json:"layer_id"`
			Kind           string `json:"kind"`
			FocusedBlockID string `json:"focused_block_id"`
			Blocks         []struct {
				BlockID string `json:"block_id"`
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

type rexProcEntry struct {
	Name        string   `json:"name"`
	ProcessName string   `json:"process_name"`
	Comm        string   `json:"comm"`
	Command     string   `json:"command"`
	Argv        []string `json:"argv"`
}

type rexTerminalProcess struct {
	Foreground        *rexProcEntry `json:"foreground"`
	Name              string        `json:"name"`
	ProcessName       string        `json:"process_name"`
	Comm              string        `json:"comm"`
	ForegroundProcess string        `json:"foreground_process"`
}

func findPeerBlockID(viewJSON []byte, selfBlockID string) string {
	var view rexSessionView
	if err := json.Unmarshal(viewJSON, &view); err != nil {
		return ""
	}
	searchWindows := func(activeOnly bool) string {
		// Pass 1: prefer focused tiled block in window.
		for _, win := range view.Windows {
			if activeOnly && view.ActiveWindowID != "" && win.WindowID != view.ActiveWindowID {
				continue
			}
			for _, layer := range win.Layers {
				if layer.Kind == "tiled" && layer.FocusedBlockID != "" && layer.FocusedBlockID != selfBlockID {
					return layer.FocusedBlockID
				}
			}
		}
		// Pass 2: any tiled block other than self.
		for _, win := range view.Windows {
			if activeOnly && view.ActiveWindowID != "" && win.WindowID != view.ActiveWindowID {
				continue
			}
			for _, layer := range win.Layers {
				if layer.Kind != "tiled" {
					continue
				}
				for _, blk := range layer.Blocks {
					if blk.BlockID != "" && blk.BlockID != selfBlockID {
						return blk.BlockID
					}
				}
			}
		}
		// Pass 3: any non-self block.
		for _, win := range view.Windows {
			if activeOnly && view.ActiveWindowID != "" && win.WindowID != view.ActiveWindowID {
				continue
			}
			for _, layer := range win.Layers {
				for _, blk := range layer.Blocks {
					if blk.BlockID != "" && blk.BlockID != selfBlockID {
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
	if proc.Foreground != nil {
		for _, cand := range []string{
			proc.Foreground.Name,
			proc.Foreground.ProcessName,
			proc.Foreground.Comm,
			proc.Foreground.Command,
		} {
			if strings.TrimSpace(cand) != "" {
				raw = cand
				break
			}
		}
		if raw == "" && len(proc.Foreground.Argv) > 0 {
			raw = proc.Foreground.Argv[0]
		}
	}
	if raw == "" {
		for _, cand := range []string{proc.ForegroundProcess, proc.Name, proc.ProcessName, proc.Comm} {
			if strings.TrimSpace(cand) != "" {
				raw = cand
				break
			}
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return "", false
	}
	base := strings.ToLower(strings.TrimPrefix(filepath.Base(fields[0]), "-"))
	switch base {
	case "zsh", "bash", "sh", "fish", "dash", "tcsh":
		return base, true
	default:
		return base, false
	}
}

func isRexPaneIdleShell(ctx context.Context, sessionID, blockID string) (string, bool) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(blockID) == "" {
		return "", false
	}
	rexBin, err := exec.LookPath("rex")
	if err != nil {
		return "", false
	}
	cmd := exec.CommandContext(ctx, rexBin, "block", "call", "-s", sessionID, "-b", blockID, "com.superlogical.terminal.process", "{}")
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

// minimizeSelfAndFocusSource minimizes this floating rexeditor layer (if running in a Rex float)
// and returns focus to the invoking agent pane using native `rex api call`. Best-effort only.
func minimizeSelfAndFocusSource(ctx context.Context, sourceSession, sourceBlock string) bool {
	rexBin, err := exec.LookPath("rex")
	if err != nil {
		return false
	}

	selfSession := os.Getenv("REX_SESSION")
	selfBlock := os.Getenv("REX_BLOCK")
	minimized := false

	if selfSession != "" && selfBlock != "" {
		cmd := exec.CommandContext(ctx, rexBin, "api", "call", "-s", selfSession, "session.view", "{}")
		if out, err := cmd.Output(); err == nil {
			if layerID := findSelfFloatLayerID(out, selfBlock); layerID != "" {
				payload, mErr := json.Marshal(map[string]any{
					"layer_id": layerID,
					"state":    "minimized",
				})
				if mErr == nil {
					_ = exec.CommandContext(ctx, rexBin, "api", "call", "-s", selfSession, "session.set_layer_state", string(payload)).Run()
					minimized = true
				}
			}
		}
	}

	if sourceSession != "" && sourceBlock != "" {
		payload, mErr := json.Marshal(map[string]any{
			"block_id": sourceBlock,
		})
		if mErr == nil {
			_ = exec.CommandContext(ctx, rexBin, "api", "call", "-s", sourceSession, "session.focus_block", string(payload)).Run()
		}
	}
	return minimized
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

	selfOut, _ := exec.CommandContext(ctx, tmuxBin, "display-message", "-p", "#{pane_id}").Output()
	selfPane := strings.TrimSpace(string(selfOut))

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

// sendToTmuxPane pastes text into the target tmux pane using tmux's native bracketed paste
// buffer (`paste-buffer -p -d`) without automatically submitting Enter.
func sendToTmuxPane(ctx context.Context, paneID, text string) error {
	if strings.TrimSpace(paneID) == "" {
		return errors.New("no tmux target pane configured")
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("nothing to send")
	}
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		return fmt.Errorf("tmux CLI not found in PATH: %w", err)
	}

	const bufName = "rexeditor-review"
	loadCmd := exec.CommandContext(ctx, tmuxBin, "load-buffer", "-b", bufName, "-")
	loadCmd.Stdin = strings.NewReader(text)
	var stderr bytes.Buffer
	loadCmd.Stderr = &stderr
	if err := loadCmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("tmux load-buffer failed (%s): %w", msg, err)
		}
		return fmt.Errorf("tmux load-buffer failed: %w", err)
	}

	pasteCmd := exec.CommandContext(ctx, tmuxBin, "paste-buffer", "-p", "-d", "-b", bufName, "-t", paneID)
	stderr.Reset()
	pasteCmd.Stderr = &stderr
	if err := pasteCmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("tmux paste-buffer failed (%s): %w", msg, err)
		}
		return fmt.Errorf("tmux paste-buffer failed: %w", err)
	}

	_ = exec.CommandContext(ctx, tmuxBin, "select-pane", "-t", paneID).Run()
	return nil
}
