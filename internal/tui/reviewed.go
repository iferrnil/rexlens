package tui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/lang/rexlens/internal/fsatomic"
	"github.com/lang/rexlens/internal/snapshot"
)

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

func saveReviewedEntryCmd(repoDir string, scope snapshot.Scope, relPath, digest string, marked bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()

		path, ok := reviewedStatePath(ctx, repoDir)
		if !ok || relPath == "" {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil
		}
		_ = fsatomic.WithLockContext(ctx, path+".lock", func() error {
			payload := reviewedStorePayload{Scopes: map[string]map[string]string{}}
			if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
				if json.Unmarshal(data, &payload) != nil || payload.Scopes == nil {
					payload.Scopes = map[string]map[string]string{}
				}
			}

			scKey := string(scope)
			if marked {
				if digest == "" {
					return nil
				}
				if payload.Scopes[scKey] == nil {
					payload.Scopes[scKey] = map[string]string{}
				}
				payload.Scopes[scKey][relPath] = digest
			} else if payload.Scopes[scKey] != nil {
				delete(payload.Scopes[scKey], relPath)
				if len(payload.Scopes[scKey]) == 0 {
					delete(payload.Scopes, scKey)
				}
			}

			raw, err := json.MarshalIndent(payload, "", "  ")
			if err != nil {
				return err
			}
			raw = append(raw, '\n')
			_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
				Path:    path,
				Content: raw,
				Actor:   "tui",
			})
			return err
		})
		return nil
	}
}
