// Package hook implements the unified agent lifecycle hook entrypoint for agy, Claude Code, and Codex.
package hook

import (
	"context"
	"fmt"
	"time"

	"github.com/lang/rexlens/internal/snapshot"
)

// agyOpenTurnMaxAge caps how long an unclosed agy turn is reused across mid-turn
// PreInvocation model calls. Older unclosed turns are treated as interrupted and closed.
const agyOpenTurnMaxAge = 30 * time.Minute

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
		// agy fires PreInvocation before every model call within a single turn.
		// Reuse the active unclosed agy turn instead of repeatedly snapshotting and splitting it.
		if req.Agent == AgentAgy && hasActiveAgyTurn(req.RepoDir, time.Now().UTC()) {
			return nil
		}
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

func hasActiveAgyTurn(repoDir string, now time.Time) bool {
	hist, err := snapshot.LoadTurnHistory(repoDir)
	if err != nil || len(hist.Turns) == 0 {
		return false
	}
	last := hist.Turns[len(hist.Turns)-1]
	if last.Agent != string(AgentAgy) || last.EndTree != "" {
		return false
	}
	if last.StartedAt.IsZero() {
		return false
	}
	age := now.Sub(last.StartedAt)
	return age >= 0 && age < agyOpenTurnMaxAge
}
