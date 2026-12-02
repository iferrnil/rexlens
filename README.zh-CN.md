# rexlens

纯 Go（`CGO_ENABLED=0`）实现的零侵入终端 Diff 阅读器与 AI Agent 审阅浮窗/侧边栏，原生适配 [Rex](https://www.superlogical.com/rex)、`tmux` 与独立终端。专注于面向 `agy`、`Claude Code` 和 `Codex CLI` 的高效 Diff 阅读与结构化审阅反馈，绝不修改 `.git/index`，也不内置代码编辑器或 LSP 客户端。

## 核心特性

- **3+1 审阅范围与暂存过滤** — 支持 `1:Changes`（含只读 `S` / `--changes` 子过滤：`all`、`staged`、`unstaged`）、`2:Commits`（提交历史）、`3:Branch`（支持切换基准分支并自动附带分支/基准/merge-base 上下文）及可选 `4:Turns`（每轮变更快照），并兼容 `rexlens diff <range>`、管道统一 Diff 与单文件 `rexlens review <file>`。
- **双向 Agent 行内批注** — 通过浮窗多行评论框（`c`、`v` 框选、`m`）向 Agent 发送结构化评审（`issue`、`question`、`suggestion`、`nit`）；Agent 也可通过 `rexlens comment add` 在代码行挂载说明批注（`[@author]` 与 `[note]` 徽标），且默认不回弹也不阻塞 `q` 退出。
- **Rex 与 Bubble Tea v2.2 原生协议** — 基于 Rex `block.event`（`paste`）投递评审清单（附带空闲 Shell 护栏与旧版回退），同时支持 Bubble Tea `ProgramResume`（OSC 7577）、`ProgramStatus`（OSC 7501）、`ProgressBar`（OSC 9;4）以及未发评论数窗口标题。
- **实时监听（~200ms）** — 自适应 `fsnotify` 刷新，支持失焦静默重绘与光标锚点保持。
- **审阅分流与检索** — 已审文件标记（`Space` → `✓`）、隐藏已审（`H`）、按路径/风险（`! C T G`）/改动量排序（`O`）、`/` 实时增量文件内搜索、侧边栏持久化过滤（`/`）、Quick Open（`Ctrl+P`）以及全仓搜索（`Ctrl+G`）。
- **透明画布与浮窗** — 基于 Bubble Tea v2 + Lip Gloss v2 的透明终端渲染（`SGR 49`）与浮动弹窗（`:`、`?`、`m`、`Ctrl+G`、多行评论框）。

## 安装

支持 **macOS** 与 **Linux**（`amd64` / `arm64`）。运行依赖 Git；全仓搜索 `Ctrl+G` 可选依赖 `rg`，窗格投递可选依赖 Rex 或 `tmux`，源码编译需 Go **1.26+**。

一键安装预编译二进制（`~/.local/bin/rexlens`）与 Rex Lua 插件（`~/.config/rex/plugins/rexlens.lua`）：

```sh
curl -fsSL https://raw.githubusercontent.com/iferrnil/rexlens/main/install.sh | sh
```

可选安装环境变量：`REXLENS_VERSION=v0.2.0`、`REXLENS_INSTALL_DIR=...`、`REXLENS_NO_REX_PLUGIN=1`。

也可以从源码构建或前往 [GitHub Releases](https://github.com/iferrnil/rexlens/releases) 下载压缩包：

```sh
git clone https://github.com/iferrnil/rexlens.git
cd rexlens
make install
```

## 使用方式

在 `~/.config/rex/init.lua` 中启用插件，并执行 `rex api call server.config_reload "{}"` 重载配置：

```lua
require("plugins.rexlens").setup({
  default_mode = "float",
  keymap = "cmd+shift+f",
})
```

在 Rex 会话中按 `Cmd+Shift+F` 即可在 `agy`、`Claude Code` 或 `Codex CLI` 旁打开审阅浮窗；也可在任意终端直接运行命令行入口：

```sh
rexlens                                         # 启动当前仓库交互式 Diff 阅读器
rexlens ui --scope branch --base main           # 对比当前分支与 main 的改动
rexlens ui --changes staged                     # 仅查看已暂存改动（HEAD vs Git index）
rexlens diff main..HEAD                         # 只读范围 Diff（同时支持 A...B）
gh pr diff 123 | rexlens                        # 通过标准输入管道阅读统一 Diff
rexlens review PLAN.md                          # 审阅单个文件（仓库外自动使用内存评论）
rexlens ui --stdout-comments                    # 正常退出（q）时导出未发送的人类评论为 Markdown
```

## 视图范围与暂存/未暂存过滤

按 `1`（`Changes`）、`2`（`Commits`）、`3`（`Branch`）、`4`（`Turns`）或直接点击顶栏标签即可实时切换审阅范围；在 `2:Commits` 与 `4:Turns` 中可用 `,` 与 `.` 切换历史提交或执行轮次。

在 `1:Changes` 中按 `S`（或点击顶栏 `• staged` / `• unstaged` 徽章，或启动时传 `--changes staged|unstaged`）可在「全部未提交改动（`HEAD -> WORKTREE`）」「仅已暂存改动（`HEAD -> INDEX`）」「仅未暂存与未跟踪改动（`INDEX -> WORKTREE`）」之间循环切换，整个过程完全只读，绝不改动 `.git/index`。在 `staged` 视图下按 `f` 展开全文件上下文会直接读取 Git index 中的暂存内容，且 `x` / `X` 丢弃改动会被安全禁用直至切回 `all`。

在 `3:Branch` 下按 `:` 选择 **Switch Branch Diff Base Ref**（或点击侧边栏 `⎇ ... ▾` 横幅）可随时切换对比基准；发出评论或选中代码时会自动附带当前分支、基准分支与 merge-base 哈希，帮助 Agent 准确修改工作区目标文件。

如需开启按 Agent 回合记录的 `4:Turns` 快照，可为仓库安装对应生命周期钩子：

```sh
rexlens install --agent agy --repo /path/to/repo    # 支持 agy | claude | codex | all
```

## 双向 Agent 行内批注

审阅者在代码行按 `c`、鼠标拖选或按 `v` 框选多行、或在评论面板 `m` 中按 `a` 添加全局评论时，会弹出多行浮窗输入框（`Tab` 循环切换 `issue` / `question` / `suggestion` / `nit`，`Shift+Enter` / `Alt+Enter` / `Ctrl+J` 换行）。框选后按 `v → s` 可将代码片段直投到源 Agent 窗格；在 `m` 评论面板按 `s` 可批量发送所有人类 `open` 评论并标记为 `[sent]` 去重。光标停留在 Diff 内联评论行时，按 `e` 可就地编辑，`t` 切换 `open`/`resolved`，`D` 二次确认删除。

编码 Agent 同样可以通过 `rexlens comment` 把设计说明或待人类拍板项直接钉在代码行上：

```sh
# Agent 在 internal/tui/actions.go 第 42-48 行添加非阻塞说明批注
rexlens comment add \
  --repo /path/to/repo \
  --path internal/tui/actions.go \
  --line 42 \
  --end-line 48 \
  --author agy \
  --kind note \
  --body "Kept legacy send fallback here for older Rex servers."

# 按作者或状态查询评论 JSON
rexlens comment list --repo /path/to/repo --status open --author agy
```

带路径与行号的 `add` 命令会自动读取源码片段并计算 `ContextHash`，后续文件改动时自动重定位或标记 `stale`。Agent 批注会在 Diff 与评论面板中显示 `[@author]` 与 `[note]` 徽标；而在默认执行 `m → s`、`m → y`、`--stdout-comments` 以及 `q` 退出确认时会自动跳过 Agent 批注，仅在面板中通过 `Space` 勾选或 `S` 单条发送时才会回传给 Agent。

## 审阅、搜索与常用快捷键

在侧边栏按 `j`/`k` 浏览文件，用 `}`/`{` 跳转变更块、用 `]`/`[` 切换文件，`Space` 标记已审 `✓`，`H` 隐藏已审文件，`O` 轮换排序方式（路径 / 启发式风险 `! C T G` / 改动量）。在 Diff 窗格按 `/` 可开启实时增量搜索（`n`/`N` 或 `↑`/`↓` 步进匹配，`Esc` 回到原位置），在侧边栏按 `/` 过滤文件树，`Ctrl+P` 打开 Quick Open，`Ctrl+G` 执行全仓检索，`Ctrl+O` 返回上一次跳转位置。

在界面内按 `?` 可查看完整快捷键说明，按 `:` 可打开命令面板。

| 快捷键 | 功能说明 |
| --- | --- |
| `1` `2` `3` (`4`) | 切换 `Changes` / `Commits` / `Branch` / `Turns`（`,` / `.` 切换历史项） |
| `S` | 循环切换 `1:Changes` 子过滤：`all` → `staged` → `unstaged` |
| `}` / `{` · `]` / `[` | 上一/下一变更块 · 上一/下一改动文件 |
| `s` · `f` · `w` | 切换分栏/统一视图 · 展开全文件上下文 · 软换行 |
| `Tab` · `a` · `B` | 切换面板焦点 · 全部文件/仅改动文件树 · 左右翻转侧边栏 |
| `Space` · `H` · `O` | 标记/取消已审 `✓` · 隐藏已审文件 · 排序（`path`/`risk`/`churn`） |
| `/` · `Ctrl+P` · `Ctrl+G` | 文件内增量搜索（侧边栏中为文件过滤）· Quick Open · 全仓搜索 |
| `v` · `c` · `m` | 行范围多选 · 添加行内评论 · 评论面板（`s` 发送人类 open 评论） |
| `y` · `Y` · `e` · `x`/`X` | 复制代码 · 复制 `path:line` · 编辑评论/`$EDITOR` · 确认丢弃变更块/整文件 |

## Rex 终端与 tmux 集成

<details>
<summary>完整 Rex Lua 配置项（<code>~/.config/rex/init.lua</code>）</summary>

```lua
require("plugins.rexlens").setup({
  bin = "rexlens",
  default_mode = "float",       -- "float" | "split"
  tree_side = "right",          -- "right" | "left"（界面内按 B 实时切换）
  tree_mode = "all",            -- "all"（界面内按 a 实时切换） | "changed"
  icons = nil,                  -- nil = config.json / $REXLENS_ICONS / "unicode"（"unicode" | "nerd" | "none"）
  diff_theme = nil,             -- nil = config.json / $REXLENS_DIFF_THEME / "github"（"github" | "catppuccin" | "tokyo" | "nord" | "minimal"）
  auto_bounds = true,
  float_width = 0.88,
  float_height = 0.88,
  split_width = 0.58,
  keymap = "cmd+shift+f",       -- 设为 false 可禁用默认快捷键
  dock_keymap = "cmd+shift+d",  -- 不重启直接切换 float <-> right split 停靠
  live_watch = true,
  watch_debounce_ms = 200,
  colors = {                    -- 十六进制色值，或设 "none" 使用透明背景
    add_line = "#12261e", add_word = "#1f5c41", add_gutter = "#18372a", add_sign = "#3fb950",
    del_line = "#2c161b", del_word = "#6e2736", del_gutter = "#3f1d25", del_sign = "#f85149",
    visual_bg = "#263554",
  },
  keybindings = {               -- 按动作覆盖快捷键（设为 false / {} 可禁用）
    quickOpen = { "ctrl+p" },
    revertFile = false,
  },
})
```

</details>

在 `tmux` 中可绑定一个浮窗快捷键并透传源窗格 ID：

```tmux
bind-key R display-popup -E -w 90% -h 90% -d "#{pane_current_path}" \
  "rexlens ui --source-tmux-pane #{pane_id}"
```

## 配置与状态目录

配置优先级为：**CLI 参数 → 环境变量 → 配置文件 → 默认值**。支持的环境变量包括 `REXLENS_DIFF_THEME`、`REXLENS_ICONS`、`REXLENS_SOURCE_SESSION`、`REXLENS_SOURCE_BLOCK`、`REXLENS_SOURCE_TMUX_PANE`、`XDG_CONFIG_HOME`、`VISUAL` 与 `EDITOR`。

<details>
<summary>独立配置文件示例（<code>~/.config/rexlens/config.json</code>）</summary>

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

安装文件位于 `~/.local/bin/rexlens`、`~/.config/rex/plugins/rexlens.lua` 及可选的 `~/.config/rexlens/config.json`。每个仓库的审阅状态保存在 `<git-dir>/rexlens/` 下（包含 `comments.json`、`reviewed.json`、`source-pane.json` 及可选的 `turns.json`），不会污染 Git 工作区状态。卸载时执行 `make uninstall`，按需删除仓库里的 `.git/rexlens`，并从 `~/.config/rex/init.lua` 移除 `require("plugins.rexlens")` 即可。

## 开发与测试

```sh
make fmt vet lint test build
go test -run='^$' -bench=. -benchmem -count=3 ./internal/snapshot ./internal/tui
go test -tags=stress -v -race -run TestStress ./internal/snapshot ./internal/tui
```

## 相关文档

- [README (English)](https://github.com/iferrnil/rexlens/blob/main/README.md) — 英文文档
- [架构说明](https://github.com/iferrnil/rexlens/blob/main/docs/architecture.md) — 包边界、安全与引擎契约、TUI 渲染及基准测试约定
- [Rex 集成契约](https://github.com/iferrnil/rexlens/blob/main/docs/rex-integration.md) — Rex Lua/CLI 协议、`REX_*` 环境变量、跨层去重与测试隔离
- [Rex Lua 插件](https://github.com/iferrnil/rexlens/blob/main/rex/rexlens.lua) — Rex 浮窗/分栏启动器与停靠动作实现

## 相关项目

- [Rex](https://www.superlogical.com/rex) — 支持原生浮窗/分栏 Block、`block.event` 与 OSC 恢复/状态协议的可编程终端
- [Bubble Tea](https://github.com/charmbracelet/bubbletea) & [Lip Gloss](https://github.com/charmbracelet/lipgloss) — 驱动透明终端画布的 Go TUI 框架与样式布局库
- [delta](https://github.com/dandavison/delta) — 支持语法高亮的 Git Diff 分页查看器
- [lazygit](https://github.com/jesseduffield/lazygit) — 全功能 Git 工作流 TUI（`rexlens` 则刻意收敛于 Diff 阅读与 AI Agent 审阅闭环）

## 许可证

详见 [LICENSE](https://github.com/iferrnil/rexlens/blob/main/LICENSE)。
