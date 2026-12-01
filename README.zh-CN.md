<div align="center">

# rexlens

纯 Go、零侵入终端 Diff 查看与 AI Coding Agent 审查浮窗/侧边栏，原生适配 [Rex](https://www.superlogical.com/rex)，同时支持 `tmux` 与独立终端。

[English](./README.md) · **简体中文**

[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License](https://img.shields.io/badge/License-MIT-green?style=flat-square)](./LICENSE)
[![Platform](https://img.shields.io/badge/Platform-macOS%20%7C%20Linux-lightgrey?style=flat-square)](#安装)
[![Release](https://img.shields.io/github/v/release/iferrnil/rexlens?style=flat-square&label=Release)](https://github.com/iferrnil/rexlens/releases)

</div>

---

单静态二进制（`CGO_ENABLED=0`），专注做好 `agy`、`Claude Code`、`Codex CLI` 场景下的 **快速 Diff 阅读与结构化审查反馈**——不做代码编辑器、不引入 LSP、无后台守护进程，绝不修改 `.git/index` 或 `AGENTS.md`。

## 核心特性

- **3+1 作用域** — `1:Changes`（工作区）、`2:Commits`（提交历史）、`3:Branch`（PR 对比，可切换基准分支），及可选 `4:Turns`（按轮次快照）。
- **~200ms 实时监听** — 自适应 `fsnotify` 刷新，失焦静默重绘并锚定当前阅读行。
- **Agent 审查闭环** — 单行、多行（`v` / 拖选）与全局评论（`issue` / `question` / `suggestion` / `nit`），`[sent]` 防重、空闲 shell 保护，Bracketed Paste 回填至 Rex 或 `tmux`。
- **高效分拣** — 标记已审（`Space` → `✓`）、隐藏已审（`H`）、按风险（`! C T G`）或改动量排序（`O`）、侧边栏持久过滤（`/`）、快跳（`Ctrl+P`）与全仓搜索（`Ctrl+G`）。
- **半透明 TUI** — Bubble Tea v2 + Lip Gloss v2 透明画布（SGR 49）与居中浮动模态框（`:`、`?`、`m`、`Ctrl+G`）。

## 安装

**支持平台：** macOS 与 Linux（`amd64` / `arm64`）。**依赖：** Git（源码编译需 Go **1.26+**，`Ctrl+G` 可选 `rg`）。

### 一键安装（推荐）

```bash
curl -fsSL https://raw.githubusercontent.com/iferrnil/rexlens/main/install.sh | sh
```

自动校验 SHA-256 并安装预编译二进制到 `~/.local/bin/rexlens` 及 Rex 插件到 `~/.config/rex/plugins/rexlens.lua`（可选环境变量：`REXLENS_VERSION=v0.1.0`、`REXLENS_INSTALL_DIR=...`、`REXLENS_NO_REX_PLUGIN=1`）。

或从源码编译安装：

```bash
git clone https://github.com/iferrnil/rexlens.git
cd rexlens
make install
```

也可直接前往 [GitHub Releases](https://github.com/iferrnil/rexlens/releases) 手动下载压缩包。

### 在 Rex 终端启用

在 `~/.config/rex/init.lua` 中启用，随后执行 `rex api call server.config_reload "{}"`：

```lua
require("plugins.rexlens").setup({
  default_mode = "float", -- "float" | "split"
  keymap = "cmd+shift+f",
})
```

### tmux 浮窗

```tmux
bind-key R display-popup -E -w 90% -h 90% -d "#{pane_current_path}" \
  "rexlens ui --source-tmux-pane #{pane_id}"
```

## 常用命令

```bash
rexlens                                         # 打开当前仓库的交互式 Diff 视图
rexlens diff main..HEAD                         # 只读范围 Diff（同样支持 A...B）
gh pr diff 123 | rexlens                        # 从标准输入读取 Unified Diff
rexlens review PLAN.md                          # 单文件批注（非 Git 目录纯内存）
rexlens ui --stdout-comments                    # 正常退出（q）时导出 [open] 评论
rexlens install --agent agy --repo /path/repo   # 可选安装 4:Turns Hook（agy|claude|codex|all）
```

## 配置

优先级：**CLI 参数 → 环境变量 → 配置文件 → 默认值**。  
环境变量：`REXLENS_DIFF_THEME`、`REXLENS_ICONS`、`XDG_CONFIG_HOME`、`VISUAL` / `EDITOR`。

<details>
<summary>完整 Rex Lua 配置项（<code>~/.config/rex/init.lua</code>）</summary>

```lua
require("plugins.rexlens").setup({
  default_mode = "float",       -- "float" | "split"
  tree_side = "right",          -- "right" | "left"（TUI 内按 B 实时翻转）
  tree_mode = "all",            -- "all"（按 a 切仅变更）| "changed"
  icons = nil,                  -- "unicode" | "nerd" | "none"
  diff_theme = "github",        -- "github" | "catppuccin" | "tokyo" | "nord" | "minimal"
  float_width = 0.88,
  float_height = 0.88,
  split_width = 0.58,
  keymap = "cmd+shift+f",       -- 设为 false 禁用
  dock_keymap = "cmd+shift+d",  -- 浮窗 <-> 分屏不断进程切换
  live_watch = true,
  watch_debounce_ms = 200,
  colors = {                    -- Hex 或 "none" 透明背景
    add_line = "#12261e", add_word = "#1f5c41", add_gutter = "#18372a", add_sign = "#3fb950",
    del_line = "#2c161b", del_word = "#6e2736", del_gutter = "#3f1d25", del_sign = "#f85149",
    visual_bg = "#263554",
  },
  keybindings = {               -- 按动作覆盖快捷键（false / {} 禁用）
    quickOpen = { "ctrl+p" },
    revertFile = false,
  },
})
```

</details>

<details>
<summary>独立终端配置（<code>~/.config/rexlens/config.json</code>）</summary>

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

## 核心快捷键

在界面内按 **`?`** 查看完整快捷键，按 **`:`** 打开命令面板。

| 按键 | 功能 |
| --- | --- |
| `1` `2` `3` (`4`) | 切换 `Changes` / `Commits` / `Branch` / `Turns`（`,` / `.` 切上/下一条） |
| `}` / `{` · `]` / `[` | 下/上一处 Hunk · 下/上一个文件 |
| `s` · `f` · `w` | 分栏/统一视图 · 全文上下文 · 软折行 |
| `Tab` · `a` · `B` | 切换焦点 · 全仓/仅变更树 · 左右翻转侧边栏 |
| `Space` · `H` · `O` | 标已审 `✓` 并跳下一文件 · 隐藏已审 · 排序（`path`/`risk`/`churn`） |
| `/` · `Ctrl+P` · `Ctrl+G` | 搜索（侧边栏为持久过滤） · 快跳文件 · 全仓搜索 |
| `v` · `c` · `m` | 选区 · 添加评论（`Tab` 切类型） · 评论面板（`s` 回填 Agent） |
| `y` · `Y` · `e` · `x`/`X` | 复制代码 · 复制 `path:line` · 编辑/`$EDITOR` · 确认回滚 Hunk/文件 |

## 文件清单与卸载

- **本机安装：** `~/.local/bin/rexlens`、`~/.config/rex/plugins/rexlens.lua`、可选 `~/.config/rexlens/config.json`
- **仓库状态：** `<git-dir>/rexlens/`（`comments.json`、`reviewed.json`、`source-pane.json`、可选 `turns.json`），自动被 Git 忽略
- **卸载：** 执行 `make uninstall`、`rm -rf /path/to/repo/.git/rexlens`，并从 `~/.config/rex/init.lua` 移除 `require("plugins.rexlens")`

## 开发

```bash
make fmt vet lint test build
go test -run='^$' -bench=. -benchmem -count=3 ./internal/snapshot ./internal/tui
go test -tags=stress -v -race -run TestStress ./internal/snapshot ./internal/tui
```

工程契约见 [docs/architecture.md](./docs/architecture.md) 与 [docs/rex-integration.md](./docs/rex-integration.md)。

## License

基于 [MIT License](./LICENSE) 开源。
