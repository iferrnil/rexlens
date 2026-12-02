package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/lang/rexlens/internal/comments"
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
	t.Setenv("REX_BIN_DIR", "")
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "")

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
    case "$*" in
      *block.event*)
        exit 1
        ;;
    esac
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
	t.Setenv("REX_BIN_DIR", "")
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "")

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

	// Initial loading=true reports native working status + indeterminate progress bar.
	if v := m.View(); v.ProgramStatus == nil || v.ProgramStatus.State != tea.ProgramStateWorking ||
		v.ProgressBar == nil || v.ProgressBar.State != tea.ProgressBarIndeterminate {
		t.Fatalf("expected working ProgramStatus and indeterminate ProgressBar while loading, got status=%+v progress=%+v", v.ProgramStatus, v.ProgressBar)
	}

	m.loading = false
	if v := m.View(); v.ProgramStatus != nil || v.ProgressBar != nil {
		t.Fatalf("expected nil ProgramStatus and ProgressBar while idle, got status=%+v progress=%+v", v.ProgramStatus, v.ProgressBar)
	}

	m.sending = true
	v := m.View()
	if v.ProgramStatus == nil || v.ProgramStatus.State != tea.ProgramStateWorking || v.ProgramStatus.App != "rexlens" ||
		v.ProgressBar == nil || v.ProgressBar.State != tea.ProgressBarIndeterminate {
		t.Fatalf("expected native working ProgramStatus and ProgressBar while sending, got status=%+v progress=%+v", v.ProgramStatus, v.ProgressBar)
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
	t.Setenv("REX_BIN_DIR", "")
	t.Setenv("REX_SESSION", "")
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
	t.Setenv("REX_BIN_DIR", "")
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
	t.Setenv("REX_BIN_DIR", "")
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

	// Busy working agent: keepOverlay=true, afterPaste runs to mark sent, and panel NOT minimized/blurred.
	_ = os.Remove(minimizeFlag)
	if err := os.WriteFile(stateFlag, []byte("working"), 0o644); err != nil {
		t.Fatal(err)
	}
	calledAfterPaste = false
	msg = deliverTextToSourcePane(t.Context(), req)
	done, ok = msg.(actionDoneMsg)
	if !ok || !done.keepOverlay || !calledAfterPaste || !strings.Contains(done.status, "marked sent") {
		t.Fatalf("expected busy agent to set keepOverlay and invoke afterPaste, got %+v (calledAfterPaste=%v)", msg, calledAfterPaste)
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
	t.Setenv("REX_BIN_DIR", "")
	t.Setenv("REX_SESSION", "sess-1")
	t.Setenv("REX_BLOCK", "self-blk")
	gotSess, gotBlk := loadSourcePane(t.Context(), t.TempDir(), "sess-1", "closed-fallback-blk")
	if gotSess != "sess-1" || gotBlk != "live-peer" {
		t.Fatalf("expected closed fallbackBlock to resolve live peer, got sess=%q blk=%q", gotSess, gotBlk)
	}
}

func TestResolveRexBinPrefersExecutableRexBinDirOverPath(t *testing.T) {
	pathDir := t.TempDir()
	pathRex := filepath.Join(pathDir, "rex")
	if err := os.WriteFile(pathRex, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	rexBinDir := t.TempDir()
	rexDirBin := filepath.Join(rexBinDir, "rex")
	if err := os.WriteFile(rexDirBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", pathDir)
	t.Setenv("REX_BIN_DIR", rexBinDir)

	got, err := resolveRexBin()
	if err != nil || got != rexDirBin {
		t.Fatalf("expected executable REX_BIN_DIR/rex %q to win over PATH, got %q (err=%v)", rexDirBin, got, err)
	}

	// Non-executable REX_BIN_DIR/rex must be skipped in favor of PATH.
	if err := os.Chmod(rexDirBin, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = resolveRexBin()
	if err != nil || got != pathRex {
		t.Fatalf("expected non-executable REX_BIN_DIR/rex skipped for PATH %q, got %q (err=%v)", pathRex, got, err)
	}
}

func TestResolveSelfRexSessionPrefersWhoamiAndLoadSourcePaneValidatesFallback(t *testing.T) {
	binDir := t.TempDir()
	callsPath := filepath.Join(binDir, "calls.log")
	rexScript := `#!/bin/sh
cmd="$1"
shift
case "$cmd" in
  whoami)
    printf '{"session_id":"self-sess"}\n'
    ;;
  api)
    printf '%s\n' "$*" >> "` + callsPath + `"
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
    if [ "$sess" = "self-sess" ]; then
      printf '{"active_window_id":"w1","windows":[{"window_id":"w1","layers":[{"layer_id":"float-1","kind":"floating","blocks":[{"block_id":"blk-self"}]},{"layer_id":"tiled-1","kind":"tiled","blocks":[{"block_id":"live-peer"}]}]}]}\n'
      exit 0
    fi
    printf '{"windows":[{"window_id":"w2","layers":[{"layer_id":"t2","kind":"tiled","blocks":[{"block_id":"other-agent"}]}]}]}\n'
    ;;
esac
`
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_BIN_DIR", "")
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "blk-self")

	// 1. Dead cross-session fallback must NOT become selfSession or win over live peer.
	gotSess, gotBlk := loadSourcePane(t.Context(), t.TempDir(), "dead-sess", "dead-blk")
	if gotSess != "self-sess" || gotBlk != "live-peer" {
		t.Fatalf("expected dead fallback rejected via whoami and live peer chosen, got (%q, %q)", gotSess, gotBlk)
	}

	// 2. Invalid fallback IDs must be rejected and fall back to live peer.
	gotSess, gotBlk = loadSourcePane(t.Context(), t.TempDir(), "-bad-sess", "bad blk")
	if gotSess != "self-sess" || gotBlk != "live-peer" {
		t.Fatalf("expected invalid fallback rejected and live peer chosen, got (%q, %q)", gotSess, gotBlk)
	}

	// 3. minimizeSelfAndFocusSource minimizes float in whoami session even when target is in another session.
	minimized, focused := minimizeSelfAndFocusSource(t.Context(), "other-sess", "other-agent")
	if !minimized || !focused {
		t.Fatalf("expected minimized=true and focused=true across sessions, got minimized=%v focused=%v", minimized, focused)
	}
	callsRaw, err := os.ReadFile(callsPath)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(callsRaw)
	if !strings.Contains(calls, "-s self-sess session.set_layer_state") || !strings.Contains(calls, "-s other-sess session.focus_block") {
		t.Fatalf("expected set_layer_state on self-sess and focus_block on other-sess, got:\n%s", calls)
	}
}

func TestParseIdleShellNameDetectsChildFallback(t *testing.T) {
	t.Parallel()

	if name, idle := parseIdleShellName([]byte(`{"foreground":null,"child":{"name":"zsh"}}`)); !idle || name != "zsh" {
		t.Fatalf("expected child zsh detected when foreground is null, got name=%q idle=%v", name, idle)
	}
	if name, idle := parseIdleShellName([]byte(`{"child":{"argv":["-bash"]}}`)); !idle || name != "bash" {
		t.Fatalf("expected child -bash detected when foreground is absent, got name=%q idle=%v", name, idle)
	}
	if name, idle := parseIdleShellName([]byte(`{"foreground":{"name":"claude"},"child":{"name":"zsh"}}`)); idle {
		t.Fatalf("expected foreground claude to take precedence over child zsh, got name=%q idle=%v", name, idle)
	}
}

func TestSendToRexPaneRejectsControlOnlyPayload(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("REX_BIN_DIR", "")
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "")

	err := sendToRexPaneWithMode(t.Context(), "sess-1", "blk-1", "\x1b[31m\x07\r", true)
	if err == nil || !strings.Contains(err.Error(), "nothing to send") {
		t.Fatalf("expected control-only payload rejected as nothing to send, got %v", err)
	}
}

func TestSendToTmuxPaneCleansUpBufferOnCanceledContext(t *testing.T) {
	binDir := t.TempDir()
	startedPath := filepath.Join(binDir, "paste-started")
	deletedPath := filepath.Join(binDir, "deleted.txt")
	tmuxScript := `#!/bin/sh
case "$1" in
  load-buffer)
    cat >/dev/null
    exit 0
    ;;
  paste-buffer)
    : > "` + startedPath + `"
    sleep 5
    exit 0
    ;;
  delete-buffer)
    printf '%s\n' "$*" > "` + deletedPath + `"
    exit 0
    ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(binDir, "tmux"), []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if _, err := os.Stat(startedPath); err == nil {
					cancel()
					return
				}
			}
		}
	}()

	err := sendToTmuxPane(ctx, "%1", "hello")
	close(done)
	if err == nil {
		t.Fatalf("expected paste-buffer cancellation error, got nil")
	}
	raw, err := os.ReadFile(deletedPath)
	if err != nil {
		t.Fatalf("expected delete-buffer cleanup to run after paste-buffer cancel: %v", err)
	}
	if !strings.Contains(string(raw), "delete-buffer -b rexlens-") {
		t.Fatalf("unexpected delete-buffer args: %q", string(raw))
	}
}

func TestSendToRexPaneNativeBlockEventSkipsModesProbe(t *testing.T) {
	binDir := t.TempDir()
	callsLog := filepath.Join(t.TempDir(), "calls.log")
	eventBody := filepath.Join(t.TempDir(), "event.json")
	rexScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
cmd="$1"
shift
case "$cmd" in
  api)
    case "$*" in
      *block.event*)
        cat > %q
        printf '{}\n'
        exit 0
        ;;
      *)
        printf '{"windows":[{"layers":[{"kind":"tiled","blocks":[{"block_id":"blk-agent"}]}]}]}\n'
        ;;
    esac
    ;;
  block)
    method="$6"
    case "$method" in
      process)
        printf '{"foreground":{"name":"claude"}}\n'
        ;;
      program_status)
        printf '{"records":[{"state":"waiting","app":"claude-code"}]}\n'
        ;;
    esac
    ;;
esac
`, callsLog, eventBody)
	if err := os.WriteFile(filepath.Join(binDir, "rex"), []byte(rexScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REX_BIN_DIR", "")
	t.Setenv("REX_SESSION", "")
	t.Setenv("REX_BLOCK", "")

	msg := deliverTextToSourcePane(t.Context(), pasteDeliveryRequest{
		repoDir:         t.TempDir(),
		fallbackSession: "sess-1",
		fallbackBlock:   "blk-agent",
		text:            "fix this bug\nline 2",
		itemDesc:        "1 comment",
	})
	done, ok := msg.(actionDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("expected success actionDoneMsg, got %+v", msg)
	}

	rawEvent, err := os.ReadFile(eventBody)
	if err != nil {
		t.Fatalf("expected block.event payload captured: %v", err)
	}
	var parsed struct {
		SessionID string `json:"session_id"`
		BlockID   string `json:"block_id"`
		Event     struct {
			Type    string `json:"type"`
			Payload struct {
				Text string `json:"text"`
			} `json:"payload"`
		} `json:"event"`
	}
	if err := json.Unmarshal(rawEvent, &parsed); err != nil {
		t.Fatalf("invalid block.event json %q: %v", string(rawEvent), err)
	}
	if parsed.SessionID != "sess-1" || parsed.BlockID != "blk-agent" ||
		parsed.Event.Type != "paste" || parsed.Event.Payload.Text != "fix this bug\nline 2" {
		t.Fatalf("unexpected block.event payload: %+v", parsed)
	}

	calls, err := os.ReadFile(callsLog)
	if err != nil {
		t.Fatal(err)
	}
	callText := string(calls)
	if strings.Contains(callText, "modes") || strings.Contains(callText, "\nsend ") || strings.HasPrefix(callText, "send ") {
		t.Fatalf("expected native block.event hot path to skip modes probe and legacy rex send, calls:\n%s", callText)
	}
}

func TestViewProgramResumeProgressBarAndWindowTitle(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	absRepo, err := filepath.Abs(repo)
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(Options{
		RepoDir:    repo,
		Scope:      snapshot.ScopeBranch,
		BranchBase: "origin/main",
		TreeSide:   TreeRight,
		TreeMode:   "changed",
		Icons:      "nerd",
		Theme:      ThemeConfig{DiffTheme: "nord"},
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 28})
	m = next.(Model)
	m.loading = false

	fc1 := snapshot.FileChange{Path: "a.go", Status: "M", Kind: snapshot.KindFile}
	fc2 := snapshot.FileChange{Path: "b.go", Status: "A", Kind: snapshot.KindFile}
	m.summary = snapshot.DiffSummary{
		Scope:      snapshot.ScopeBranch,
		TotalFiles: 2,
		Files:      []snapshot.FileChange{fc1, fc2},
	}
	m.reviewedFiles["a.go"] = fileChangeDigest(fc1)
	m.comments = []comments.Comment{
		{ID: "c1", Path: "a.go", StartLine: 1, Status: comments.StatusOpen, Body: "one"},
		{ID: "c2", Path: "b.go", StartLine: 2, Status: comments.StatusOpen, Body: "two"},
		{ID: "c3", Path: "b.go", StartLine: 3, Status: comments.StatusSent, Body: "three"},
	}
	m.recomputeDerivedCaches()

	// grepLoading emits working ProgramStatus + indeterminate ProgressBar.
	m.grepLoading = true
	gv := m.View()
	if gv.ProgramStatus == nil || gv.ProgramStatus.State != tea.ProgramStateWorking ||
		gv.ProgressBar == nil || gv.ProgressBar.State != tea.ProgressBarIndeterminate {
		t.Fatalf("expected grepLoading status and indeterminate bar, got status=%+v bar=%+v", gv.ProgramStatus, gv.ProgressBar)
	}
	m.grepLoading = false

	v := m.View()
	if v.ProgressBar == nil || v.ProgressBar.State != tea.ProgressBarDefault || v.ProgressBar.Value != 50 {
		t.Fatalf("expected ProgressBarDefault=50 for 1/2 reviewed files, got %+v", v.ProgressBar)
	}
	if !strings.HasSuffix(v.WindowTitle, " (2 open)") {
		t.Fatalf("expected WindowTitle with '(2 open)', got %q", v.WindowTitle)
	}
	if v.ProgramResume == nil || v.ProgramResume.Dir != absRepo {
		t.Fatalf("expected ProgramResume.Dir=%q, got %+v", absRepo, v.ProgramResume)
	}
	for _, wantArg := range []string{"ui", "--repo", absRepo, "--scope", "branch", "--base", "origin/main", "--tree", "right", "--tree-mode", "changed", "--icons", "nerd", "--diff-theme", "nord"} {
		if !slices.Contains(v.ProgramResume.Args, wantArg) {
			t.Fatalf("expected ProgramResume.Args to contain %q, got %v", wantArg, v.ProgramResume.Args)
		}
	}

	// Read-only scope omits open comment count from WindowTitle.
	m.scope = snapshot.ScopeCommit
	if cv := m.View(); strings.Contains(cv.WindowTitle, "open") {
		t.Fatalf("expected read-only ScopeCommit WindowTitle to omit open count, got %q", cv.WindowTitle)
	}
	m.scope = snapshot.ScopeBranch

	// Quitting clears ProgramResume, ProgramStatus, and ProgressBar.
	next, _ = m.Update(tea.KeyPressMsg{Text: "q"})
	m = next.(Model)
	if !m.quitConfirm {
		t.Fatalf("expected first q with open comments to arm quitConfirm")
	}
	next, _ = m.Update(tea.KeyPressMsg{Text: "q"})
	m = next.(Model)
	qv := m.View()
	if !m.quitting || qv.ProgramResume != nil || qv.ProgramStatus != nil || qv.ProgressBar != nil {
		t.Fatalf("expected clean quit to clear ProgramResume/ProgramStatus/ProgressBar, quitting=%v resume=%+v status=%+v bar=%+v",
			m.quitting, qv.ProgramResume, qv.ProgramStatus, qv.ProgressBar)
	}

	// Static stdin and export modes never register ProgramResume.
	stdinM := newModel(Options{StdinSummary: &snapshot.DiffSummary{Scope: snapshot.ScopeStdin}})
	if sv := stdinM.View(); sv.ProgramResume != nil {
		t.Fatalf("expected nil ProgramResume in ScopeStdin, got %+v", sv.ProgramResume)
	}
	expM := newModel(Options{RepoDir: repo, ExportCommentsFormat: "markdown"})
	if ev := expM.View(); ev.ProgramResume != nil {
		t.Fatalf("expected nil ProgramResume in export mode, got %+v", ev.ProgramResume)
	}
}
