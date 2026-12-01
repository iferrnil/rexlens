// Package hook implements the unified agent lifecycle hook entrypoint for agy, Claude Code, and Codex.
package hook

import (
	"context"
	"fmt"

	"github.com/lang/rexlens/internal/snapshot"
)

// Agent identifies a supported coding agent CLI.
type Agent string

// Supported coding agent identifiers.
const (
	AgentAgy    Agent = "agy"
	AgentClaude Agent = "claude"
	AgentCodex  Agent = "codex"
)

// AllAgents lists all supported coding agents in default install order.
var AllAgents = []Agent{AgentAgy, AgentClaude, AgentCodex}

// Event identifies a normalized turn lifecycle event.
type Event string

// Supported normalized hook events.
const (
	EventTurnStart Event = "turn-start"
	EventTurnEnd   Event = "turn-end"
)

// Request carries the normalized parameters for a hook invocation.
type Request struct {
	Agent   Agent
	Event   Event
	RepoDir string
}

// Handle processes a single hook event and updates the temporary worktree snapshot.
func Handle(ctx context.Context, req Request) error {
	if _, err := specForAgent(req.Agent); err != nil {
		return err
	}

	switch req.Event {
	case EventTurnStart:
		if _, err := snapshot.RecordTurnStart(ctx, req.RepoDir, string(req.Agent)); err != nil {
			return fmt.Errorf("recording turn start: %w", err)
		}
	case EventTurnEnd:
		if _, err := snapshot.RecordTurnEnd(ctx, req.RepoDir, string(req.Agent)); err != nil {
			return fmt.Errorf("recording turn end: %w", err)
		}
	default:
		return fmt.Errorf("unsupported hook event %q", req.Event)
	}

	return nil
}
