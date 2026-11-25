// Package hook implements the unified agent lifecycle hook entrypoint for agy, Claude Code, and Codex.
package hook

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Agent identifies a supported coding agent CLI.
type Agent string

// Supported coding agent identifiers.
const (
	AgentAgy    Agent = "agy"
	AgentClaude Agent = "claude"
	AgentCodex  Agent = "codex"
)

// Event identifies a normalized turn lifecycle event.
type Event string

// Supported normalized hook events.
const (
	EventTurnStart Event = "turn-start"
	EventTurnEnd   Event = "turn-end"
	EventAfterEdit Event = "after-edit"
)

// Request carries the normalized parameters for a hook invocation.
type Request struct {
	Agent   Agent
	Event   Event
	RepoDir string
}

// Handle processes a single hook event.
// Phase 1 scaffold: validates inputs and records the event timestamp under .git/rexeditor/;
// background temp-index snapshotting and Fresh status notification will plug in here.
func Handle(_ context.Context, req Request) error {
	switch req.Agent {
	case AgentAgy, AgentClaude, AgentCodex:
	default:
		return fmt.Errorf("unsupported agent %q (supported: agy, claude, codex)", req.Agent)
	}

	switch req.Event {
	case EventTurnStart, EventTurnEnd, EventAfterEdit:
	default:
		return fmt.Errorf("unsupported hook event %q", req.Event)
	}

	stateDir := filepath.Join(req.RepoDir, ".git", "rexeditor")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return fmt.Errorf("creating hook state dir: %w", err)
	}

	marker := filepath.Join(stateDir, "last-event")
	line := fmt.Sprintf("%s %s %s\n", time.Now().UTC().Format(time.RFC3339), req.Agent, req.Event)
	if err := os.WriteFile(marker, []byte(line), 0o644); err != nil {
		return fmt.Errorf("writing hook marker: %w", err)
	}

	return nil
}
