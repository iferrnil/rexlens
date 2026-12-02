# Rex & Host Integration Contract

Read this document before modifying `rex/rexlens.lua`, `internal/tui/rexsend.go`, or any Rex / `tmux` host interaction.

## Host Boundaries

- Implement all Rex host orchestration in `rex/rexlens.lua` using pure Rex Lua APIs. **Never patch the Rex binary.**
- Do not bind `Cmd` key combinations inside the TUI — reserve them for Rex host orchestration.
- Rex custom action names registered via `rex.action` in `init.lua` must contain **no dots** (e.g., `rexlens_open`, `rexlens_float`, `rexlens_split`, `rexlens_toggle_dock`).

## Runtime & API Gotchas

- **Environment variables & binary resolution:** Rex injects `REX_BLOCK`, `REX_SERVER`, and `REX_BIN_DIR` into terminal panes (`REX_SESSION` is not guaranteed to be set). Detect Rex and resolve the `rex` binary using `REX_BLOCK` and `$REX_BIN_DIR/rex`, falling back to `rex whoami --json` when the session ID is missing.
- **Unit test environment isolation:** Running `go test` inside a Rex terminal inherits host `REX_*` environment variables. Any test exercising Rex detection **must** explicitly clear or set `REX_BLOCK`, `REX_SESSION`, and `REX_BIN_DIR` via `t.Setenv` to prevent host leakage.
- **CLI vs. Lua method naming:**
  - CLI `rex block call` expects **short method names** (e.g., `process`, `modes`, `program_status`).
  - Lua `rex.call` expects **fully qualified namespaces** (e.g., `com.superlogical.terminal.*`).
- **Focus & cross-layer deduplication:**
  - The focused block ID lives at the window level (`window.focused_block_id`), not on individual layers.
  - Minimizing a split pane moves it to a `floating` layer with `state == "minimized"`. Always scan across **all** layers (`tiled` + `floating`) when looking up an existing `rexlens` block to avoid spawning duplicates.
- **Source-pane handoff (`source-pane.json`):** `rex/rexlens.lua` atomically writes `<git-dir>/rexlens/source-pane.json` when invoked from a non-`rexlens` pane. `internal/tui/rexsend.go` validates the recorded target against `session.view` and rejects self-references before falling back to peer-pane lookup.
- **Delivery & pre-send probes:** Comment and snippet handoff uses Rex native `block.event` (`type: "paste"`) over stdin (`-`), falling back to `modes` (DEC 2004) + `rex send` only on older Rex servers. Before pasting, run concurrent short-timeout probes for `process` (idle-shell guard) and `program_status` (busy-agent handling). `View()` also emits OSC 7501 (`ProgramStatus`), OSC 9;4 (`ProgressBar`), and OSC 7577 (`ProgramResume`) when supported by the host terminal.
- **`tmux` fallback:** Outside Rex, pass `--source-tmux-pane #{pane_id}` (or `REXLENS_SOURCE_TMUX_PANE`) so `m → s` pastes into the invoking `tmux` pane.

## Local Deployment & Reload Verification

- Run `make install` to build and copy `bin/rexlens` to `~/.local/bin/rexlens` and `rex/rexlens.lua` to `~/.config/rex/plugins/rexlens.lua`.
- After updating `rex/rexlens.lua` and running `make install`, verify config reload succeeds cleanly (`diagnostics: []`):

```bash
rex api call server.config_reload "{}"
```
