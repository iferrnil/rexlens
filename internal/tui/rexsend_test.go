package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestFormatBracketedPasteWrapsAndSanitizes(t *testing.T) {
	t.Parallel()

	raw := "1. `a.go:10`: fix nil check\n   ```\n   x := y\n   ```"
	got := formatBracketedPaste(raw)
	if !strings.HasPrefix(got, bracketedPasteStart) || !strings.HasSuffix(got, bracketedPasteEnd) {
		t.Fatalf("expected bracketed paste markers around payload, got %q", got)
	}
	if !strings.Contains(got, "1. `a.go:10`: fix nil check") {
		t.Fatalf("expected original content preserved")
	}

	// Embedded end marker must be stripped so it cannot break out early.
	injected := "before" + bracketedPasteEnd + "after"
	sanitized := formatBracketedPaste(injected)
	if strings.Count(sanitized, bracketedPasteEnd) != 1 {
		t.Fatalf("expected exactly one end marker, got %q", sanitized)
	}
}

func TestFindSelfFloatLayerIDAndDynamicSourcePane(t *testing.T) {
	t.Parallel()

	sample := []byte(`{"windows":[{"layers":[{"layer_id":"L-tiled","kind":"tiled","blocks":[{"block_id":"B1"}]},{"layer_id":"L-float","kind":"floating","blocks":[{"block_id":"B2"}]}]}]}`)
	if got := findSelfFloatLayerID(sample, "B2"); got != "L-float" {
		t.Fatalf("expected L-float, got %q", got)
	}
	if got := findSelfFloatLayerID(sample, "B1"); got != "" {
		t.Fatalf("tiled block must not return a float layer ID, got %q", got)
	}

	dir := t.TempDir()
	stateDir := filepath.Join(dir, ".git", "rexeditor")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatalf("mkdir stateDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "source-pane.json"), []byte(`{"session_id":"S-new","block_id":"B-new"}`), 0o644); err != nil {
		t.Fatalf("write source-pane.json: %v", err)
	}

	s, b := loadSourcePane(context.Background(), dir, "S-old", "B-old")
	if s != "S-new" || b != "B-new" {
		t.Fatalf("expected dynamic source pane (S-new, B-new), got (%q, %q)", s, b)
	}
}

func TestEditTextCursorRuneSafe(t *testing.T) {
	t.Parallel()

	text := "你好世界"
	cursor := runeLen(text)

	// Move left 2 runes (between 好 and 世) and insert "Go".
	editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: tea.KeyLeft})
	editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: tea.KeyLeft})
	editTextCursor(&text, &cursor, tea.KeyPressMsg{Text: "Go"})
	if text != "你好Go世界" || cursor != 4 {
		t.Fatalf("after insert: text=%q cursor=%d", text, cursor)
	}

	// Ctrl+U clears everything before cursor.
	editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if text != "世界" || cursor != 0 {
		t.Fatalf("after ctrl+u: text=%q cursor=%d", text, cursor)
	}

	// End + Backspace deletes last rune.
	editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: tea.KeyEnd})
	editTextCursor(&text, &cursor, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if text != "世" || cursor != 1 {
		t.Fatalf("after end+backspace: text=%q cursor=%d", text, cursor)
	}
}

func TestResolveTmuxTargetPaneAndValidation(t *testing.T) {
	if got := resolveTmuxTargetPane(context.Background(), "%42"); got != "%42" {
		t.Fatalf("expected explicit pane %%42, got %q", got)
	}

	t.Setenv("TMUX", "")
	if got := resolveTmuxTargetPane(context.Background(), ""); got != "" {
		t.Fatalf("expected empty tmux pane outside tmux, got %q", got)
	}

	if err := sendToTmuxPane(context.Background(), "", "hello"); err == nil {
		t.Fatalf("expected error for empty tmux pane")
	}
	if err := sendToTmuxPane(context.Background(), "%1", "   "); err == nil {
		t.Fatalf("expected error for blank tmux payload")
	}
}

func TestFindPeerBlockIDAndIdleShellDetection(t *testing.T) {
	t.Parallel()

	viewJSON := []byte(`{
		"active_window_id": "win-1",
		"windows": [
			{
				"window_id": "win-1",
				"layers": [
					{
						"layer_id": "float-1",
						"kind": "floating",
						"blocks": [{"block_id": "blk-self"}]
					},
					{
						"layer_id": "tiled-1",
						"kind": "tiled",
						"focused_block_id": "blk-agent",
						"blocks": [{"block_id": "blk-other"}, {"block_id": "blk-agent"}]
					}
				]
			}
		]
	}`)

	if got := findPeerBlockID(viewJSON, "blk-self"); got != "blk-agent" {
		t.Fatalf("expected focused tiled peer blk-agent, got %q", got)
	}
	if got := findPeerBlockID(viewJSON, "blk-agent"); got != "blk-other" {
		t.Fatalf("expected non-self tiled peer blk-other when focused is self, got %q", got)
	}
	if got := findPeerBlockID([]byte("not json"), "blk-self"); got != "" {
		t.Fatalf("expected empty peer for invalid JSON, got %q", got)
	}

	cases := []struct {
		name     string
		payload  string
		wantName string
		wantIdle bool
	}{
		{
			name:     "foreground zsh",
			payload:  `{"foreground":{"name":"zsh"}}`,
			wantName: "zsh",
			wantIdle: true,
		},
		{
			name:     "login shell dash prefix and path",
			payload:  `{"foreground":{"process_name":"-/opt/homebrew/bin/fish"}}`,
			wantName: "fish",
			wantIdle: true,
		},
		{
			name:     "top-level bash fallback",
			payload:  `{"foreground_process":"/bin/bash"}`,
			wantName: "bash",
			wantIdle: true,
		},
		{
			name:     "running coding agent",
			payload:  `{"foreground":{"name":"claude"}}`,
			wantName: "claude",
			wantIdle: false,
		},
		{
			name:     "empty foreground object",
			payload:  `{"foreground":null}`,
			wantName: "",
			wantIdle: false,
		},
		{
			name:     "invalid json",
			payload:  `{`,
			wantName: "",
			wantIdle: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			name, idle := parseIdleShellName([]byte(tc.payload))
			if name != tc.wantName || idle != tc.wantIdle {
				t.Fatalf("parseIdleShellName(%s) = (%q, %v), want (%q, %v)", tc.payload, name, idle, tc.wantName, tc.wantIdle)
			}
		})
	}
}
