<div align="center">

# rexlens

**为 [Rex](https://www.superlogical.com/rex) 终端打造的纯 Go、零侵入 Diff 查看与 AI Coding Agent 审查浮窗/侧边栏**  
*原生适配 `agy`、`Claude Code`、`Codex CLI` 边写边审工作流，同时支持 `tmux` 与独立终端运行。*

[English](./README.md) · **简体中文**

[![Go Version](https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green?style=flat-square)](./LICENSE)
[![Platform](https://img.shields.io/badge/Platform-macOS%20%7C%20Linux-lightgrey?style=flat-square)](#安装与配置)
[![Zero CGO](https://img.shields.io/badge/Binary-Single%20Static%20%28CGO__ENABLED%3D0%29-blue?style=flat-square)](#开发与性能验证)

</div>

---

## 为什么做 rexlens？

在终端里和 AI Agent 结对写代码时，审查 Diff 不应该逼你切去浏览器、污染仓库，也不必启动重型编辑器。`rexlens` 是一个单静态二进制工具，只专注做好 **极速 Diff 阅读与结构化审查反馈**——不做代码编辑器、不引入 LSP、不魔改 Rex。

```mermaid
flowchart LR
    Agent["AI Agent 窗格\n(agy / claude / codex)"] -- "实时修改代码" --> FS["Git 工作区"]
    FS -- "~200ms fsnotify\n(失焦静默重绘)" --> RL["rexlens 浮窗 / 右侧分屏\n(半透明 TUI)"]
    RL -- "行级 / 多行评论\n(m → s, Bracketed Paste)" --> Agent
```

### 核心特性

- **3+1 审查作用域** — `1:Changes`（工作区主力台）、`2:Commits`（只读提交历史）、`3:Branch`（PR 终审，支持切换基准分支），以及按需安装 Hook 后出现的 `4:Turns`（按对话轮次快照）。
- **半透明浮动界面** — 基于 Bubble Tea v2 + Lip Gloss v2 透明画布（SGR 49）与居中半透叠加模态框（`:` 命令面板、`?` 帮助、`m` 评论列表、`Ctrl+G` 全仓搜索、Branch Base 选择器）。
- **~200ms 实时监听** — 自适应 `fsnotify` 监听（FD 预算控制 + single-flight 队列），AI 在旁窗改代码时失焦静默重绘并锚定当前阅读行，不抢焦点、不跳光标。
- **Agent 审查回填闭环** — 单行、多行（`v` / 鼠标拖选）与全局总评（`issue` / `question` / `suggestion` / `nit`），`[sent]` 防重复状态、空闲 shell 保护、自动 Bracketed Paste 回填到来源 Rex 或 `tmux` 窗格。
- **高信噪比审查效率** — `Space` 标已审 `✓` 并自动跳下一个未审文件（文件改后摘要自动失效）、`H` 隐藏已审、`O` 按风险标记（`! C T G`）或改动量排序、`/` 侧边栏持久过滤、`Ctrl+P` 单次快跳。
- **Diff / 管道 / 文档批注** — 支持 `rexlens diff A..B`、`git diff | rexlens`、`gh pr diff | rexlens`、`rexlens review PLAN.md` 及 `--stdout-comments` 阻塞导出门禁。
- **零侵入承诺** — 绝不修改真实 Git 暂存区（`.git/index`），绝不私自修改 `AGENTS.md` 或项目源码，全部元数据隔离在 `<git-dir>/rexlens/`。

---

## 目录

- [安装与配置](#安装与配置)
  - [1. Rex 终端（推荐）](#1-rex-终端推荐)
  - [2. tmux 浮窗接入](#2-tmux-浮窗接入)
  - [3. 独立终端配置 (`config.json`)](#3-独立终端配置-configjson)
- [CLI 命令速查](#cli-命令速查)
- [使用教程](#使用教程)
  - [1. AI Agent 边写边审与一键回填闭环](#1-ai-agent-边写边审与一键回填闭环)
  - [2. 大改动 PR / Branch 终审工作流](#2-大改动-pr--branch-终审工作流)
  - [3. 范围对比、管道 Diff 与导出门禁](#3-范围对比管道-diff-与导出门禁)
  - [4. Plan / Markdown 方案文档批注 (`rexlens review`)](#4-plan--markdown-方案文档批注-rexlens-review)
  - [5. 可选按轮次快照 Hook (`4:Turns`)](#5-可选按轮次快照-hook-4turns)
- [快捷键速查](#快捷键速查)
- [零侵入文件清单与卸载](#零侵入文件清单与卸载)
- [开发与性能验证](#开发与性能验证)
- [License](#license)

---

## 安装与配置

**前置依赖：** Go **1.26+**、Git。全仓文本搜索（`Ctrl+G`）优先使用 `rg`，未安装时自动回退到 `git grep`。

### 1. Rex 终端（推荐）

```bash
git clone https://github.com/iferrnil/rexlens.git
cd rexlens
make install
```

`make install` 会编译并安装到：
- `~/.local/bin/rexlens` *（请确保 `~/.local/bin` 在 `PATH` 中）*
- `~/.config/rex/plugins/rexlens.lua`

在 `~/.config/rex/init.lua` 中添加最小配置：

```lua
require("plugins.rexlens").setup({
  default_mode = "float", -- "float"（自适应居中浮窗）| "split"（右侧分屏）
  keymap = "cmd+shift+f", -- 唤起 / 最小化 / 恢复
})
```

执行 `rex api call server.config_reload "{}"` 或重启 Rex 生效，之后在任意 Git 仓库窗格按 **`Cmd+Shift+F`** 即可唤起。

<details>
<summary><strong>展开查看完整 Rex Lua 配置项</strong></summary>

```lua
require("plugins.rexlens").setup({
  default_mode = "float",       -- "float" | "split"
  tree_side = "right",          -- "right" | "left"（也可在 TUI 内按 B 实时翻转）
  tree_mode = "all",            -- "all"（全仓目录树，按 a 切仅变更）| "changed"
  icons = nil,                  -- "unicode" | "nerd" | "none"（nil 继承 config.json / $REXLENS_ICONS）
  diff_theme = "github",        -- "github" | "catppuccin" | "tokyo" | "nord" | "minimal"
  float_width = 0.88,
  float_height = 0.88,
  split_width = 0.58,           -- 右侧分屏宽度比例
  keymap = "cmd+shift+f",       -- 设为 false 可禁用默认热键
  dock_keymap = "cmd+shift+d",  -- 可选：浮窗 <-> 右侧分屏不断进程无缝切换
  live_watch = true,            -- 实时 ~200ms 监听（默认 true）
  watch_debounce_ms = 200,
  colors = {                    -- 可选：精细覆盖高亮色（支持 Hex 或 "none" 透明背景）
    add_line = "#12261e", add_word = "#1f5c41", add_gutter = "#18372a", add_sign = "#3fb950",
    del_line = "#2c161b", del_word = "#6e2736", del_gutter = "#3f1d25", del_sign = "#f85149",
    visual_bg = "#263554",
  },
  keybindings = {               -- 可选：按动作覆盖 TUI 快捷键（传 false / {} 禁用）
    quickOpen = { "ctrl+p" },
    repoSearch = { "ctrl+g" },
    revertHunk = false,
    revertFile = false,
  },
})
```

</details>

### 2. tmux 浮窗接入

在 `~/.tmux.conf` 中绑定浮窗热键并传入来源窗格 ID，即可支持 `m → s` 自动回填：

```tmux
bind-key R display-popup -E -w 90% -h 90% -d "#{pane_current_path}" \
  "rexlens ui --source-tmux-pane #{pane_id}"
```

### 3. 独立终端配置 (`config.json`)

在任意终端直接运行 `rexlens` 时，可通过 `~/.config/rexlens/config.json` 配置全局默认值（CLI 参数优先级更高）：

<details>
<summary><strong>展开查看 <code>~/.config/rexlens/config.json</code> 示例</strong></summary>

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

## CLI 命令速查

| 命令 | 说明 |
| --- | --- |
| `rexlens` / `rexlens ui` | 打开当前 Git 仓库的交互式 Diff 审查界面 |
| `rexlens diff <range>` | 只读查看任意 Git 范围 Diff（如 `main..HEAD`、`main...feature`） |
| `git diff \| rexlens` | 直接消费标准输入中的 Unified Diff（同样支持 `gh pr diff 123 \| rexlens`） |
| `rexlens review <file>` | 单文件审查与批注（如 `PLAN.md`、`AGENTS.md`）；非 Git 目录纯内存零写盘 |
| `rexlens ui --stdout-comments` | 正常退出（按 `q`）时导出 `[open]` 评论（支持 `--export-format markdown\|json`、`--export-file`） |
| `rexlens install --agent <name>` | 安装或卸载可选的 `4:Turns` 轮次快照 Hook（`agy`/`claude`/`codex`/`all`，支持 `--dry-run`） |

---

## 使用教程

### 1. AI Agent 边写边审与一键回填闭环

1. 在 Rex 的 AI Agent（`agy` / `claude` / `codex`）窗格工作时，按 **`Cmd+Shift+F`** 唤起 `rexlens`。
2. 切回 Agent 窗格让其继续改代码时，`rexlens` 会自动静默刷新并锚定当前代码行；再次按 **`Cmd+Shift+F`** 可最小化/恢复，或通过 **`dock_keymap`** / `rexlens_toggle_dock` 在浮窗与右侧分屏间无缝切换。
3. 审阅时发现问题：
   - 对单行直接按 **`c`**，或用 **`v` / 鼠标左键拖选** 框选多行后按 **`c`**，输入评论；按 **`Tab`** 切换意图标签（`issue` / `question` / `suggestion` / `nit`），`Enter` 保存。
   - 在选区模式下也可按 **`s`** 直接把带路径的代码块发给 Agent，或按 **`y` / 右键** 复制纯代码、**`Y`** 复制 `path:line`。
4. 全部批注写完后按 **`m`** 打开浮动评论总览：
   - 按 **`a`** 补充一条不绑定行号的全局总评；
   - 按 **`Space`** 多选勾选特定条，或直接按 **`s`** 把所有 `[open]` 评论打包 Markdown 回填到来源 Agent 输入框（发送后自动标为 `[sent]` 防止下次重复发；若仅发当前一条按 **`S`**）；
   - 内置空闲 shell 保护与忙态检测，防止误粘贴到普通 shell 提示符。

### 2. 大改动 PR / Branch 终审工作流

1. 按 **`3`**（或点击顶部 `3:Branch`）对比当前分支与基准分支（自动探测 `main`/`master`/上游分支；点击侧边栏 `⎇ <base>` 或通过 `:` → `Switch Branch Diff Base Ref` 随时切换对比 ref）。
2. 按 **`O`** 切换文件树排序为 **`risk`**（优先置顶高风险文件）或 **`churn`**（按改动量降序）：
   - `!` — 疑似硬编码密钥/凭证片段
   - `C` — 配置 / CI / 基础设施文件（`.github/workflows/*`、`.env*`、`Dockerfile`、`*.tf`）
   - `T` — 删除或跳过测试（`t.Skip`、`skip` 等）
   - `G` — 锁文件 / 自动生成产物（超 80 行或 5 Hunk 自动折叠，按 `Enter` 展开）
3. 看完一个文件按 **`Space`** 标记已审 **`✓`** 并自动跳到下一个未审文件；按 **`H`** 可隐藏已审文件。
4. 若只想聚焦某个目录/模块，按 **`Tab`** 切到侧边栏后按 **`/`** 输入关键词并回车——过滤会**持续保留**，方便用 **`]` / `Space`** 顺序审完该批次文件（按 **`Esc`** 恢复全列表）；若只需临时跳一个文件，随时随地按 **`Ctrl+P`** 即可。

### 3. 范围对比、管道 Diff 与导出门禁

```bash
# 查看任意两个提交 / 分支间的只读 Diff
rexlens diff main..HEAD
rexlens diff main...feature

# 直接接收 Git 或 GitHub CLI 管道（无需本地克隆）
git diff HEAD~3..HEAD | rexlens
gh pr diff 123 | rexlens

# 阻塞式审查门禁：按 q 退出时导出未解决 [open] 评论（Ctrl+C 强制退出不导出）
rexlens ui --stdout-comments --export-format markdown
rexlens diff main..HEAD --stdout-comments --export-format json --export-file review.json
```

### 4. Plan / Markdown 方案文档批注 (`rexlens review`)

```bash
rexlens review PLAN.md
```

适用于写代码前先逐段审阅设计文档、实现计划或 `AGENTS.md`：
- 支持 **`/`** 文内搜索、**`v` / `c`** 逐行/多行打批注、**`m → s`** 直接回填给同窗口里的 Agent；
- 在**非 Git 目录**下自动启用纯内存评论模式，绝不在目录中创建 `.git` 或临时文件。

### 5. 可选按轮次快照 Hook (`4:Turns`)

日常 Diff 审查与评论回填**无需任何项目 Hook**。仅当你希望自动记录 AI 每轮对话改了什么并启用 `4:Turns` 时安装：

```bash
# 先预览将被修改的本地配置路径（绝不修改 AGENTS.md）
rexlens install --agent agy --dry-run --repo /path/to/repo

# 按需为 agy / claude / codex / all 安装
rexlens install --agent agy --repo /path/to/repo

# 随时干净卸载
rexlens install --agent agy --uninstall --repo /path/to/repo
```

---

## 快捷键速查

### 主界面

| 按键 | 功能 |
| --- | --- |
| `:` / `?` / `q` | 命令面板（模糊搜索执行动作） / 滚动帮助 / 退出（有未发送评论时二次确认；`Ctrl+C` 强制退出） |
| `1` `2` `3` (`4`) / 点击顶部 | 切换 `Changes` / `Commits` / `Branch` / `Turns`（`,` / `.` 切上/下一条 Commit 或 Turn） |
| `j`/`k` · `↑`/`↓` · `d`/`u` · `g`/`G` | 行移动 / 半页滚动 / 置顶与置底（支持鼠标滚轮与点击） |
| `h`/`l` · `←`/`→` · `0` | 侧边栏折叠/展开或跳父目录；Diff 窗格左右横滚与归零（`0`） |
| `}` / `{` · `]` / `[` · `Ctrl+O` | 下/上一处改动块 · 下/上一个可见文件 · 返回跳转前位置 |
| `s` / `\|` · `f` · `w` | 切换 Split / Unified · 全文上下文 / 仅 Hunk · 软折行 |
| `Tab` · `a` · `b`/`Ctrl+B` · `B` | 切换焦点窗格 · 全仓树 / 仅变更 · 显隐侧边栏 · 左右翻转侧边栏 |
| `Space` · `H` · `O` | 标/取消已审 `✓` 并跳下一文件 · 隐藏/显示已审 · 排序（`path` / `risk` / `churn`） |
| `/` · `n`/`N` · `Ctrl+P` · `Ctrl+G` | 代码窗格文内搜索（侧边栏 `/` 持久过滤树） · 下/上一个匹配 · 快速跳文件 · 全仓搜索 |
| `v` / 拖选 · `c` · `t` · `D` | 多行选区（Split 下 `h`/`l` 切左右侧） · 添加评论（输入内 `Tab` 切类型） · 切状态 · 删除 |
| `m` · `y` / 右键 · `Y` | 打开浮动评论面板 · 复制纯代码（去行号与 `+/-`） · 复制 `path:line` |
| `x` / `X` · `e` · `r` | 二次确认回滚 Hunk / 整文件（历史与管道视图只读保护） · 编辑评论或打开 `$EDITOR` · 刷新 Diff |

### 评论面板（按 `m` 进入）

| 按键 | 功能 |
| --- | --- |
| `j`/`k` · `↑`/`↓` · `Enter` | 移动光标（自动带 3 行正文与代码预览） / 跨文件跳转到对应评论行 |
| `Space` · `s` · `S` | 多选勾选 · 发送已勾选（或全部 `[open]`）到来源窗格 · 仅发送当前这一条 |
| `f` / `Tab` · `K` · `t` | 切换 `open`/`all` 过滤 · 切换当前评论类型（`issue`/`question`/`suggestion`/`nit`） · 切换 `open`/`resolved` |
| `a` · `e` · `y` · `D` · `p` | 添加全局总评 · 编辑内容 · 复制 Markdown · 二次确认删除 · 二次确认清理 `sent`/`resolved`/`stale` |
| `Esc` / 点击模态框外 | 清空勾选或关闭面板 |

---

## 零侵入文件清单与卸载

`rexlens` 遵循 **零项目侵入、零系统侵入、写盘路径全部透明可卸载** 原则（无常驻守护进程、无 LaunchAgent）：

1. **本机安装产物**
   - `~/.local/bin/rexlens` — 单静态可执行文件
   - `~/.config/rex/plugins/rexlens.lua` — Rex Lua 插件脚本
   - `~/.config/rex/init.lua` — 用户手动加入的 `require("plugins.rexlens").setup(...)`
   - `~/.config/rexlens/config.json` — 可选全局用户配置
2. **仓库内状态文件** *（全部写于 `<git-dir>/rexlens/`，按需生成，天然被 Git 忽略）*
   - `<git-dir>/rexlens/comments.json` — 审查评论与 sha256 上下文锚点
   - `<git-dir>/rexlens/reviewed.json` — 各作用域已审文件摘要（文件变更自动失效）
   - `<git-dir>/rexlens/source-pane.json` — 最近唤起 `rexlens` 的 Rex 源面板 ID
   - `<git-dir>/rexlens/turns.json` — 仅在主动配置 Hook 后写入，最多保留 50 轮
3. **完全卸载**
   ```bash
   make uninstall
   rm -rf /path/to/repo/.git/rexlens
   ```
   然后移除 `~/.config/rex/init.lua` 中的 `require("plugins.rexlens")` 配置即可。

---

## 开发与性能验证

```bash
make fmt                              # gofmt -s -w .
make vet                              # go vet ./...
make test                             # go test -v -race ./...
make lint                             # golangci-lint run ./...
make build                            # 编译 bin/rexlens

# 微基准测试与重负载压测（3,000 文件仓库 / 10,000 行渲染 / Watcher 并发写入去抖）
go test -run='^$' -bench=. -benchmem -count=3 ./internal/snapshot ./internal/tui
go test -tags=stress -v -race -run TestStress ./internal/snapshot ./internal/tui
```

更多工程边界与契约说明请参阅：
- [docs/architecture.md](./docs/architecture.md) — 模块边界、Diff/评论契约与 TUI 性能红线
- [docs/rex-integration.md](./docs/rex-integration.md) — Rex CLI/Lua 契约与单测环境隔离

---

## License

[MIT](./LICENSE) © 2026 iferrnil
