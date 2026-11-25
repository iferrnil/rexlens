// Package comments manages the file-based review comment contract under .git/rexeditor/comments.json.
package comments

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lang/rexeditor/internal/fsatomic"
)

// Side indicates which side of a diff a comment is anchored to.
type Side string

// Supported diff sides for comment anchors.
const (
	SideOld Side = "old"
	SideNew Side = "new"
)

// Status tracks the lifecycle of a review comment.
type Status string

// Supported review comment lifecycle states.
const (
	StatusOpen     Status = "open"
	StatusSent     Status = "sent"
	StatusResolved Status = "resolved"
	StatusStale    Status = "stale"
)

// Kind describes the reviewer's intent for a comment so coding agents know whether
// to modify code or answer a question without touching code.
type Kind string

// Supported comment intent kinds.
const (
	KindIssue      Kind = "issue"
	KindQuestion   Kind = "question"
	KindSuggestion Kind = "suggestion"
	KindNit        Kind = "nit"
)

// NormalizeKind maps empty or unknown kinds to KindIssue for backward compatibility.
func NormalizeKind(k Kind) Kind {
	switch k {
	case KindIssue, KindQuestion, KindSuggestion, KindNit:
		return k
	default:
		return KindIssue
	}
}

// NextKind cycles through comment intent kinds in order:
// issue -> question -> suggestion -> nit -> issue.
func NextKind(k Kind) Kind {
	switch NormalizeKind(k) {
	case KindIssue:
		return KindQuestion
	case KindQuestion:
		return KindSuggestion
	case KindSuggestion:
		return KindNit
	default:
		return KindIssue
	}
}

// Comment represents a single line-anchored review remark shared with coding agents.
type Comment struct {
	ID          string    `json:"id"`
	Path        string    `json:"path"`
	Side        Side      `json:"side"`
	StartLine   int       `json:"startLine"`
	EndLine     int       `json:"endLine"`
	Kind        Kind      `json:"kind,omitempty"`
	Snippet     string    `json:"snippet"`
	ContextHash string    `json:"contextHash"`
	Body        string    `json:"body"`
	Status      Status    `json:"status"`
	Author      string    `json:"author"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Store persists comments in <repo>/.git/rexeditor/comments.json.
type Store struct {
	filePath string
}

// NewStore creates a Store bound to the given repository or worktree directory.
// It resolves normal .git directories, Git worktree .git files, and nested subdirectories.
func NewStore(repoDir string) *Store {
	return &Store{
		filePath: filepath.Join(resolveGitStateDir(repoDir), "comments.json"),
	}
}

// resolveGitStateDir locates <git-dir>/rexeditor, handling standard repos,
// Git worktrees (.git file with "gitdir: ..."), and nested subdirectories.
func resolveGitStateDir(startDir string) string {
	abs, err := filepath.Abs(startDir)
	if err != nil {
		return filepath.Join(startDir, ".git", "rexeditor")
	}

	cur := abs
	for {
		dotGit := filepath.Join(cur, ".git")
		info, statErr := os.Stat(dotGit)
		if statErr == nil {
			if info.IsDir() {
				return filepath.Join(dotGit, "rexeditor")
			}
			// Git worktree or submodule: .git is a file containing "gitdir: <path>".
			if data, readErr := os.ReadFile(dotGit); readErr == nil {
				line := strings.TrimSpace(string(data))
				if target, ok := strings.CutPrefix(line, "gitdir:"); ok {
					target = strings.TrimSpace(target)
					if !filepath.IsAbs(target) {
						target = filepath.Join(cur, target)
					}
					return filepath.Join(filepath.Clean(target), "rexeditor")
				}
			}
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	return filepath.Join(startDir, ".git", "rexeditor")
}

// Path returns the backing JSON file path.
func (s *Store) Path() string {
	return s.filePath
}

// Load reads all stored comments. A missing file returns an empty non-nil slice.
func (s *Store) Load() ([]Comment, error) {
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Comment{}, nil
		}
		return nil, fmt.Errorf("reading comments file %q: %w", s.filePath, err)
	}

	items := []Comment{}
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("parsing comments file %q: %w", s.filePath, err)
	}

	return items, nil
}

// Save atomically persists comments to disk under an advisory file lock.
func (s *Store) Save(items []Comment) error {
	if items == nil {
		items = []Comment{}
	}

	lockPath := s.filePath + ".lock"
	return fsatomic.WithLock(lockPath, func() error {
		if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
			return fmt.Errorf("creating comments dir: %w", err)
		}

		payload, err := json.MarshalIndent(items, "", "  ")
		if err != nil {
			return fmt.Errorf("marshaling comments: %w", err)
		}
		payload = append(payload, '\n')

		_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
			Path:    s.filePath,
			Content: payload,
			Actor:   "rexeditor",
		})
		if err != nil {
			return fmt.Errorf("writing comments file: %w", err)
		}

		return nil
	})
}

// Update runs a locked read-modify-write transaction on comments.json to prevent
// concurrent multi-pane / multi-agent lost updates.
func (s *Store) Update(mutate func([]Comment) ([]Comment, bool, error)) error {
	lockPath := s.filePath + ".lock"
	return fsatomic.WithLock(lockPath, func() error {
		items, err := s.Load()
		if err != nil {
			return err
		}
		updated, changed, err := mutate(items)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		if updated == nil {
			updated = []Comment{}
		}
		if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
			return fmt.Errorf("creating comments dir: %w", err)
		}
		payload, err := json.MarshalIndent(updated, "", "  ")
		if err != nil {
			return fmt.Errorf("marshaling comments: %w", err)
		}
		payload = append(payload, '\n')
		_, err = fsatomic.WriteFile(fsatomic.WriteRequest{
			Path:    s.filePath,
			Content: payload,
			Actor:   "rexeditor",
		})
		return err
	})
}

// HashContext computes the content anchor digest for a code snippet.
func HashContext(snippet string) string {
	return fsatomic.HashBytes([]byte(snippet))
}

// ReconcileStale verifies each open new-side comment against current disk content
// using ContextHash, marking drifted comments as StatusStale without deleting them.
func ReconcileStale(repoDir string, items []Comment) ([]Comment, bool) {
	if len(items) == 0 {
		return items, false
	}

	fileCache := map[string][]string{}
	changed := false
	now := time.Now().UTC()

	for i := range items {
		c := &items[i]
		if c.Status != StatusOpen || c.Side != SideNew || c.Path == "" || c.ContextHash == "" {
			continue
		}

		lines, ok := fileCache[c.Path]
		if !ok {
			data, err := os.ReadFile(filepath.Join(repoDir, c.Path))
			if err != nil {
				fileCache[c.Path] = nil
				lines = nil
			} else {
				lines = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
				fileCache[c.Path] = lines
			}
		}

		if len(lines) == 0 || c.StartLine < 1 || c.EndLine < c.StartLine || c.EndLine > len(lines) {
			c.Status = StatusStale
			c.UpdatedAt = now
			changed = true
			continue
		}

		currentSnippet := strings.Join(lines[c.StartLine-1:c.EndLine], "\n")
		if HashContext(currentSnippet) != c.ContextHash {
			c.Status = StatusStale
			c.UpdatedAt = now
			changed = true
		}
	}

	return items, changed
}

// FormatOptions controls how open review comments are rendered for coding agents.
type FormatOptions struct {
	Compact bool // omit code snippets to save prompt tokens
}

// FormatMarkdown formats all open comments into a clean Markdown checklist ready to paste to any coding agent.
func FormatMarkdown(items []Comment) string {
	return FormatMarkdownWithOptions(items, FormatOptions{})
}

// FormatMarkdownWithOptions formats all open comments with configurable detail level.
func FormatMarkdownWithOptions(items []Comment, opts FormatOptions) string {
	var sb strings.Builder
	count := 0
	hasQuestion := false
	for _, c := range items {
		if c.Status != StatusOpen {
			continue
		}
		count++
		k := NormalizeKind(c.Kind)
		if k == KindQuestion {
			hasQuestion = true
		}

		switch {
		case c.Path == "":
			fmt.Fprintf(&sb, "%d. [%s] (general): %s\n", count, k, c.Body)
		case c.StartLine <= 0:
			fmt.Fprintf(&sb, "%d. [%s] `%s`: %s\n", count, k, c.Path, c.Body)
		default:
			loc := fmt.Sprintf("%s:%d", c.Path, c.StartLine)
			if c.EndLine > c.StartLine {
				loc = fmt.Sprintf("%s:%d-%d", c.Path, c.StartLine, c.EndLine)
			}
			fmt.Fprintf(&sb, "%d. [%s] `%s`: %s\n", count, k, loc, c.Body)
		}

		if !opts.Compact && strings.TrimSpace(c.Snippet) != "" {
			sb.WriteString("   ```\n")
			for _, line := range strings.Split(c.Snippet, "\n") {
				sb.WriteString("   " + line + "\n")
			}
			sb.WriteString("   ```\n")
		}
	}
	if count == 0 {
		return ""
	}
	header := "Please address these review comments:\n\n"
	if hasQuestion {
		header = "Please address these review comments (for [question] items, answer/explain without modifying code unless requested):\n\n"
	}
	return header + sb.String()
}
