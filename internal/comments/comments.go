// Package comments manages the file-based review comment contract under .git/rexeditor/comments.json.
package comments

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	StatusResolved Status = "resolved"
	StatusStale    Status = "stale"
)

// Comment represents a single line-anchored review remark shared with coding agents.
type Comment struct {
	ID          string    `json:"id"`
	Path        string    `json:"path"`
	Side        Side      `json:"side"`
	StartLine   int       `json:"startLine"`
	EndLine     int       `json:"endLine"`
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

// NewStore creates a Store bound to the given repository root.
func NewStore(repoDir string) *Store {
	return &Store{
		filePath: filepath.Join(repoDir, ".git", "rexeditor", "comments.json"),
	}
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

// Save atomically persists comments to disk.
func (s *Store) Save(items []Comment) error {
	if items == nil {
		items = []Comment{}
	}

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
}

// HashContext computes the content anchor digest for a code snippet.
func HashContext(snippet string) string {
	return fsatomic.HashBytes([]byte(snippet))
}
