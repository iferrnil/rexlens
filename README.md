<div align="center">

# rexlens

Pure-Go, zero-intrusion terminal diff viewer & AI coding-agent review popup/sidebar for [Rex](https://www.superlogical.com/rex), `tmux`, and standalone terminals.

**English** · [简体中文](./README.zh-CN.md)

[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/badge/License-MIT-green?style=flat-square)](./LICENSE)
[![Platform](https://img.shields.io/badge/Platform-macOS%20%7C%20Linux-lightgrey?style=flat-square)](#installation)
[![Release](https://img.shields.io/github/v/release/iferrnil/rexlens?style=flat-square&label=Release)](https://github.com/iferrnil/rexlens/releases)

</div>

---

Single static binary (`CGO_ENABLED=0`) focused strictly on **fast diff reading and structured review feedback** for `agy`, `Claude Code`, and `Codex CLI` — no code editor, no LSP client, no background daemon, and no modifications to `.git/index` or `AGENTS.md`.

## Features

- **3+1 Scopes** — `1:Changes` (working tree), `2:Commits` (history), `3:Branch` (PR review with switchable base), plus opt-in `4:Turns` (per-turn snapshots).
- **Live ~200ms Watch** — Adaptive `fsnotify` reload with unfocused silent redraw and cursor anchoring.
- **Agent Review Loop** — Line, range (`v` / mouse drag), and general comments (`issue` / `question` / `suggestion` / `nit`), `[sent]` dedup, idle-shell guard, and Bracketed Paste back into Rex or `tmux`.
- **Triage Tools** — Mark reviewed (`Space` → `✓`), hide reviewed (`H`), sort by risk (`! C T G`) or churn (`O`), persistent sidebar filter (`/`), Quick Open (`Ctrl+P`), and repo search (`Ctrl+G`).
- **Translucent TUI** — Bubble Tea v2 + Lip Gloss v2 transparent canvas (SGR 49) with floating modals (`:`, `?`, `m`, `Ctrl+G`).

## Installation

**Supported:** macOS and Linux (`amd64` / `arm64`). **Requires:** Git (and Go **1.26+** to build from source; `rg` optional for `Ctrl+G`).

### One-Line Install (Recommended)

```bash
curl -fsSL https://raw.githubusercontent.com/iferrnil/rexlens/main/install.sh | sh
```

Installs the verified pre-built binary to `~/.local/bin/rexlens` and the Rex plugin to `~/.config/rex/plugins/rexlens.lua` (optional env vars: `REXLENS_VERSION=v0.1.0`, `REXLENS_INSTALL_DIR=...`, `REXLENS_NO_REX_PLUGIN=1`).

Or build from source:

```bash
git clone https://github.com/iferrnil/rexlens.git
cd rexlens
make install
```

Or download a tarball manually from [GitHub Releases](https://github.com/iferrnil/rexlens/releases).

### Enable in Rex Terminal

Add to `~/.config/rex/init.lua`, then run `rex api call server.config_reload "{}"`:

```lua
require("plugins.rexlens").setup({
  default_mode = "float", -- "float" | "split"
  keymap = "cmd+shift+f",
})
```

### tmux Popup

```tmux
bind-key R display-popup -E -w 90% -h 90% -d "#{pane_current_path}" \
  "rexlens ui --source-tmux-pane #{pane_id}"
```

## Usage

```bash
rexlens                                         # interactive diff viewer for current repo
rexlens diff main..HEAD                         # read-only range diff (also supports A...B)
gh pr diff 123 | rexlens                        # read unified diff from stdin
rexlens review PLAN.md                          # annotate a single file (in-memory outside Git)
rexlens ui --stdout-comments                    # export [open] comments on clean quit (q)
rexlens install --agent agy --repo /path/repo   # optional 4:Turns hooks (agy|claude|codex|all)
```

## Configuration

Precedence: **CLI flags → Env vars → Config file → Defaults**.  
Env vars: `REXLENS_DIFF_THEME`, `REXLENS_ICONS`, `XDG_CONFIG_HOME`, `VISUAL` / `EDITOR`.

<details>
<summary>Full Rex Lua options (<code>~/.config/rex/init.lua</code>)</summary>

```lua
require("plugins.rexlens").setup({
  default_mode = "float",       -- "float" | "split"
  tree_side = "right",          -- "right" | "left" (toggle live with B)
  tree_mode = "all",            -- "all" (toggle live with a) | "changed"
  icons = nil,                  -- "unicode" | "nerd" | "none"
  diff_theme = "github",        -- "github" | "catppuccin" | "tokyo" | "nord" | "minimal"
  float_width = 0.88,
  float_height = 0.88,
  split_width = 0.58,
  keymap = "cmd+shift+f",       -- false to disable
  dock_keymap = "cmd+shift+d",  -- float <-> split without restarting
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

## Essential Keybindings

Press **`?`** inside `rexlens` for the full reference, or **`:`** for the command palette.

| Keys | Action |
| --- | --- |
| `1` `2` `3` (`4`) | Switch `Changes` / `Commits` / `Branch` / `Turns` (`,` / `.` step commit/turn) |
| `}` / `{` · `]` / `[` | Next/prev hunk · next/prev file |
| `s` · `f` · `w` | Split/Unified · full-file context · line wrap |
| `Tab` · `a` · `B` | Focus sidebar/diff · all/changed tree · flip sidebar side |
| `Space` · `H` · `O` | Mark reviewed `✓` & advance · hide reviewed · sort (`path`/`risk`/`churn`) |
| `/` · `Ctrl+P` · `Ctrl+G` | Search (or persistent sidebar filter) · Quick Open · repo grep |
| `v` · `c` · `m` | Visual range · add comment (`Tab` cycles kind) · Comments modal (`s` sends to agent) |
| `y` · `Y` · `e` · `x`/`X` | Copy code · copy `path:line` · edit/`$EDITOR` · confirm revert hunk/file |

## Files & Uninstall

- **Installed:** `~/.local/bin/rexlens`, `~/.config/rex/plugins/rexlens.lua`, optional `~/.config/rexlens/config.json`
- **Per-repo state:** `<git-dir>/rexlens/` (`comments.json`, `reviewed.json`, `source-pane.json`, optional `turns.json`) — automatically ignored by Git
- **Uninstall:** run `make uninstall`, `rm -rf /path/to/repo/.git/rexlens`, and remove `require("plugins.rexlens")` from `~/.config/rex/init.lua`

## Development

```bash
make fmt vet lint test build
go test -run='^$' -bench=. -benchmem -count=3 ./internal/snapshot ./internal/tui
go test -tags=stress -v -race -run TestStress ./internal/snapshot ./internal/tui
```

See [docs/architecture.md](./docs/architecture.md) and [docs/rex-integration.md](./docs/rex-integration.md) for engineering contracts.

## License

Released under the [MIT License](./LICENSE).
