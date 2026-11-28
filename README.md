<div align="center">

# rexlens

**A pure-Go, zero-intrusion terminal Diff viewer & AI coding-agent review popup/sidebar for [Rex](https://www.superlogical.com/rex)**  
*Built for live review loops with `agy`, `Claude Code`, and `Codex CLI` — with native `tmux` and standalone terminal support.*

**English** · [简体中文](./README.zh-CN.md)

[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green?style=flat-square)](./LICENSE)
[![Platform](https://img.shields.io/badge/Platform-macOS%20%7C%20Linux-lightgrey?style=flat-square)](#installation--setup)
[![Zero CGO](https://img.shields.io/badge/Binary-Single%20Static%20%28CGO__ENABLED%3D0%29-blue?style=flat-square)](#development--benchmarks)

</div>

---

## Why rexlens?

When coding alongside AI agents in the terminal, reviewing diffs shouldn't require switching to a browser, polluting your repo, or fighting an IDE. `rexlens` is a single static binary focused strictly on **fast diff reading and structured review feedback** — no code editor, no LSP client, and no patches to Rex.

```mermaid
flowchart LR
    Agent["AI Agent Pane\n(agy / claude / codex)"] -- "edits files" --> FS["Working Tree"]
    FS -- "~200ms fsnotify\n(unfocused silent redraw)" --> RL["rexlens Float / Split\n(Translucent TUI)"]
    RL -- "inline / multi-line comments\n(m → s, Bracketed Paste)" --> Agent
```

### Highlights

- **3+1 Review Scopes** — `1:Changes` (working tree), `2:Commits` (read-only history), `3:Branch` (PR review with switchable base ref), plus optional `4:Turns` (per-turn snapshots via agent hooks).
- **Translucent Floating UI** — Built on Bubble Tea v2 + Lip Gloss v2 with an SGR 49 transparent root canvas and centered floating modals (`:` Command Palette, `?` Help, `m` Comments, `Ctrl+G` Repo Search, Branch Base Picker).
- **Live ~200ms Watch** — Adaptive `fsnotify` watcher with FD-budget control and single-flight reload queue. Silently redraws while unfocused and keeps your cursor anchored to the line you're reading.
- **Agent Review Loop** — Single-line, multi-line (`v` / mouse drag), and general review comments (`issue` / `question` / `suggestion` / `nit`), `[sent]` dedup tracking, idle-shell guard, and automatic Bracketed Paste back into your invoking Rex or `tmux` pane.
- **High-Signal Triage** — Mark files reviewed (`Space` → `✓`) with auto-advance and digest-based invalidation, hide reviewed files (`H`), sort by risk (`! C T G`) or churn (`O`), persistent tree filter (`/`), and one-shot Quick Open (`Ctrl+P`).
- **Diff, Pipe & Doc Review** — Works standalone with `rexlens diff A..B`, `git diff | rexlens`, `gh pr diff | rexlens`, `rexlens review PLAN.md`, and blocking `--stdout-comments` export gates.
- **Zero-Intrusion Guarantee** — Never touches `.git/index`, never edits your `AGENTS.md` or source files, and stores all metadata under `<git-dir>/rexlens/`.

---

## Table of Contents

- [Installation & Setup](#installation--setup)
  - [Rex Terminal (Recommended)](#1-rex-terminal-recommended)
  - [tmux Popup](#2-tmux-popup)
  - [Standalone Terminal (`config.json`)](#3-standalone-terminal-configjson)
- [CLI Quick Reference](#cli-quick-reference)
- [Usage Tutorials](#usage-tutorials)
  - [1. Live AI Agent Review & Paste-Back Loop](#1-live-ai-agent-review--paste-back-loop)
  - [2. Large PR / Branch Final Review](#2-large-pr--branch-final-review)
  - [3. Commit Ranges, Piped Diffs & Export Gates](#3-commit-ranges-piped-diffs--export-gates)
  - [4. Reviewing Design Docs & Plans (`rexlens review`)](#4-reviewing-design-docs--plans-rexlens-review)
  - [5. Optional Per-Turn Snapshots (`4:Turns`)](#5-optional-per-turn-snapshots-4turns)
- [Keybindings](#keybindings)
- [Zero-Intrusion File Inventory & Uninstall](#zero-intrusion-file-inventory--uninstall)
- [Development & Benchmarks](#development--benchmarks)
- [License](#license)

---

## Installation & Setup

**Prerequisites:** Go **1.26+**, Git. Full-repo text search (`Ctrl+G`) uses `rg` when available and automatically falls back to `git grep`.

### 1. Rex Terminal (Recommended)

```bash
git clone https://github.com/iferrnil/rexlens.git
cd rexlens
make install
```

`make install` builds and installs:
- `~/.local/bin/rexlens` *(ensure `~/.local/bin` is in your `PATH`)*
- `~/.config/rex/plugins/rexlens.lua`

Add the minimal setup to `~/.config/rex/init.lua`:

```lua
require("plugins.rexlens").setup({
  default_mode = "float", -- "float" (adaptive centered popup) | "split" (right pane)
  keymap = "cmd+shift+f", -- open / minimize / restore
})
```

Reload Rex config with `rex api call server.config_reload "{}"` (or restart Rex), then press **`Cmd+Shift+F`** in any Git repository pane.

<details>
<summary><strong>Full Rex Lua configuration options</strong></summary>

```lua
require("plugins.rexlens").setup({
  default_mode = "float",       -- "float" | "split"
  tree_side = "right",          -- "right" | "left" (toggle live with B)
  tree_mode = "all",            -- "all" (toggle live with a) | "changed"
  icons = nil,                  -- "unicode" | "nerd" | "none" (nil inherits config.json / $REXLENS_ICONS)
  diff_theme = "github",        -- "github" | "catppuccin" | "tokyo" | "nord" | "minimal"
  float_width = 0.88,
  float_height = 0.88,
  split_width = 0.58,           -- right split width ratio
  keymap = "cmd+shift+f",       -- set to false to disable default binding
  dock_keymap = "cmd+shift+d",  -- optional: switch float <-> right split without restarting
  live_watch = true,            -- real-time ~200ms watch (default true)
  watch_debounce_ms = 200,
  colors = {                    -- optional hex overrides (or "none" for transparent line bg)
    add_line = "#12261e", add_word = "#1f5c41", add_gutter = "#18372a", add_sign = "#3fb950",
    del_line = "#2c161b", del_word = "#6e2736", del_gutter = "#3f1d25", del_sign = "#f85149",
    visual_bg = "#263554",
  },
  keybindings = {               -- optional per-action TUI overrides (false / {} to disable)
    quickOpen = { "ctrl+p" },
    repoSearch = { "ctrl+g" },
    revertHunk = false,
    revertFile = false,
  },
})
```

</details>

### 2. tmux Popup

Bind a popup key in `~/.tmux.conf` and pass the invoking pane ID to enable `m → s` paste-back:

```tmux
bind-key R display-popup -E -w 90% -h 90% -d "#{pane_current_path}" \
  "rexlens ui --source-tmux-pane #{pane_id}"
```

### 3. Standalone Terminal (`config.json`)

Run `rexlens` directly in any terminal. Optional global defaults live in `~/.config/rexlens/config.json` (CLI flags take precedence):

<details>
<summary><strong>Example <code>~/.config/rexlens/config.json</code></strong></summary>

```json
{
  "diffTheme": "github",
  "icons": "unicode",
  "liveWatch": true,
  "watchDebounceMs": 200,
  "colors": {
    "addLine": "#12261e",
    "delLine": "#2c161b"
  },
  "keybindings": {
    "quickOpen": ["ctrl+p"],
    "revertFile": false
  }
}
```

</details>

---

## CLI Quick Reference

| Command | Description |
| --- | --- |
| `rexlens` / `rexlens ui` | Open interactive diff viewer for the current Git repository |
| `rexlens diff <range>` | Open read-only diff for any Git range (e.g. `main..HEAD`, `main...feature`) |
| `git diff \| rexlens` | Read unified diff directly from stdin (`gh pr diff 123 \| rexlens` works too) |
| `rexlens review <file>` | Review and annotate a single file (e.g. `PLAN.md`, `AGENTS.md`); zero disk writes outside Git |
| `rexlens ui --stdout-comments` | Export `[open]` comments on clean quit (`q`) as `markdown` or `json` (`--export-format`, `--export-file`) |
| `rexlens install --agent <name>` | Install/uninstall optional `4:Turns` snapshot hooks (`agy`, `claude`, `codex`, `all`; supports `--dry-run`) |

---

## Usage Tutorials

### 1. Live AI Agent Review & Paste-Back Loop

1. From an AI agent pane (`agy`, `claude`, or `codex`) in Rex, press **`Cmd+Shift+F`** to launch `rexlens`.
2. While the agent edits files in the other pane, `rexlens` silently refreshes in the background and keeps your reading line anchored. Press **`Cmd+Shift+F`** to minimize/restore, or use **`dock_keymap`** / `rexlens_toggle_dock` to toggle between floating popup and right split without restarting.
3. Annotate issues as you read:
   - Press **`c`** on a line, or select multiple lines with **`v` / left-mouse drag** and press **`c`**; cycle comment type with **`Tab`** (`issue` / `question` / `suggestion` / `nit`) and press **`Enter`** to save.
   - Or press **`s`** in visual mode to send a fenced code snippet straight to the agent pane, **`y` / right-click** to copy clean code, or **`Y`** to copy `path:line`.
4. Press **`m`** to open the floating Comments modal:
   - Press **`a`** to add a general review note not tied to a specific line;
   - Press **`Space`** to cherry-pick specific comments, or press **`s`** to paste all `[open]` comments as Markdown into the agent's input box (automatically marked `[sent]` to prevent duplicate sends; press **`S`** to send only the current comment);
   - Built-in safety guards abort accidental pastes if the target pane is at an idle shell prompt and warn if the agent is still working.

### 2. Large PR / Branch Final Review

1. Press **`3`** (or click `3:Branch` in the header) to compare your branch against its base (`main`/`master`/upstream auto-detected; click `⎇ <base>` in the sidebar or run `:` → `Switch Branch Diff Base Ref` to change it anytime).
2. Press **`O`** to sort the file tree by **`risk`** or **`churn`**:
   - `!` — Suspected hardcoded secret/credential
   - `C` — Config / CI / infrastructure files (`.github/workflows/*`, `.env*`, `Dockerfile`, `*.tf`)
   - `T` — Deleted or skipped tests (`t.Skip`, `skip`, etc.)
   - `G` — Lockfiles / generated artifacts (auto-collapsed over 80 lines or 5 hunks; press `Enter` to expand)
3. Press **`Space`** when done with a file to mark it reviewed (**`✓`**) and auto-jump to the next unreviewed file. Press **`H`** to hide reviewed files.
4. To focus on a specific module, press **`Tab`** to focus the sidebar and press **`/`** + `Enter` — the filter **stays active** while you step through matching files with **`]` / `Space`** (press **`Esc`** to clear). For a one-shot file jump from anywhere, press **`Ctrl+P`**.

### 3. Commit Ranges, Piped Diffs & Export Gates

```bash
# Inspect any Git range read-only
rexlens diff main..HEAD
rexlens diff main...feature

# Pipe diffs from Git or GitHub CLI without cloning
git diff HEAD~3..HEAD | rexlens
gh pr diff 123 | rexlens

# Blocking review gate: export [open] comments on clean exit (q); Ctrl+C aborts without exporting
rexlens ui --stdout-comments --export-format markdown
rexlens diff main..HEAD --stdout-comments --export-format json --export-file review.json
```

### 4. Reviewing Design Docs & Plans (`rexlens review`)

```bash
rexlens review PLAN.md
```

Great for reviewing implementation plans, RFCs, or `AGENTS.md` before writing code:
- Supports in-file search (**`/`**), line/range comments (**`v` / `c`**), and direct paste-back (**`m → s`**);
- Automatically switches to pure in-memory comments in non-Git directories — never creates `.git` or temporary files.

### 5. Optional Per-Turn Snapshots (`4:Turns`)

No hooks are required for normal diff review or comment paste-back. Install hooks only if you want automatic per-turn diff snapshots (`4:Turns`):

```bash
# Preview exact local config paths first (never touches AGENTS.md)
rexlens install --agent agy --dry-run --repo /path/to/repo

# Install for agy, claude, codex, or all
rexlens install --agent agy --repo /path/to/repo

# Uninstall cleanly anytime
rexlens install --agent agy --uninstall --repo /path/to/repo
```

---

## Keybindings

### Main View

| Keys | Action |
| --- | --- |
| `:` / `?` / `q` | Command palette (fuzzy action search) / scrollable help / quit (confirms if open comments exist; `Ctrl+C` force-quits) |
| `1` `2` `3` (`4`) / click tab | Switch `Changes` / `Commits` / `Branch` / `Turns` (`,` / `.` step previous/next commit or turn) |
| `j`/`k` · `↑`/`↓` · `d`/`u` · `g`/`G` | Move line / half-page scroll / jump top & bottom (mouse wheel & click supported) |
| `h`/`l` · `←`/`→` · `0` | Sidebar fold/unfold or jump to parent dir; diff horizontal scroll & reset (`0`) |
| `}` / `{` · `]` / `[` · `Ctrl+O` | Next/prev hunk · next/prev visible file · jump back |
| `s` / `\|` · `f` · `w` | Toggle Split / Unified · full-file context / hunks only · soft line wrap |
| `Tab` · `a` · `b`/`Ctrl+B` · `B` | Switch pane focus · full repo tree / changed only · show/hide sidebar · flip sidebar left/right |
| `Space` · `H` · `O` | Mark/unmark reviewed `✓` & advance · hide/show reviewed · cycle sort (`path` / `risk` / `churn`) |
| `/` · `n`/`N` · `Ctrl+P` · `Ctrl+G` | In-diff search (or persistent tree filter in sidebar) · next/prev match · Quick Open · repo-wide grep |
| `v` / drag · `c` · `t` · `D` | Visual line range (in split, `h`/`l` switches side) · add comment (`Tab` cycles kind) · toggle status · delete |
| `m` · `y` / right-click · `Y` | Open floating Comments modal · copy clean code (no line numbers / `+/-`) · copy `path:line` |
| `x` / `X` · `e` · `r` | Two-step confirm revert hunk / file (read-only in history & pipe views) · edit comment or open `$EDITOR` · reload |

### Comments Modal (`m`)

| Keys | Action |
| --- | --- |
| `j`/`k` · `↑`/`↓` · `Enter` | Move selection (with 3-line body & code snippet preview) / jump to comment location |
| `Space` · `s` · `S` | Multi-select · send selected (or all `[open]`) to source pane · send current comment only |
| `f` / `Tab` · `K` · `t` | Toggle `open`/`all` filter · cycle comment kind (`issue`/`question`/`suggestion`/`nit`) · toggle `open`/`resolved` |
| `a` · `e` · `y` · `D` · `p` | Add general comment · edit body · copy Markdown · confirm delete · confirm prune `sent`/`resolved`/`stale` |
| `Esc` / click outside | Clear selection or close modal |

---

## Zero-Intrusion File Inventory & Uninstall

Every file written by `rexlens` is explicit, local, and cleanly removable — no background daemon and no `LaunchAgent`:

1. **Local Installation**
   - `~/.local/bin/rexlens` — Single static executable
   - `~/.config/rex/plugins/rexlens.lua` — Rex Lua plugin
   - `~/.config/rex/init.lua` — User-added `require("plugins.rexlens").setup(...)`
   - `~/.config/rexlens/config.json` — Optional user config
2. **Per-Repository State** *(stored inside `<git-dir>/rexlens/`, ignored by Git automatically)*
   - `<git-dir>/rexlens/comments.json` — Review comments & sha256 context anchors
   - `<git-dir>/rexlens/reviewed.json` — Per-scope reviewed file digests (auto-invalidated on change)
   - `<git-dir>/rexlens/source-pane.json` — Last invoking Rex source pane ID
   - `<git-dir>/rexlens/turns.json` — Written only if turn hooks are installed (capped at 50 turns)
3. **Complete Uninstall**
   ```bash
   make uninstall
   rm -rf /path/to/repo/.git/rexlens
   ```
   Then remove the `require("plugins.rexlens")` block from `~/.config/rex/init.lua`.

---

## Development & Benchmarks

```bash
make fmt                              # gofmt -s -w .
make vet                              # go vet ./...
make test                             # go test -v -race ./...
make lint                             # golangci-lint run ./...
make build                            # build bin/rexlens

# Micro-benchmarks & heavy stress suite (3,000-file repo / 10k-line render / watcher burst)
go test -run='^$' -bench=. -benchmem -count=3 ./internal/snapshot ./internal/tui
go test -tags=stress -v -race -run TestStress ./internal/snapshot ./internal/tui
```

Further engineering documentation:
- [docs/architecture.md](./docs/architecture.md) — Package boundaries, diff/comment contracts, and TUI performance rules
- [docs/rex-integration.md](./docs/rex-integration.md) — Rex CLI/Lua contracts and test isolation guidelines

---

## License

[MIT](./LICENSE) © 2026 iferrnil
