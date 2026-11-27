// Package comments manages the file-based review comment contract under .git/rexeditor/comments.json.
package comments

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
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

// Store persists comments in <repo>/.git/rexeditor/comments.json or strictly in memory.
type Store struct {
	filePath string
	mu       sync.Mutex
	memory   bool
	items    []Comment
}

// NewStore creates a Store bound to the given repository or worktree directory.
// It resolves normal .git directories, Git worktree .git files, and nested subdirectories.
func NewStore(repoDir string) *Store {
	return &Store{
		filePath: filepath.Join(resolveGitStateDir(repoDir), "comments.json"),
	}
}

// NewMemoryStore creates an in-memory Store that never touches disk.
func NewMemoryStore(initial ...Comment) *Store {
	copied := slices.Clone(initial)
	if copied == nil {
		copied = []Comment{}
	}
	return &Store{
		memory: true,
		items:  copied,
	}
}

// IsMemory reports whether this Store keeps comments purely in memory.
func (s *Store) IsMemory() bool {
	return s != nil && s.memory
}

// resolveGitStateDir locates <git-dir>/rexeditor, handling GIT_DIR env var, standard repos,
// Git worktrees (.git file with "gitdir: ..."), and nested subdirectories.
func resolveGitStateDir(startDir string) string {
	if gd := strings.TrimSpace(os.Getenv("GIT_DIR")); gd != "" {
		if !filepath.IsAbs(gd) {
			if abs, err := filepath.Abs(filepath.Join(startDir, gd)); err == nil {
				gd = abs
			}
		}
		return filepath.Join(filepath.Clean(gd), "rexeditor")
	}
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
	if s.memory {
		s.mu.Lock()
		defer s.mu.Unlock()
		out := slices.Clone(s.items)
		if out == nil {
			out = []Comment{}
		}
		return out, nil
	}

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
	if items == nil {
		items = []Comment{}
	}

	return items, nil
}

// Save atomically persists comments to disk under an advisory file lock, or updates memory.
func (s *Store) Save(items []Comment) error {
	if items == nil {
		items = []Comment{}
	}
	if s.memory {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.items = slices.Clone(items)
		return nil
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

// Update runs a locked read-modify-write transaction on comments (in memory or on disk)
// to prevent concurrent multi-pane / multi-agent lost updates.
func (s *Store) Update(mutate func([]Comment) ([]Comment, bool, error)) error {
	if s.memory {
		s.mu.Lock()
		defer s.mu.Unlock()
		cur := slices.Clone(s.items)
		if cur == nil {
			cur = []Comment{}
		}
		updated, changed, err := mutate(cur)
		if err != nil {
			return err
		}
		if !changed {
			return nil
		}
		if updated == nil {
			updated = []Comment{}
		}
		s.items = slices.Clone(updated)
		return nil
	}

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

var errReconcileSkip = errors.New("reconcile skipped for oversized file")

type reconcileFileState struct {
	lines   []string
	missing bool
	skip    bool
}

func isTransientReconcileErr(err error) bool {
	return errors.Is(err, syscall.EMFILE) ||
		errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.EIO) ||
		errors.Is(err, syscall.EAGAIN) ||
		errors.Is(err, syscall.EINTR)
}

// ReconcileStale verifies each open new-side comment against current disk content
// using ContextHash, marking drifted comments as StatusStale without deleting them.
func ReconcileStale(repoDir string, items []Comment) ([]Comment, bool) {
	if len(items) == 0 {
		return items, false
	}

	const maxReconcileBytes = 2 * 1024 * 1024
	root, rootErr := os.OpenRoot(repoDir)
	if rootErr != nil {
		return items, false
	}
	defer func() { _ = root.Close() }()

	fileCache := map[string]reconcileFileState{}
	changed := false
	now := time.Now().UTC()

	for i := range items {
		c := &items[i]
		if c.Status != StatusOpen || c.Side != SideNew || c.Path == "" || c.ContextHash == "" {
			continue
		}

		state, ok := fileCache[c.Path]
		if !ok {
			if strings.ContainsAny(c.Path, "\x00\r\n") {
				state = reconcileFileState{missing: true}
			} else {
				local := filepath.FromSlash(c.Path)
				if !filepath.IsLocal(local) {
					state = reconcileFileState{missing: true}
				} else if data, readErr := readRegularFileRoot(root, local, maxReconcileBytes); readErr != nil {
					if errors.Is(readErr, errReconcileSkip) || isTransientReconcileErr(readErr) {
						state = reconcileFileState{skip: true}
					} else {
						state = reconcileFileState{missing: true}
					}
				} else {
					state = reconcileFileState{
						lines: strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"),
					}
				}
			}
			fileCache[c.Path] = state
		}

		if state.skip {
			continue
		}
		if state.missing || len(state.lines) == 0 || c.StartLine < 1 || c.EndLine < c.StartLine || c.EndLine > len(state.lines) {
			c.Status = StatusStale
			c.UpdatedAt = now
			changed = true
			continue
		}

		currentSnippet := strings.Join(state.lines[c.StartLine-1:c.EndLine], "\n")
		if HashContext(currentSnippet) != c.ContextHash {
			c.Status = StatusStale
			c.UpdatedAt = now
			changed = true
		}
	}

	return items, changed
}

const maxSnippetLines = 12

// FormatMarkdown formats all open comments into a clean Markdown checklist ready to paste to any coding agent.
func FormatMarkdown(items []Comment) string {
	open := make([]Comment, 0, len(items))
	for _, c := range items {
		if c.Status == StatusOpen {
			open = append(open, c)
		}
	}
	return FormatSelectedMarkdown(open)
}

// FormatSelectedMarkdown formats the given slice of comments into a clean Markdown checklist
// regardless of each comment's status, ready to copy or paste to any coding agent.
func FormatSelectedMarkdown(items []Comment) string {
	if len(items) == 0 {
		return ""
	}
	var sb strings.Builder
	hasQuestion := false
	for idx, c := range items {
		count := idx + 1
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

		if strings.TrimSpace(c.Snippet) != "" {
			lines := strings.Split(c.Snippet, "\n")
			fence := safeCommentFence(c.Snippet)
			sb.WriteString("   " + fence + "\n")
			limit := len(lines)
			if limit > maxSnippetLines {
				limit = maxSnippetLines
			}
			for _, line := range lines[:limit] {
				sb.WriteString("   " + line + "\n")
			}
			if len(lines) > maxSnippetLines {
				fmt.Fprintf(&sb, "   ... (+%d more lines)\n", len(lines)-maxSnippetLines)
			}
			sb.WriteString("   " + fence + "\n")
		}
	}
	header := "Please address these review comments:\n\n"
	if hasQuestion {
		header = "Please address these review comments (for [question] items, answer/explain without modifying code unless requested):\n\n"
	}
	return header + sb.String()
}

func readRegularFileRoot(root *os.Root, local string, maxBytes int64) ([]byte, error) {
	f, err := root.Open(local)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if info.Size() > maxBytes {
		return nil, errReconcileSkip
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errReconcileSkip
	}
	return data, nil
}

func safeCommentFence(body string) string {
	longest := 0
	run := 0
	for i := 0; i < len(body); i++ {
		if body[i] == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	n := longest + 1
	if n < 3 {
		n = 3
	}
	return strings.Repeat("`", n)
}
