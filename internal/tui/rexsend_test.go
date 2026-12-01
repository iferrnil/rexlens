package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/snapshot"
)

func TestParseRexTerminalModesAndProgramStatus(t *testing.T) {
	t.Parallel()

	on, known := parseRexTerminalModes([]byte(`{"screen":"primary","modes":[{"ansi":true,"number":2004,"name":"other","set":false},{"number":2004,"name":"bracketed_paste","set":true}]}`))
	if !on || !known {
		t.Fatalf("expected DEC mode 2004 on=true, known=true, got on=%v known=%v", on, known)
	}
	off, known := parseRexTerminalModes([]byte(`{"screen":"primary","modes":[{"number":2004,"name":"bracketed_paste","set":false}]}`))
	if off || !known {
		t.Fatalf("expected bracketed_paste off=false, known=true, got off=%v known=%v", off, known)
	}
	defOn, defKnown := parseRexTerminalModes([]byte(`not-json`))
	if !defOn || defKnown {
		t.Fatalf("expected malformed modes fallback (true, false), got (%v, %v)", defOn, defKnown)
	}

	state, app, ok := parseRexProgramStatus([]byte(`{"records":[{"state":"idle","app":"zsh"},{"id":"sub","state":"working","app":"node","effective_app":"claude-code"}]}`))
	if !ok || state != "working" || app != "claude-code" {
		t.Fatalf("expected working / claude-code, got state=%q app=%q ok=%v", state, app, ok)
	}
	if st, _, okEmpty := parseRexProgramStatus([]byte(`{"records":[]}`)); okEmpty || st != "" {
		t.Fatalf("expected empty records to return ok=false, got state=%q ok=%v", st, okEmpty)
	}
}

func TestSendToRexPaneAdaptiveBracketedPaste(t *testing.T) {
	binDir := t.TempDir()
	capturePath := filepath.Join(binDir, "captured.bin")
	rexScript := "#!/bin/sh\ncat > \"" + capturePath + "\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := sendToRexPaneWithMode(t.Context(), "sess-1", "blk-1", "hello\nworld", true); err != nil {
		t.Fatalf("send buffered paste: %v", err)
	}
	got, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, []byte(bracketedPasteStart)) || !bytes.HasSuffix(got, []byte(bracketedPasteEnd)) {
		t.Fatalf("expected bracketed paste framing, got %q", string(got))
	}

	if err := sendToRexPaneWithMode(t.Context(), "sess-1", "blk-1", "hello\nworld", false); err != nil {
		t.Fatalf("send plain paste: %v", err)
	}
	gotPlain, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(gotPlain, []byte("\x1b[200~")) || string(gotPlain) != "hello\nworld" {
		t.Fatalf("expected plain sanitized payload without ESC[200~, got %q", string(gotPlain))
	}
}

func TestDeliverTextToSourcePaneBusyAndPlainMode(t *testing.T) {
	binDir := t.TempDir()
	capturePath := filepath.Join(binDir, "sent.txt")
	rexScript := fmt.Sprintf(`#!/bin/sh
cmd="$1"
shift
case "$cmd" in
  api)
    printf '{"windows":[{"layers":[{"kind":"tiled","blocks":[{"block_id":"blk-agent"}]}]}]}\n'
    ;;
  block)
    method="$6"
    case "$method" in
      process)
        printf '{"foreground":{"name":"claude"}}\n'
        ;;
      modes)
        printf '{"screen":"primary","modes":[{"number":2004,"name":"bracketed_paste","set":false}]}\n'
        ;;
      program_status)
        printf '{"records":[{"state":"working","app":"claude-code"}]}\n'
        ;;
    esac
    ;;
  send)
    cat > %q
    ;;
esac
`, capturePath)
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	msg := deliverTextToSourcePane(t.Context(), pasteDeliveryRequest{
		repoDir:         t.TempDir(),
		fallbackSession: "sess-1",
		fallbackBlock:   "blk-agent",
		text:            "fix this bug",
		itemDesc:        "1 comment",
	})
	done, ok := msg.(actionDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("expected success actionDoneMsg, got %+v", msg)
	}
	if !strings.Contains(done.status, "busy claude-code pane (working)") {
		t.Fatalf("expected working agent notice in status, got %q", done.status)
	}
	sent, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(sent) != "fix this bug" {
		t.Fatalf("expected plain text when bracketed_paste mode is false, got %q", string(sent))
	}
}

func TestResolveRexBinFallsBackToRexBinDir(t *testing.T) {
	binDir := t.TempDir()
	fakeRex := filepath.Join(binDir, "rex")
	if err := os.WriteFile(fakeRex, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("REX_BIN_DIR", binDir)

	got, err := resolveRexBin()
	if err != nil {
		t.Fatalf("expected resolveRexBin fallback via REX_BIN_DIR, got err=%v", err)
	}
	if got != fakeRex {
		t.Fatalf("expected %q, got %q", fakeRex, got)
	}
}

func TestFindPeerBlockIDPrefersWindowFocusedTiledBlock(t *testing.T) {
	t.Parallel()

	view := `{
		"active_window_id": "w1",
		"windows": [{
			"window_id": "w1",
			"focused_block_id": "blk-agent",
			"layers": [{
				"kind": "tiled",
				"blocks": [
					{"block_id": "blk-other"},
					{"block_id": "blk-agent"},
					{"block_id": "blk-self"}
				]
			}]
		}]
	}`
	if got := findPeerBlockID([]byte(view), "blk-self"); got != "blk-agent" {
		t.Fatalf("expected window.focused_block_id blk-agent, got %q", got)
	}
}

func TestViewProgramStatusNativeBubbleTea(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	if v := m.View(); v.ProgramStatus != nil {
		t.Fatalf("expected nil ProgramStatus while idle, got %+v", v.ProgramStatus)
	}

	m.sending = true
	v := m.View()
	if v.ProgramStatus == nil || v.ProgramStatus.State != tea.ProgramStateWorking || v.ProgramStatus.App != "rexlens" {
		t.Fatalf("expected native working ProgramStatus while sending, got %+v", v.ProgramStatus)
	}
}

func TestViewNativeCursorAcrossInputModes(t *testing.T) {
	t.Parallel()

	m := newModel(Options{RepoDir: t.TempDir(), Scope: snapshot.ScopeUncommitted})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)
	next, _ = m.Update(diffLoadedMsg{summary: snapshot.DiffSummary{
		Scope:      snapshot.ScopeUncommitted,
		TotalFiles: 1,
		Files:      []snapshot.FileChange{{Path: "main.go", Status: "M", Kind: snapshot.KindFile}},
	}})
	m = next.(Model)

	if v := m.View(); v.Cursor != nil {
		t.Fatalf("expected nil cursor in normal mode, got %+v", v.Cursor)
	}

	// 1. Search mode with CJK input tracks display width (4 cols for "你好", after " Find > " = 8 cols).
	m.mode = modeSearch
	m.searchQuery = "你好abc"
	m.searchCursor = 2
	vSearch := m.View()
	if vSearch.Cursor == nil || vSearch.Cursor.Shape != tea.CursorBar {
		t.Fatalf("expected CursorBar in searchMode, got %+v", vSearch.Cursor)
	}
	if vSearch.Cursor.X != ansi.StringWidth(" Find > ")+4 || vSearch.Cursor.Y != 23 {
		t.Fatalf("unexpected search cursor pos: got (%d,%d), want (%d,23)", vSearch.Cursor.X, vSearch.Cursor.Y, ansi.StringWidth(" Find > ")+4)
	}

	// Unfocused hides cursor.
	m.focused = false
	if vBlur := m.View(); vBlur.Cursor != nil {
		t.Fatalf("expected nil cursor when unfocused, got %+v", vBlur.Cursor)
	}
	m.focused = true
	m.mode = modeNone

	// 2. Command Palette (centered modal rect + border 1,1 + header 2; prompt " > " -> X=rect.x+4+len).
	m.mode = modePalette
	m.paletteQuery = "sp"
	m.paletteCursorPos = 2
	palRect := m.modalBoxRect(modalPalette, m.contentHeight())
	vPal := m.View()
	wantPalX := palRect.x + 1 + 3 + 2
	wantPalY := m.overlayHeaderLines() + palRect.y + 1 + 1
	if vPal.Cursor == nil || vPal.Cursor.Shape != tea.CursorBar || vPal.Cursor.X != wantPalX || vPal.Cursor.Y != wantPalY {
		t.Fatalf("unexpected palette cursor: got %+v want (%d,%d)", vPal.Cursor, wantPalX, wantPalY)
	}
	m.mode = modeNone

	// 3. Repo Search: cursor shows inside floating modal while input focused and hides when navigating results list.
	m.mode = modeGrep
	m.grepInputFocused = true
	m.grepQuery = "fn"
	m.grepCursorPos = 2
	grepRect := m.modalBoxRect(modalGrep, m.contentHeight())
	wantGrepX := grepRect.x + 1 + ansi.StringWidth(" Query > ") + 2
	wantGrepY := m.overlayHeaderLines() + grepRect.y + 1 + 1
	vGrepIn := m.View()
	if vGrepIn.Cursor == nil || vGrepIn.Cursor.X != wantGrepX || vGrepIn.Cursor.Y != wantGrepY {
		t.Fatalf("unexpected grep input cursor: got %+v want (%d,%d)", vGrepIn.Cursor, wantGrepX, wantGrepY)
	}
	m.grepInputFocused = false
	if vGrepList := m.View(); vGrepList.Cursor != nil {
		t.Fatalf("expected nil cursor when grep list focused, got %+v", vGrepList.Cursor)
	}
}

func TestCopyAsyncCmdUsesNativeOSC52AndFallback(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("REX_BLOCK", "blk-1")

	cmd := copyAsyncCmd("copied snippet", "Copied to clipboard")
	if cmd == nil {
		t.Fatalf("expected non-nil copyAsyncCmd")
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("expected tea.BatchMsg with 2 commands (OSC 52 + local fallback), got %T", msg)
	}

	hasClipboardMsg := false
	hasDoneSuccess := false
	for _, sub := range batch {
		if sub == nil {
			continue
		}
		res := sub()
		if _, isDone := res.(actionDoneMsg); isDone {
			if d := res.(actionDoneMsg); d.status == "Copied to clipboard" {
				hasDoneSuccess = true
			}
			continue
		}
		if fmt.Sprintf("%T", res) == "tea.setClipboardMsg" {
			hasClipboardMsg = true
		}
	}
	if !hasClipboardMsg || !hasDoneSuccess {
		t.Fatalf("expected OSC 52 setClipboardMsg=%v and fallback success=%v", hasClipboardMsg, hasDoneSuccess)
	}
}

func TestLoadSourcePaneRejectsDeadCrossSessionAndSkipsRexlensPeer(t *testing.T) {
	repo := t.TempDir()
	stateDir := filepath.Join(repo, ".git", "rexlens")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(sourcePaneInfo{SessionID: "dead-sess", BlockID: "dead-blk"})
	if err := os.WriteFile(filepath.Join(stateDir, "source-pane.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	rexScript := `#!/bin/sh
cmd="$1"
shift
if [ "$cmd" = "api" ]; then
  sess=""
  while [ "$#" -gt 0 ]; do
    if [ "$1" = "-s" ]; then
      sess="$2"
      shift 2
      continue
    fi
    shift
  done
  if [ "$sess" = "dead-sess" ]; then
    exit 1
  fi
  printf '{"active_window_id":"w1","windows":[{"window_id":"w1","focused_block_id":"blk-other-lens","layers":[{"kind":"tiled","blocks":[{"block_id":"blk-other-lens","label":"rexlens · other"},{"block_id":"blk-self","label":"rexlens · repo"},{"block_id":"blk-agent","label":"claude"}]}]}]}\n'
fi
`
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_SESSION", "live-sess")
	t.Setenv("REX_BLOCK", "blk-self")

	gotSess, gotBlk := loadSourcePane(t.Context(), repo, "", "")
	if gotSess != "live-sess" || gotBlk != "blk-agent" {
		t.Fatalf("expected dead cross-session rejected and rexlens peers skipped, got (%q, %q)", gotSess, gotBlk)
	}
}

func TestParseIdleShellNameAvoidsArgPathFalsePositive(t *testing.T) {
	t.Parallel()

	if name, idle := parseIdleShellName([]byte(`{"foreground":{"command":"/opt/homebrew/bin/node /Users/me/zsh"}}`)); idle {
		t.Fatalf("expected node with /zsh arg NOT to be treated as idle shell, got name=%q", name)
	}
	if name, idle := parseIdleShellName([]byte(`{"foreground":{"command":"/bin/zsh --login"}}`)); !idle || name != "zsh" {
		t.Fatalf("expected /bin/zsh --login to be detected as idle zsh, got name=%q idle=%v", name, idle)
	}
}

func TestDeliverTextToSourcePaneSplitFocusAndBusyAgent(t *testing.T) {
	binDir := t.TempDir()
	stateFlag := filepath.Join(t.TempDir(), "state")
	minimizeFlag := filepath.Join(t.TempDir(), "minimized")
	if err := os.WriteFile(stateFlag, []byte("idle"), 0o644); err != nil {
		t.Fatal(err)
	}
	rexScript := `#!/bin/sh
cmd="$1"
shift
if [ "$cmd" = "api" ]; then
  case "$*" in
    *session.set_layer_state*|*session.focus_block*)
      printf '%s\n' "$*" >> "` + minimizeFlag + `"
      ;;
  esac
  printf '{"windows":[{"window_id":"w1","layers":[{"kind":"tiled","layer_id":"l1","blocks":[{"block_id":"blk-self"},{"block_id":"blk-agent"}]}]}]}\n'
  exit 0
fi
if [ "$cmd" = "block" ]; then
  while [ "$#" -gt 0 ]; do
    case "$1" in
      process)
        printf '{"foreground":{"command":"/opt/homebrew/bin/claude"}}\n'
        exit 0
        ;;
      modes)
        printf '{"modes":[{"number":2004,"ansi":false,"set":true}]}\n'
        exit 0
        ;;
      program_status)
        st=$(cat "` + stateFlag + `")
        if [ "$st" = "working" ]; then
          printf '{"records":[{"app":"claude","state":"working"}]}\n'
        else
          printf '{"records":[{"app":"claude","state":"waiting"}]}\n'
        fi
        exit 0
        ;;
      send-text)
        exit 0
        ;;
    esac
    shift
  done
fi
exit 0
`
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_SESSION", "s1")
	t.Setenv("REX_BLOCK", "blk-self")

	calledAfterPaste := false
	req := pasteDeliveryRequest{
		repoDir:         t.TempDir(),
		fallbackSession: "s1",
		fallbackBlock:   "blk-agent",
		text:            "review note",
		itemDesc:        "1 open comment(s)",
		afterPaste: func(status string) tea.Msg {
			calledAfterPaste = true
			return actionDoneMsg{status: status, reload: true, fromSend: true}
		},
	}

	// Docked split mode (minimized=false, focused=true): status must NOT tell user to press Cmd+Shift+F.
	msg := deliverTextToSourcePane(t.Context(), req)
	done, ok := msg.(actionDoneMsg)
	if !ok || !calledAfterPaste || !strings.Contains(done.status, "press Enter to send") || strings.Contains(done.status, "Cmd+Shift+F") {
		t.Fatalf("unexpected split-mode status: %+v (calledAfterPaste=%v)", msg, calledAfterPaste)
	}
	if _, statErr := os.Stat(minimizeFlag); statErr != nil {
		t.Fatalf("expected non-busy send to invoke minimize/focus API call, stat err: %v", statErr)
	}

	// Busy working agent: keepOverlay=true, afterPaste skipped, and panel NOT minimized/blurred.
	_ = os.Remove(minimizeFlag)
	if err := os.WriteFile(stateFlag, []byte("working"), 0o644); err != nil {
		t.Fatal(err)
	}
	calledAfterPaste = false
	msg = deliverTextToSourcePane(t.Context(), req)
	done, ok = msg.(actionDoneMsg)
	if !ok || !done.keepOverlay || calledAfterPaste || !strings.Contains(done.status, "kept open") {
		t.Fatalf("expected busy agent to set keepOverlay and skip afterPaste, got %+v (calledAfterPaste=%v)", msg, calledAfterPaste)
	}
	if data, statErr := os.ReadFile(minimizeFlag); statErr == nil {
		t.Fatalf("expected busy agent send NOT to minimize/focus away from rexlens, got API calls: %s", string(data))
	}
}

func TestLoadSourcePaneClosedFallbackSelectsLivePeer(t *testing.T) {
	binDir := t.TempDir()
	viewPayload, err := json.Marshal(map[string]any{
		"windows": []any{map[string]any{
			"layers": []any{map[string]any{
				"kind": "tiled",
				"blocks": []any{
					map[string]any{"block_id": "self-blk"},
					map[string]any{"block_id": "live-peer"},
				},
			}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rexScript := "#!/bin/sh\nprintf '%s\\n' '" + string(viewPayload) + "'\n"
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_SESSION", "sess-1")
	t.Setenv("REX_BLOCK", "self-blk")
	gotSess, gotBlk := loadSourcePane(t.Context(), t.TempDir(), "sess-1", "closed-fallback-blk")
	if gotSess != "sess-1" || gotBlk != "live-peer" {
		t.Fatalf("expected closed fallbackBlock to resolve live peer, got sess=%q blk=%q", gotSess, gotBlk)
	}
}
