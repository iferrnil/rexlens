package comments

import (
	"testing"
	"time"
)

func TestStoreRoundTrip(t *testing.T) {
	t.Parallel()

	store := NewStore(t.TempDir())

	// Missing file returns empty non-nil slice.
	empty, err := store.Load()
	if err != nil {
		t.Fatalf("load missing file failed: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v", empty)
	}

	now := time.Now().UTC().Truncate(time.Second)
	snippet := "return fmt.Errorf(\"boom: %w\", err)"
	want := []Comment{
		{
			ID:          "c-1",
			Path:        "internal/snapshot/snapshot.go",
			Side:        SideNew,
			StartLine:   10,
			EndLine:     12,
			Snippet:     snippet,
			ContextHash: HashContext(snippet),
			Body:        "wrap with repo path context",
			Status:      StatusOpen,
			Author:      "human",
			CreatedAt:   now,
			UpdatedAt:   now,
		},
	}

	if err := store.Save(want); err != nil {
		t.Fatalf("save failed: %v", err)
	}

	got, err := store.Load()
	if err != nil {
		t.Fatalf("load after save failed: %v", err)
	}

	if len(got) != 1 || got[0].ID != want[0].ID || got[0].ContextHash != want[0].ContextHash {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got, want)
	}
}
