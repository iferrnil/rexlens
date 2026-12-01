package tui

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/fsatomic"
	"github.com/lang/rexlens/internal/snapshot"
)

type reviewedSaveGate struct {
	mu  sync.Mutex
	seq atomic.Uint64
}

func (g *reviewedSaveGate) nextSeq() uint64 {
	if g == nil {
		return 0
	}
	return g.seq.Add(1)
}

func (g *reviewedSaveGate) isSuperseded(seq uint64) bool {
	return g != nil && g.seq.Load() > seq
}

type reviewedStorePayload struct {
	Scopes map[string]map[string]string `json:"scopes"`
}

func reviewedStatePath(ctx context.Context, repoDir string) (string, bool) {
	gitDir := snapshot.GitDir(ctx, repoDir)
	if gitDir == "" {
		return "", false
	}
	info, err := os.Stat(gitDir)
	if err != nil || !info.IsDir() {
		return "", false
	}
	return filepath.Join(gitDir, "rexlens", "reviewed.json"), true
}

func loadReviewedByScope(ctx context.Context, repoDir string) map[snapshot.Scope]map[string]string {
	out := map[snapshot.Scope]map[string]string{}
	path, ok := reviewedStatePath(ctx, repoDir)
	if !ok {
		return out
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return out
	}
	var payload reviewedStorePayload
	if err := json.Unmarshal(data, &payload); err != nil || len(payload.Scopes) == 0 {
		return out
	}
	for sc, files := range payload.Scopes {
		if sc == "" || len(files) == 0 {
			continue
		}
		copied := make(map[string]string, len(files))
		for p, d := range files {
			if p != "" && d != "" {
				copied[p] = d
			}
		}
		if len(copied) > 0 {
			out[snapshot.Scope(sc)] = copied
		}
	}
	return out
}

func saveReviewedScopeCmd(repoDir string, scope snapshot.Scope, scopeFiles map[string]string, gate *reviewedSaveGate, seq uint64) tea.Cmd {
	snap := maps.Clone(scopeFiles)
	return func() tea.Msg {
		if gate != nil {
			gate.mu.Lock()
			defer gate.mu.Unlock()
			if gate.isSuperseded(seq) {
				return nil
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		path, ok := reviewedStatePath(ctx, repoDir)
		if !ok {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil
		}
		_ = fsatomic.WithLockContext(ctx, path+".lock", func() error {
			if gate != nil && gate.isSuperseded(seq) {
				return nil
			}
			payload := reviewedStorePayload{Scopes: map[string]map[string]string{}}
			if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
				if json.Unmarshal(data, &payload) != nil || payload.Scopes == nil {
					payload.Scopes = map[string]map[string]string{}
				}
			}

			scKey := string(scope)
			cleaned := make(map[string]string, len(snap))
			for p, d := range snap {
				if p != "" && d != "" {
					cleaned[p] = d
				}
			}
			if len(cleaned) > 0 {
				payload.Scopes[scKey] = cleaned
			} else {
				delete(payload.Scopes, scKey)
			}

			return fsatomic.WriteJSON(path, payload)
		})
		return nil
	}
}
