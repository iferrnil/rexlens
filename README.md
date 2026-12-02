# rexlens

Pure-Go (`CGO_ENABLED=0`), zero-intrusion terminal diff viewer and AI coding-agent review popup/sidebar for [Rex](https://www.superlogical.com/rex), `tmux`, and standalone terminals. Focused strictly on fast diff reading and structured review feedback for `agy`, `Claude Code`, and `Codex CLI`, without modifying `.git/index` or acting as an editor or LSP client.

## Features

- **3+1 Scopes & Staged Filter** — `1:Changes` (with read-only `S` / `--changes` sub-filter for `all`, `staged`, and `unstaged`), `2:Commits` (history), `3:Branch` (switchable base ref plus structured branch/base/merge-base agent context), and opt-in `4:Turns` (per-turn snapshots), alongside `rexlens diff <range>`, piped unified diffs, and `rexlens review <file>`.
- **Bidirectional Agent Annotations** — Leave inline, multi-line (`v` / mouse drag), or general comments (`issue`, `question`, `suggestion`, `nit`) via the floating multi-line composer (`c`, `m`), or let coding agents attach inline sidecar notes (`[@author]`, `note` kind) via `rexlens comment add` that stay excluded from default send/export/quit flows.
- **Native Rex & Bubble Tea v2.2 Integration** — Delivers review checklists over Rex `block.event` (`paste`) with an idle-shell guard and legacy fallback, while emitting Bubble Tea `ProgramResume` (OSC 7577), `ProgramStatus` (OSC 7501), `ProgressBar` (OSC 9;4), and open-comment `WindowTitle` updates.
- **Live Watch (~200ms)** — Adaptive `fsnotify` reload with unfocused silent redraws and cursor position anchoring.
- **Triage & Fast Navigation** — Reviewed file marks (`Space` → `✓`), hide-reviewed filter (`H`), tree sorting by path, risk (`! C T G`), or churn (`O`), live incremental `/` diff search, persistent sidebar `/` filter, Quick Open (`Ctrl+P`), and repo grep (`Ctrl+G`).
- **Translucent TUI** — Bubble Tea v2 + Lip Gloss v2 transparent canvas (`SGR 49`) with floating modals (`:`, `?`, `m`, `Ctrl+G`, comment composer).

## Installation

Supported on **macOS** and **Linux** (`amd64` / `arm64`). Requires Git; `rg` is optional for `Ctrl+G`, Rex or `tmux` is optional for source-pane delivery, and Go **1.26+** is required when building from source.

Install the pre-built binary (`~/.local/bin/rexlens`) and Rex Lua plugin (`~/.config/rex/plugins/rexlens.lua`):

```sh
curl -fsSL https://raw.githubusercontent.com/iferrnil/rexlens/main/install.sh | sh
```

Optional installer environment variables: `REXLENS_VERSION=v0.2.0`, `REXLENS_INSTALL_DIR=...`, and `REXLENS_NO_REX_PLUGIN=1`.

Or build from source or download a release tarball from [GitHub Releases](https://github.com/iferrnil/rexlens/releases):

```sh
git clone https://github.com/iferrnil/rexlens.git
cd rexlens
make install
```

## Usage

Enable the plugin in `~/.config/rex/init.lua` and reload Rex config with `rex api call server.config_reload "{}"`:

```lua
require("plugins.rexlens").setup({
  default_mode = "float",
  keymap = "cmd+shift+f",
})
```

Press `Cmd+Shift+F` inside an active Rex session to review changes alongside `agy`, `Claude Code`, or `Codex CLI`, or launch `rexlens` directly from your shell:

```sh
rexlens                                         # interactive diff viewer for the current repo
rexlens ui --scope branch --base main           # review branch changes vs main
rexlens ui --changes staged                     # inspect staged changes (HEAD vs Git index)
rexlens diff main..HEAD                         # read-only range diff (also supports A...B)
gh pr diff 123 | rexlens                        # inspect a piped unified diff from stdin
rexlens review PLAN.md                          # annotate a single file (in-memory outside Git)
rexlens ui --stdout-comments                    # print human [open] comments as Markdown on quit (q)
```

## Diff Scopes and Staged/Unstaged Filtering

Switch live between scopes with `1` (`Changes`), `2` (`Commits`), `3` (`Branch`), and `4` (`Turns`), or click the tabs in the header. In `2:Commits` and `4:Turns`, press `,` and `.` to step through commits or agent turns.

In `1:Changes`, press `S` (or click the `• staged` / `• unstaged` header badge, or run `--changes staged|unstaged`) to cycle between all uncommitted changes (`HEAD -> WORKTREE`), staged changes only (`HEAD -> INDEX`), and unstaged changes plus untracked files (`INDEX -> WORKTREE`) without modifying `.git/index`. Full-file context (`f`) reads blobs directly from `INDEX` in staged mode, and reverting (`x` / `X`) is disabled until switching back to `all`.

When reviewing `3:Branch`, press `:` and select **Switch Branch Diff Base Ref** (or click the `⎇ ... ▾` banner) to change the base branch; comments and visual selections sent to an agent include the resolved branch, base ref, and merge-base hash automatically.

To enable opt-in `4:Turns` snapshots for your coding agent hooks:

```sh
rexlens install --agent agy --repo /path/to/repo    # supports agy | claude | codex | all
```

## Bidirectional Agent Annotations

Reviewers can press `c` on any diff line, drag-select or toggle `v` for multi-line ranges, or press `m` then `a` for a general comment using the floating multi-line composer (`Tab` cycles `issue`, `question`, `suggestion`, and `nit`; `Shift+Enter`, `Alt+Enter`, or `Ctrl+J` inserts a newline). Press `v` then `s` to send a code excerpt straight to the invoking agent pane, or open the Comments modal (`m`) and press `s` to deliver all human `open` items (marking them `[sent]` to prevent duplicates). On inline comment rows in the diff view, `e` edits, `t` toggles `open`/`resolved`, and `D` asks for confirmation before deleting.

Coding agents can also leave inline explanations or decision points directly on code lines via `rexlens comment`:

```sh
# Agent leaves a non-blocking inline note anchored to lines 42-48 of internal/tui/actions.go
rexlens comment add \
  --repo /path/to/repo \
  --path internal/tui/actions.go \
  --line 42 \
  --end-line 48 \
  --author agy \
  --kind note \
  --body "Kept legacy send fallback here for older Rex servers."

# Query open comments filtered by author or status
rexlens comment list --repo /path/to/repo --status open --author agy
```

Line-anchored `add` calls extract the source snippet and compute a `ContextHash` so comments relocate or mark stale when files change. Agent annotations render with `[@author]` and `[note]` badges in the diff view and Comments modal, and are skipped by default during `m → s`, `m → y`, `--stdout-comments`, and `q` quit confirmation so they do not bounce back to the agent unless explicitly selected with `Space` or sent individually with `S` inside the modal.

## Triage, Search, and Keybindings

Navigate files in the sidebar with `j`/`k`, jump between hunks (`}`/`{`) or changed files (`]`/`[`), mark files reviewed (`Space` → `✓`), hide reviewed files (`H`), and cycle sidebar sorting (`O`) between path, heuristic risk (`! C T G`), and churn. Press `/` in the diff pane for live incremental search (`n`/`N` or `↑`/`↓` to step matches, `Esc` to restore your prior cursor), `/` in the sidebar for persistent file filtering, `Ctrl+P` for Quick Open, `Ctrl+G` for repo-wide search, and `Ctrl+O` to jump back.

Press `?` inside `rexlens` for the full shortcut reference or `:` for the command palette.

| Keys | Action |
| --- | --- |
| `1` `2` `3` (`4`) | Switch `Changes` / `Commits` / `Branch` / `Turns` (`,` / `.` step history) |
| `S` | Cycle `1:Changes` filter: `all` → `staged` → `unstaged` |
| `}` / `{` · `]` / `[` | Next/prev hunk · next/prev changed file |
| `s` · `f` · `w` | Toggle split/unified · full-file context · line wrap |
| `Tab` · `a` · `B` | Switch pane focus · all/changed tree · flip sidebar side |
| `Space` · `H` · `O` | Toggle reviewed `✓` · hide reviewed · sort (`path`/`risk`/`churn`) |
| `/` · `Ctrl+P` · `Ctrl+G` | Search diff (or filter tree) · Quick Open · repo grep |
| `v` · `c` · `m` | Visual selection · inline comment · Comments modal (`s` sends open human items) |
| `y` · `Y` · `e` · `x`/`X` | Copy code · copy `path:line` · edit/`$EDITOR` · confirm revert hunk/file |

## Rex Terminal and tmux Integration

<details>
<summary>Full Rex Lua options (<code>~/.config/rex/init.lua</code>)</summary>

```lua
require("plugins.rexlens").setup({
  bin = "rexlens",
  default_mode = "float",       -- "float" | "split"
  tree_side = "right",          -- "right" | "left" (toggle live with B)
  tree_mode = "all",            -- "all" (toggle live with a) | "changed"
  icons = nil,                  -- nil = config.json / $REXLENS_ICONS / "unicode" ("unicode" | "nerd" | "none")
  diff_theme = nil,             -- nil = config.json / $REXLENS_DIFF_THEME / "github" ("github" | "catppuccin" | "tokyo" | "nord" | "minimal")
  auto_bounds = true,
  float_width = 0.88,
  float_height = 0.88,
  split_width = 0.58,
  keymap = "cmd+shift+f",       -- false to disable
  dock_keymap = "cmd+shift+d",  -- float <-> right split toggle without restarting
  live_watch = true,
  watch_debounce_ms = 200,
  colors = {                    -- hex or "none" for transparent bg
    add_line = "#12261e", add_word = "#1f5c41", add_gutter = "#18372a", add_sign = "#3fb950",
    del_line = "#2c161b", del_word = "#6e2736", del_gutter = "#3f1d25", del_sign = "#f85149",
    visual_bg = "#263554",
  },
  keybindings = {               -- per-action overrides (false / {} to disable)
    quickOpen = { "ctrl+p" },
    revertFile = false,
  },
})
```

</details>

For `tmux`, bind a popup that forwards the invoking pane ID:

```tmux
bind-key R display-popup -E -w 90% -h 90% -d "#{pane_current_path}" \
  "rexlens ui --source-tmux-pane #{pane_id}"
```

## Configuration and State

Configuration precedence is **CLI flags → Env vars → Config file → Defaults**. Supported environment variables include `REXLENS_DIFF_THEME`, `REXLENS_ICONS`, `REXLENS_SOURCE_SESSION`, `REXLENS_SOURCE_BLOCK`, `REXLENS_SOURCE_TMUX_PANE`, `XDG_CONFIG_HOME`, `VISUAL`, and `EDITOR`.

<details>
<summary>Standalone config (<code>~/.config/rexlens/config.json</code>)</summary>

```json
{
  "diffTheme": "github",
  "icons": "unicode",
  "liveWatch": true,
  "watchDebounceMs": 200,
  "keybindings": {
    "quickOpen": ["ctrl+p"],
    "revertFile": false
  }
}
```

</details>

Installed artifacts live at `~/.local/bin/rexlens`, `~/.config/rex/plugins/rexlens.lua`, and optionally `~/.config/rexlens/config.json`. Per-repo review state is persisted under `<git-dir>/rexlens/` (`comments.json`, `reviewed.json`, `source-pane.json`, and optional `turns.json`) so Git status stays clean. To uninstall, run `make uninstall`, remove `.git/rexlens` in any annotated repos, and remove `require("plugins.rexlens")` from `~/.config/rex/init.lua`.

## Development

```sh
make fmt vet lint test build
go test -run='^$' -bench=. -benchmem -count=3 ./internal/snapshot ./internal/tui
go test -tags=stress -v -race -run TestStress ./internal/snapshot ./internal/tui
```

## Related Docs

- [README (简体中文)](https://github.com/iferrnil/rexlens/blob/main/README.zh-CN.md) — Chinese documentation
- [Architecture](https://github.com/iferrnil/rexlens/blob/main/docs/architecture.md) — Package boundaries, security contracts, TUI rendering, and benchmark conventions
- [Rex Integration](https://github.com/iferrnil/rexlens/blob/main/docs/rex-integration.md) — Rex Lua/CLI contracts, `REX_*` env vars, cross-layer deduplication, and test isolation
- [Rex Lua Plugin](https://github.com/iferrnil/rexlens/blob/main/rex/rexlens.lua) — Floating/split launcher and dock actions for Rex

## Related Work

- [Rex](https://www.superlogical.com/rex) — Programmable terminal emulator with native floating/split blocks, `block.event`, and OSC resume/status support
- [Bubble Tea](https://github.com/charmbracelet/bubbletea) & [Lip Gloss](https://github.com/charmbracelet/lipgloss) — Go TUI framework and terminal layout/styling library powering the translucent canvas
- [delta](https://github.com/dandavison/delta) — Syntax-highlighting pager for Git diffs
- [lazygit](https://github.com/jesseduffield/lazygit) — Full Git workflow TUI (unlike `rexlens`, which stays focused purely on diff reading and AI agent review loops)

## License

See [LICENSE](https://github.com/iferrnil/rexlens/blob/main/LICENSE).
