// Package comments manages the file-based review comment contract under .git/rexlens/comments.json.
package comments

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/lang/rexlens/internal/fsatomic"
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

// AuthorHuman identifies review comments created by the human reviewer.
const AuthorHuman = "human"

// NormalizeAuthor normalizes a comment author identifier (stripping leading '@',
// dropping control characters, collapsing whitespace to '-', lowercasing, and capping length).
// Empty or whitespace-only values default to AuthorHuman for backward compatibility.
func NormalizeAuthor(author string) string {
	s := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(author), "@"))
	if s == "" {
		return AuthorHuman
	}
	var b strings.Builder
	b.Grow(min(len(s), 32))
	lastHyphen := false
	runes := 0
	for _, r := range strings.ToLower(s) {
		if unicode.IsControl(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if b.Len() > 0 && !lastHyphen && runes < 32 {
				b.WriteByte('-')
				lastHyphen = true
				runes++
			}
			continue
		}
		if runes >= 32 {
			break
		}
		b.WriteRune(r)
		lastHyphen = false
		runes++
	}
	out := strings.TrimRight(b.String(), "-")
	if out == "" {
		return AuthorHuman
	}
	return out
}

// IsAgentAuthor reports whether author identifies a non-human agent annotator.
func IsAgentAuthor(author string) bool {
	return NormalizeAuthor(author) != AuthorHuman
}

// ParseSide parses a comment diff side ("new" or "old"), case-insensitively.
func ParseSide(raw string) (Side, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(SideNew):
		return SideNew, true
	case string(SideOld):
		return SideOld, true
	default:
		return "", false
	}
}

// ParseStatus parses a comment lifecycle status, case-insensitively.
func ParseStatus(raw string) (Status, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(StatusOpen):
		return StatusOpen, true
	case string(StatusSent):
		return StatusSent, true
	case string(StatusResolved):
		return StatusResolved, true
	case string(StatusStale):
		return StatusStale, true
	default:
		return "", false
	}
}

// Kind describes the reviewer's intent for a comment so coding agents know whether
// to modify code or answer a question without touching code.
type Kind string

// Supported comment intent kinds.
const (
	KindIssue      Kind = "issue"
	KindQuestion   Kind = "question"
	KindSuggestion Kind = "suggestion"
	KindNit        Kind = "nit"
	KindNote       Kind = "note"
)

// ParseKind parses a comment kind, case-insensitively.
func ParseKind(raw string) (Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(KindIssue):
		return KindIssue, true
	case string(KindQuestion):
		return KindQuestion, true
	case string(KindSuggestion):
		return KindSuggestion, true
	case string(KindNit):
		return KindNit, true
	case string(KindNote):
		return KindNote, true
	default:
		return "", false
	}
}

// NormalizeKind maps empty or unknown kinds to KindIssue for backward compatibility.
func NormalizeKind(k Kind) Kind {
	switch k {
	case KindIssue, KindQuestion, KindSuggestion, KindNit, KindNote:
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
	ID            string    `json:"id"`
	Path          string    `json:"path"`
	Side          Side      `json:"side"`
	StartLine     int       `json:"startLine"`
	EndLine       int       `json:"endLine"`
	Kind          Kind      `json:"kind,omitempty"`
	ReviewContext string    `json:"reviewContext,omitempty"`
	Snippet       string    `json:"snippet"`
	ContextHash   string    `json:"contextHash"`
	Body          string    `json:"body"`
	Status        Status    `json:"status"`
	Author        string    `json:"author"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// AuthorLabel returns the normalized author name, defaulting empty values to AuthorHuman.
func (c Comment) AuthorLabel() string {
	return NormalizeAuthor(c.Author)
}

// IsAgent reports whether this comment was authored by a coding agent rather than a human.
func (c Comment) IsAgent() bool {
	return IsAgentAuthor(c.Author)
}

// OpenHumanComments returns open comments authored by a human reviewer (excluding agent notes).
func OpenHumanComments(items []Comment) []Comment {
	open := make([]Comment, 0, len(items))
	for _, c := range items {
		if c.Status == StatusOpen && !c.IsAgent() {
			open = append(open, c)
		}
	}
	return open
}

// Store persists comments in <repo>/.git/rexlens/comments.json or strictly in memory.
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

func cloneNonNil(items []Comment) []Comment {
	if len(items) == 0 {
		return []Comment{}
	}
	return slices.Clone(items)
}

// NewMemoryStore creates an in-memory Store that never touches disk.
func NewMemoryStore(initial ...Comment) *Store {
	return &Store{
		memory: true,
		items:  cloneNonNil(initial),
	}
}

// IsMemory reports whether this Store keeps comments purely in memory.
func (s *Store) IsMemory() bool {
	return s != nil && s.memory
}

// resolveGitStateDir locates <git-dir>/rexlens, handling GIT_DIR env var, standard repos,
// Git worktrees (.git file with "gitdir: ..."), and nested subdirectories.
func resolveGitStateDir(startDir string) string {
	if gd := strings.TrimSpace(os.Getenv("GIT_DIR")); gd != "" {
		if !filepath.IsAbs(gd) {
			if abs, err := filepath.Abs(filepath.Join(startDir, gd)); err == nil {
				gd = abs
			}
		}
		return filepath.Join(filepath.Clean(gd), "rexlens")
	}
	abs, err := filepath.Abs(startDir)
	if err != nil {
		return filepath.Join(startDir, ".git", "rexlens")
	}

	cur := abs
	for {
		dotGit := filepath.Join(cur, ".git")
		info, statErr := os.Stat(dotGit)
		if statErr == nil {
			if info.IsDir() {
				return filepath.Join(dotGit, "rexlens")
			}
			// Git worktree or submodule: .git is a file containing "gitdir: <path>".
			if data, readErr := os.ReadFile(dotGit); readErr == nil {
				firstLine, _, _ := strings.Cut(string(data), "\n")
				line := strings.TrimSpace(firstLine)
				if target, ok := strings.CutPrefix(line, "gitdir:"); ok {
					target = strings.TrimSpace(target)
					if !filepath.IsAbs(target) {
						target = filepath.Join(cur, target)
					}
					return filepath.Join(filepath.Clean(target), "rexlens")
				}
			}
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}

	return filepath.Join(startDir, ".git", "rexlens")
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
		return cloneNonNil(s.items), nil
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
		s.items = cloneNonNil(items)
		return nil
	}

	lockPath := s.filePath + ".lock"
	return fsatomic.WithLock(lockPath, func() error {
		return fsatomic.WriteJSON(s.filePath, items)
	})
}

// Update runs a locked read-modify-write transaction on comments (in memory or on disk)
// to prevent concurrent multi-pane / multi-agent lost updates.
func (s *Store) Update(mutate func([]Comment) ([]Comment, bool, error)) error {
	if s.memory {
		s.mu.Lock()
		defer s.mu.Unlock()
		updated, changed, err := mutate(cloneNonNil(s.items))
		if err != nil || !changed {
			return err
		}
		s.items = cloneNonNil(updated)
		return nil
	}

	lockPath := s.filePath + ".lock"
	return fsatomic.WithLock(lockPath, func() error {
		items, err := s.Load()
		if err != nil {
			return err
		}
		updated, changed, err := mutate(items)
		if err != nil || !changed {
			return err
		}
		if updated == nil {
			updated = []Comment{}
		}
		return fsatomic.WriteJSON(s.filePath, updated)
	})
}

// HashContext computes the content anchor digest for a code snippet.
func HashContext(snippet string) string {
	return fsatomic.HashBytes([]byte(snippet))
}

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
		if c.Status != StatusOpen || c.Side != SideNew || c.Path == "" || c.StartLine <= 0 || c.ContextHash == "" {
			continue
		}

		state, ok := fileCache[c.Path]
		if !ok {
			if strings.ContainsAny(c.Path, "\x00\r\n") {
				state = reconcileFileState{missing: true}
			} else if local := filepath.FromSlash(c.Path); !filepath.IsLocal(local) {
				state = reconcileFileState{missing: true}
			} else if data, truncated, readErr := fsatomic.ReadRootFileLimited(root, local, maxReconcileBytes); readErr != nil {
				if isTransientReconcileErr(readErr) {
					state = reconcileFileState{skip: true}
				} else {
					state = reconcileFileState{missing: true}
				}
			} else if truncated {
				state = reconcileFileState{skip: true}
			} else {
				var lines []string
				if len(data) > 0 {
					text := strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
					lines = strings.Split(text, "\n")
				}
				state = reconcileFileState{lines: lines}
			}
			fileCache[c.Path] = state
		}

		if state.skip {
			continue
		}
		if state.missing || len(state.lines) == 0 || c.StartLine < 1 || c.EndLine < c.StartLine {
			c.Status = StatusStale
			c.UpdatedAt = now
			changed = true
			continue
		}

		if c.EndLine <= len(state.lines) {
			currentSnippet := strings.Join(state.lines[c.StartLine-1:c.EndLine], "\n")
			if HashContext(currentSnippet) == c.ContextHash {
				continue
			}
		}

		spanLen := c.EndLine - c.StartLine + 1
		if newStart, ok := findUniqueSnippetMatch(state.lines, c.Snippet, c.ContextHash, spanLen); ok {
			c.StartLine = newStart
			c.EndLine = newStart + spanLen - 1
			c.UpdatedAt = now
			changed = true
			continue
		}

		c.Status = StatusStale
		c.UpdatedAt = now
		changed = true
	}

	return items, changed
}

func findUniqueSnippetMatch(fileLines []string, snippet, wantHash string, spanLen int) (int, bool) {
	if spanLen <= 0 || spanLen > len(fileLines) || wantHash == "" || snippet == "" {
		return 0, false
	}
	snipLines := strings.Split(strings.ReplaceAll(snippet, "\r\n", "\n"), "\n")
	if len(snipLines) != spanLen || HashContext(strings.Join(snipLines, "\n")) != wantHash {
		return 0, false
	}
	matchStart := 0
	for i := 0; i <= len(fileLines)-spanLen; i++ {
		if slices.Equal(fileLines[i:i+spanLen], snipLines) {
			if matchStart != 0 {
				return 0, false
			}
			matchStart = i + 1
		}
	}
	return matchStart, matchStart != 0
}

const maxSnippetLines = 12

// FormatMarkdown formats all open human comments into a clean Markdown checklist ready to paste to any coding agent.
// Agent-authored open notes are excluded by default so batch sends do not bounce agent notes back to the agent.
func FormatMarkdown(items []Comment) string {
	return FormatSelectedMarkdown(OpenHumanComments(items))
}

// FormatSelectedMarkdown formats the given slice of comments into a clean Markdown checklist
// regardless of each comment's status, ready to copy or paste to any coding agent.
func FormatSelectedMarkdown(items []Comment) string {
	return FormatSelectedMarkdownWithContext(items, "")
}

// FormatSelectedMarkdownWithContext formats comments into a clean Markdown checklist and
// includes an optional review-context blockquote so coding agents know the branch/base and
// target working tree when comments come from non-default review scopes such as 3:Branch.
func FormatSelectedMarkdownWithContext(items []Comment, reviewContext string) string {
	if len(items) == 0 {
		return ""
	}

	topContext := strings.TrimSpace(reviewContext)
	mixedContexts := false
	if topContext == "" {
		shared, allSame := sharedCommentReviewContext(items)
		if allSame {
			topContext = shared
		} else {
			mixedContexts = true
		}
	}

	var sb strings.Builder
	hasQuestion := false
	for idx, c := range items {
		count := idx + 1
		k := NormalizeKind(c.Kind)
		if k == KindQuestion {
			hasQuestion = true
		}
		inlineCtx := ""
		itemCtx := strings.TrimSpace(c.ReviewContext)
		if mixedContexts || (topContext != "" && itemCtx != "" && itemCtx != topContext) {
			if ctxTag := inlineReviewContextSummary(itemCtx); ctxTag != "" {
				inlineCtx = " (" + ctxTag + ")"
			}
		}

		authorPrefix := ""
		if c.IsAgent() {
			authorPrefix = "[@" + c.AuthorLabel() + "] "
		}

		body := formatCommentBodyMarkdown(c.Body)
		switch {
		case c.Path == "":
			fmt.Fprintf(&sb, "%d. %s[%s]%s (general): %s\n", count, authorPrefix, k, inlineCtx, body)
		case c.StartLine <= 0:
			fmt.Fprintf(&sb, "%d. %s[%s]%s `%s`: %s\n", count, authorPrefix, k, inlineCtx, c.Path, body)
		default:
			var loc string
			if c.Side == SideOld {
				if c.EndLine > c.StartLine {
					loc = fmt.Sprintf("%s:old L%d-%d (deleted)", c.Path, c.StartLine, c.EndLine)
				} else {
					loc = fmt.Sprintf("%s:old L%d (deleted)", c.Path, c.StartLine)
				}
			} else {
				loc = fmt.Sprintf("%s:%d", c.Path, c.StartLine)
				if c.EndLine > c.StartLine {
					loc = fmt.Sprintf("%s:%d-%d", c.Path, c.StartLine, c.EndLine)
				}
			}
			fmt.Fprintf(&sb, "%d. %s[%s]%s `%s`: %s\n", count, authorPrefix, k, inlineCtx, loc, body)
		}

		if strings.TrimSpace(c.Snippet) != "" {
			lines := strings.Split(c.Snippet, "\n")
			fence := SafeCodeFence(c.Snippet)
			sb.WriteString("   " + fence + "\n")
			limit := min(len(lines), maxSnippetLines)
			for _, line := range lines[:limit] {
				sb.WriteString("   " + line + "\n")
			}
			if len(lines) > maxSnippetLines {
				fmt.Fprintf(&sb, "   ... (+%d more lines)\n", len(lines)-maxSnippetLines)
			}
			sb.WriteString("   " + fence + "\n")
		}
	}

	var out strings.Builder
	if hasQuestion {
		out.WriteString("Please address these review comments (for [question] items, answer/explain without modifying code unless requested):\n\n")
	} else {
		out.WriteString("Please address these review comments:\n\n")
	}
	if quote := FormatBlockquote(topContext); quote != "" {
		out.WriteString(quote)
		out.WriteString("\n\n")
	}
	out.WriteString(sb.String())
	return out.String()
}

func sharedCommentReviewContext(items []Comment) (string, bool) {
	shared := ""
	for _, c := range items {
		ctx := strings.TrimSpace(c.ReviewContext)
		if ctx == "" {
			continue
		}
		if shared == "" {
			shared = ctx
			continue
		}
		if ctx != shared {
			return "", false
		}
	}
	return shared, shared != ""
}

func inlineReviewContextSummary(raw string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(raw, "\r", ""))
	if clean == "" {
		return ""
	}
	firstLine, _, _ := strings.Cut(clean, "\n")
	firstLine = strings.TrimSpace(strings.TrimPrefix(firstLine, "Review Context:"))
	return firstLine
}

func formatCommentBodyMarkdown(body string) string {
	clean := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	if !strings.Contains(clean, "\n") {
		return clean
	}
	return strings.ReplaceAll(clean, "\n", "\n   ")
}

// FormatBlockquote prefixes each non-empty line of text with "> ".
func FormatBlockquote(text string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(text, "\r", ""))
	if clean == "" {
		return ""
	}
	lines := strings.Split(clean, "\n")
	quoted := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		quoted = append(quoted, "> "+trimmed)
	}
	return strings.Join(quoted, "\n")
}

// SafeCodeFence returns a Markdown backtick fence strictly longer than any backtick run in body (minimum 3).
func SafeCodeFence(body string) string {
	longest := 0
	run := 0
	for i := 0; i < len(body); i++ {
		if body[i] == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(longest+1, 3))
}
