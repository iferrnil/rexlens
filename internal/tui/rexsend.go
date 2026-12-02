package tui

import (
	"bytes"
	"cmp"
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
	if dir := strings.TrimSpace(os.Getenv("REX_BIN_DIR")); dir != "" {
		cand := filepath.Join(dir, "rex")
		if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return cand, nil
		}
	}
	return exec.LookPath("rex")
}

func isInsideRex() bool {
	return os.Getenv("REX_BLOCK") != "" || os.Getenv("REX_SESSION") != ""
}

func rexAPICall(ctx context.Context, sessionID, method string, payload any) ([]byte, error) {
	if err := validateTargetID(sessionID, "session ID"); err != nil {
		return nil, err
	}
	rexBin, err := resolveRexBin()
	if err != nil {
		return nil, err
	}
	body := "{}"
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = string(raw)
	}
	return exec.CommandContext(ctx, rexBin, "api", "call", "-s", sessionID, method, body).Output()
}

func rexBlockCall(ctx context.Context, sessionID, blockID, method string) ([]byte, error) {
	if err := validateTargetID(sessionID, "session ID"); err != nil {
		return nil, err
	}
	if err := validateTargetID(blockID, "block ID"); err != nil {
		return nil, err
	}
	rexBin, err := resolveRexBin()
	if err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, rexBin, "block", "call", "-s", sessionID, "-b", blockID, method, "{}").Output()
}

func runCmdWithStderr(ctx context.Context, label, stdin, bin string, args ...string) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%s failed (%s): %w", label, msg, err)
		}
		return fmt.Errorf("%s failed: %w", label, err)
	}
	return nil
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
	if isInsideRex() {
		if s := querySelfRexSession(ctx); s != "" {
			return s
		}
	}
	if s := strings.TrimSpace(fallbackSession); s != "" && validateTargetID(s, "session ID") == nil {
		return s
	}
	return ""
}

// loadSourcePane resolves the most recent invoking Rex pane from <git-dir>/rexlens/source-pane.json
// when running inside Rex, rejecting self-references and validating recorded blocks against session.view.
func loadSourcePane(ctx context.Context, repoDir, fallbackSession, fallbackBlock string) (string, string) {
	selfBlock := strings.TrimSpace(os.Getenv("REX_BLOCK"))
	fallbackSession = strings.TrimSpace(fallbackSession)
	fallbackBlock = strings.TrimSpace(fallbackBlock)
	validFallback := fallbackSession != "" && fallbackBlock != "" &&
		validateTargetID(fallbackSession, "session ID") == nil &&
		validateTargetID(fallbackBlock, "block ID") == nil

	inRex := isInsideRex() || validFallback
	selfSession := strings.TrimSpace(os.Getenv("REX_SESSION"))
	if selfSession != "" && validateTargetID(selfSession, "session ID") != nil {
		selfSession = ""
	}

	views := map[string]*rexSessionView{}
	queryView := func(sessionID string) *rexSessionView {
		if sessionID == "" {
			return nil
		}
		if v, ok := views[sessionID]; ok {
			return v
		}
		var v *rexSessionView
		if out, err := rexAPICall(ctx, sessionID, "session.view", nil); err == nil {
			v = parseSessionView(out)
		}
		views[sessionID] = v
		return v
	}

	validateCandidate := func(sessID, blkID string) bool {
		if blkID == selfBlock {
			return false
		}
		if selfSession != "" && sessID != selfSession {
			v := queryView(sessID)
			return v != nil && v.hasBlock(blkID)
		}
		if selfSession == "" {
			return true
		}
		v := queryView(selfSession)
		return v == nil || v.hasBlock(blkID)
	}

	if inRex {
		if selfSession == "" {
			selfSession = resolveSelfRexSession(ctx, fallbackSession)
		}
		stateDir := snapshot.StateDir(ctx, repoDir)
		if data, err := os.ReadFile(filepath.Join(stateDir, "source-pane.json")); err == nil {
			var info sourcePaneInfo
			if json.Unmarshal(data, &info) == nil &&
				validateTargetID(info.SessionID, "session ID") == nil &&
				validateTargetID(info.BlockID, "block ID") == nil &&
				validateCandidate(info.SessionID, info.BlockID) {
				return info.SessionID, info.BlockID
			}
		}
	}

	if validFallback && validateCandidate(fallbackSession, fallbackBlock) {
		return fallbackSession, fallbackBlock
	}
	if selfSession != "" && selfBlock != "" {
		if peer := queryView(selfSession).findPeerBlockID(selfBlock); peer != "" {
			return selfSession, peer
		}
	}
	return "", ""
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

// sendRexPasteEvent dispatches a native Rex `block.event` paste input event over stdin,
// allowing the Rex terminal backend to apply the pane's active paste/bracketed-paste semantics.
func sendRexPasteEvent(ctx context.Context, sessionID, blockID, payload string) error {
	if sessionID == "" || blockID == "" {
		return errors.New("no Rex source pane configured")
	}
	if err := validateTargetID(sessionID, "Rex session ID"); err != nil {
		return err
	}
	if err := validateTargetID(blockID, "Rex block ID"); err != nil {
		return err
	}
	rexBin, err := resolveRexBin()
	if err != nil {
		return fmt.Errorf("rex CLI not found in PATH: %w", err)
	}
	body, err := json.Marshal(map[string]any{
		"session_id": sessionID,
		"block_id":   blockID,
		"event": map[string]any{
			"type": "paste",
			"payload": map[string]any{
				"text": payload,
			},
		},
	})
	if err != nil {
		return err
	}
	return runCmdWithStderr(ctx, "rex block.event paste", string(body), rexBin, "api", "call", "-s", sessionID, "block.event", "-")
}

// sendToRexPane prefers Rex's native `block.event` (`type: "paste"`) API and falls back
// to querying `modes` + legacy `rex send` framing only on older Rex servers.
func sendToRexPane(ctx context.Context, sessionID, blockID, text string) error {
	payload := sanitizePastePayload(text)
	if strings.TrimSpace(payload) == "" {
		return errors.New("nothing to send")
	}
	primaryErr := sendRexPasteEvent(ctx, sessionID, blockID, payload)
	if primaryErr == nil {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, time.Second)
	bpEnabled, bpKnown := rexPaneBracketedPaste(probeCtx, sessionID, blockID)
	cancel()
	if fallbackErr := sendToRexPaneWithMode(ctx, sessionID, blockID, text, !bpKnown || bpEnabled); fallbackErr == nil {
		return nil
	}
	return primaryErr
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
	payload := sanitizePastePayload(text)
	if strings.TrimSpace(payload) == "" {
		return errors.New("nothing to send")
	}
	rexBin, err := resolveRexBin()
	if err != nil {
		return fmt.Errorf("rex CLI not found in PATH: %w", err)
	}

	if useBracketedPaste {
		payload = bracketedPasteStart + payload + bracketedPasteEnd
	}
	return runCmdWithStderr(ctx, "rex send", payload, rexBin, "send", "-s", sessionID, "-b", blockID)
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
	out, err := rexBlockCall(ctx, sessionID, blockID, "modes")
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
	app := cmp.Or(strings.TrimSpace(chosen.EffectiveApp), strings.TrimSpace(chosen.App))
	return chosen.State, app, true
}

func rexPaneProgramStatus(ctx context.Context, sessionID, blockID string) (string, string, bool) {
	out, err := rexBlockCall(ctx, sessionID, blockID, "program_status")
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

func parseSessionView(viewJSON []byte) *rexSessionView {
	var view rexSessionView
	if len(viewJSON) == 0 || json.Unmarshal(viewJSON, &view) != nil {
		return nil
	}
	return &view
}

func (v *rexSessionView) hasBlock(blockID string) bool {
	if v == nil || blockID == "" {
		return false
	}
	for _, win := range v.Windows {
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

func (v *rexSessionView) selfFloatLayerID(selfBlockID string) string {
	if v == nil || selfBlockID == "" {
		return ""
	}
	for _, win := range v.Windows {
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

func isRexlensBlockLabel(label string) bool {
	return label == "rexlens" || strings.HasPrefix(label, "rexlens · ")
}

func (v *rexSessionView) findPeerBlockID(selfBlockID string) string {
	if v == nil {
		return ""
	}
	searchWindows := func(activeOnly bool) string {
		var layerFocused, firstTiled, firstAny string
		for _, win := range v.Windows {
			if activeOnly && v.ActiveWindowID != "" && win.WindowID != v.ActiveWindowID {
				continue
			}
			for _, layer := range win.Layers {
				for _, blk := range layer.Blocks {
					if blk.BlockID == "" || blk.BlockID == selfBlockID || isRexlensBlockLabel(blk.Label) {
						continue
					}
					if layer.Kind == "tiled" {
						if blk.BlockID == win.FocusedBlockID {
							return blk.BlockID
						}
						if layerFocused == "" && blk.BlockID == layer.FocusedBlockID {
							layerFocused = blk.BlockID
						}
						if firstTiled == "" {
							firstTiled = blk.BlockID
						}
					} else if firstAny == "" {
						firstAny = blk.BlockID
					}
				}
			}
		}
		return cmp.Or(layerFocused, firstTiled, firstAny)
	}
	return cmp.Or(searchWindows(true), searchWindows(false))
}

func findPeerBlockID(viewJSON []byte, selfBlockID string) string {
	return parseSessionView(viewJSON).findPeerBlockID(selfBlockID)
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
	Child             *rexProcEntry `json:"child"`
	Name              string        `json:"name"`
	ProcessName       string        `json:"process_name"`
	Comm              string        `json:"comm"`
	ForegroundProcess string        `json:"foreground_process"`
}

func parseIdleShellName(procJSON []byte) (string, bool) {
	var proc rexTerminalProcess
	if err := json.Unmarshal(procJSON, &proc); err != nil {
		return "", false
	}
	type candidate struct {
		val     string
		cmdLine bool
	}
	cands := make([]candidate, 0, 16)
	appendEntry := func(entry *rexProcEntry) {
		if entry == nil {
			return
		}
		if len(entry.Argv) > 0 {
			cands = append(cands, candidate{entry.Argv[0], false})
		}
		cands = append(cands,
			candidate{entry.Argv0, false},
			candidate{entry.Name, false},
			candidate{entry.ProcessName, false},
			candidate{entry.Comm, false},
			candidate{entry.Command, true},
		)
	}
	appendEntry(proc.Foreground)
	appendEntry(proc.Child)
	cands = append(cands,
		candidate{proc.ForegroundProcess, true},
		candidate{proc.Name, false},
		candidate{proc.ProcessName, false},
		candidate{proc.Comm, false},
	)

	var raw string
	fromCommandLine := false
	for _, cand := range cands {
		if v := strings.TrimSpace(cand.val); v != "" {
			raw = v
			fromCommandLine = cand.cmdLine
			break
		}
	}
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
	out, err := rexBlockCall(ctx, sessionID, blockID, "process")
	if err != nil {
		return "", false
	}
	return parseIdleShellName(out)
}

// minimizeSelfAndFocusSource minimizes this floating rexlens layer (if running in a Rex float)
// and returns focus to the invoking agent pane using native `rex api call`. Best-effort only.
func minimizeSelfAndFocusSource(ctx context.Context, sourceSession, sourceBlock string) (minimized bool, focused bool) {
	selfSession := resolveSelfRexSession(ctx, sourceSession)
	selfBlock := os.Getenv("REX_BLOCK")

	if selfSession != "" && selfBlock != "" {
		if out, err := rexAPICall(ctx, selfSession, "session.view", nil); err == nil {
			if layerID := parseSessionView(out).selfFloatLayerID(selfBlock); layerID != "" {
				if _, err := rexAPICall(ctx, selfSession, "session.set_layer_state", map[string]any{
					"layer_id": layerID,
					"state":    "minimized",
				}); err == nil {
					minimized = true
				}
			}
		}
	}

	if sourceSession != "" && validateTargetID(sourceBlock, "block ID") == nil {
		if _, err := rexAPICall(ctx, sourceSession, "session.focus_block", map[string]any{
			"block_id": sourceBlock,
		}); err == nil {
			focused = true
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
	paneID = strings.TrimSpace(paneID)
	if err := validateTargetID(paneID, "tmux pane ID"); err != nil {
		return errors.New("no valid tmux target pane configured")
	}
	sanitized := sanitizePastePayload(text)
	if strings.TrimSpace(sanitized) == "" {
		return errors.New("nothing to send")
	}
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		return fmt.Errorf("tmux CLI not found in PATH: %w", err)
	}

	bufName := fmt.Sprintf("rexlens-%d-%d", os.Getpid(), time.Now().UnixNano())
	if err := runCmdWithStderr(ctx, "tmux load-buffer", sanitized, tmuxBin, "load-buffer", "-b", bufName, "-"); err != nil {
		return err
	}
	if err := runCmdWithStderr(ctx, "tmux paste-buffer", "", tmuxBin, "paste-buffer", "-p", "-d", "-r", "-b", bufName, "-t", paneID); err != nil {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		_ = exec.CommandContext(cleanupCtx, tmuxBin, "delete-buffer", "-b", bufName).Run()
		cleanupCancel()
		return err
	}

	_ = exec.CommandContext(ctx, tmuxBin, "select-pane", "-t", paneID).Run()
	return nil
}
