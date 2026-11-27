# rexeditor

**A pure-Go, zero-intrusion terminal Diff viewer & AI coding-agent review sidebar/popup for Rex (with `tmux` and standalone terminal support).**  
为 **Rex 终端** 构建的纯 Go 单静态二进制 Diff 展示与 AI Agent 代码审查浮窗/侧边栏（原生兼容 `agy`、`Claude Code`、`Codex CLI`，同时支持 `tmux` 与普通终端独立运行）。不做代码编辑器、不引入 LSP、不魔改 Rex。

- **3 Focused Scopes (+ Optional `4:Turns`)**: `1:Changes`（主力工作台）· `2:Commits`（只读历史）· `3:Branch`（PR 终审，对比 `main`/`master`）· 有回合快照时自动显示 `4:Turns`
- **Live ~200ms Watch**: Adaptive `fsnotify` watcher with FD budget limits, single-flight reload queue, and cursor-anchored unfocused live redraw (keeps your place even while working in the adjacent Agent pane)
- **Agent Review Loop**: Line/multi-line comments (`issue` / `question` / `suggestion` / `nit`) + general comments + `[sent]` anti-duplicate lifecycle + idle-shell guard + bracketed paste back into `agy` / `claude` / `codex` (`rex send` / `tmux paste-buffer`)
- **Plan / Doc Review**: `rexeditor review PLAN.md` works inside or outside Git repos (purely in-memory outside Git)
- **Zero-Intrusion Guarantee**: Never touches `.git/index`, never edits `AGENTS.md` or source files on its own

---

## 零侵入承诺与全量文件/配置清单

`rexeditor` 遵循 **零项目侵入、零系统侵入、写入路径全部透明可卸载** 原则：

### 1. 本机安装产物（无常驻后台进程、无 LaunchAgent、无全局环境变量污染）
| 路径 | 用途 | 清理方式 |
| --- | --- | --- |
| `~/.local/bin/rexeditor` | 单静态二进制程序 | `make uninstall` 或 `rm ~/.local/bin/rexeditor` |
| `~/.config/rex/plugins/rexeditor.lua` | Rex 快捷键与浮窗编排插件 | `make uninstall` 或 `rm ~/.config/rex/plugins/rexeditor.lua` |
| `~/.config/rex/init.lua` | 你手动引入的一行 `require("plugins.rexeditor").setup(...)` | 删除该行并重载 Rex |

### 2. 日常使用时保存的数据（全部位于目标仓库 `.git/` 内部，Git 自动忽略，不污染工作区）
| 路径 | 何时创建 | 用途 |
| --- | --- | --- |
| `<git-dir>/rexeditor/comments.json` | 仅在你按 `c` 添加评论时 | 保存你的审查评论（行号、代码片段、sha256 锚点、状态、意图标签） |
| `<git-dir>/rexeditor/source-pane.json` | 在 Rex 中唤起/切回浮窗时 | 记录最新来源面板 ID，确保 `m → s` 精准回填到当前 `agy` 面板 |
| `<git-dir>/rexeditor/turns.json` | 仅在显式配置并触发 `hook` 时 | 记录每轮快照的 Git tree hash（最多保留 50 轮） |
| `/tmp/rexeditor-*` | 拍快照或单块回滚瞬间 | 临时索引与补丁验证目录，用完立即删除 |

### 3. 明确**绝不触碰**的东西
- **绝不修改你的 Git 暂存区（`.git/index`）**；
- **绝不默认修改目标项目的 `AGENTS.md` 或任何源码文件**（源码只在你主动按 `x`/`X` 回滚或按 `e` 进 `$EDITOR` 保存时才会改动）；
- **绝不影响 `agy` 原生 `/diff`**。

### 4. 完整卸载
```bash
make uninstall
# 然后从 ~/.config/rex/init.lua 删除 require("plugins.rexeditor") 一行即可
# 如需同时清除某个仓库下的评论/快照元数据：
rm -rf /path/to/repo/.git/rexeditor
```

---

## 安装与配置

### Rex 终端（推荐）
```bash
make install
```

在 `~/.config/rex/init.lua` 中加入：

```lua
require("plugins.rexeditor").setup({
  default_mode = "float",   -- "float"（居中自适应浮窗）| "split"（右侧分屏）
  tree_side = "right",      -- "right" | "left"
  tree_mode = "all",        -- "all"（全仓目录树，可用 a 切仅变更）| "changed"（仅变更文件）
  diff_theme = "github",    -- Diff 配色预设："github" | "catppuccin" | "tokyo" | "nord" | "minimal"
  -- live_watch = true,     -- 实时文件监听（默认开启，支持失焦静默重绘且不跳光标）
  -- watch_debounce_ms = 200,
  -- colors = {             -- 可选：精细覆盖新增/删除段颜色（支持 Hex 或 "none" 透明）
  --   add_line = "#12261e", add_word = "#1f5c41", add_gutter = "#18372a", add_sign = "#3fb950",
  --   del_line = "#2c161b", del_word = "#6e2736", del_gutter = "#3f1d25", del_sign = "#f85149",
  -- },
  keymap = "cmd+shift+f",   -- 唤起 / 最小化 / 恢复
  -- dock_keymap = "cmd+shift+d", -- 可选：浮窗 <-> 右侧分屏不断进程无缝切换（或面板里调用 rexeditor_toggle_dock）
  -- keybindings = {        -- 可选：自定义 TUI 内部快捷键（传 false/{} 即禁用）
  --   quickOpen = { "ctrl+f" },
  --   repoSearch = { "ctrl+g" },
  --   toggleSplit = { "s" },
  --   revertHunk = false,
  --   revertFile = false,
  -- },
})
```

非 Rex 环境或独立 CLI 使用也可在 `~/.config/rexeditor/config.json` 配置全局配色（`diffTheme` 与 `colors`）、实时监听（`liveWatch`、`watchDebounceMs`）以及 TUI 快捷键映射（`keybindings`，同时保留 `ctrl+c`、`esc`、`enter` 与方向键作为安全兜底）；在 TUI 中也可随时按 `:` 执行 **`Cycle Diff Color Theme`** 实时切换预览预设。

### tmux 浮窗使用（非 Rex 环境）
```tmux
# 在 ~/.tmux.conf 绑定快捷键以 popup 唤起（m → s 自动回填到来源 tmux pane）：
bind-key R display-popup -E -w 90% -h 90% -d "#{pane_current_path}" \
  "rexeditor ui --source-tmux-pane #{pane_id}"
```

---

## 常用快捷键

- **`Cmd+Shift+F`**：在任意 Rex 面板唤起 / 最小化 / 恢复 `rexeditor`（分屏与浮窗状态均可原地收起与拉回，支持可选 `rexeditor_toggle_dock` / `dock_keymap` 不断进程切换布局；回填 Agent 面板时自动自适应终端粘贴模式并提示忙态）
- **`h/j/k/l`** 或方向键：移动、折叠/展开目录、左右滚动（`0` 重置横滚）；**`Enter`**：打开文件或展开自动折叠的大型锁文件 / 生成文件 Diff
- **`/`**：文内搜索（`n`/`N` 跳下/上一个匹配，非搜索态时跳改动段；在目录树面板按 `/` 筛选文件）；**`{` / `}`**：直接跳上/下一段改动（不受搜索词影响）；**`Ctrl+P`**：快速筛选文件树；**`Ctrl+G`**：全仓搜索；**`Ctrl+O`**：返回上一跳
- **`1` / `2` / `3`**（或顶部标签鼠标点击）：切换 `Changes` / `Commits`（只读历史） / `Branch`（PR 终审，仅展示分支变更文件）；启用 Hook 时自动显示 **`4:Turns`**；**`,` / `.`**：切换上/下一条 Commit 或 Turn
- **`a`**（`1:Changes` 页）：切换“全仓目录树 / 仅变更文件”；**`b` / `Ctrl+B`**：隐藏/展开目录树；**`B`**：左右切换目录树位置
- **`Space`**：标记/取消当前文件已审 **`✓`** 并自动跳到下一个待审文件（文件被重新编辑后自动失效）
- **鼠标左键拖选 / `v`**：多行选中源码，配 **`s`** 直接发送到 `agy` 输入框、**`c`** 打多行评论、**`y` / 右键** 直接复制纯净源码（自动剥离行号与 `+/-`）、**`Y`** 复制 `path:line`（超长代码片段自动截断）
- **`m`**：打开全局评论总览与跳转面板（面板内 **`Space`** 多选勾选、**`s`** 发送已勾选或全部 `[open]` 评论到来源 Rex/`tmux` 输入框、**`S`** 仅发送当前光标这一条，发送后标为 `[sent]` 防重复、**`a`** 添加全局总评、**`e`** 修改评论、**`y`** 复制 Markdown、**`Enter`** 跨文件跳转、**`t`** 切换 `open`/`resolved` 或重开 `[sent]`、**`D`** 删除、**`p`** 清理 `sent`/`resolved`/`stale`）
- **`x` / `X`**：原子回滚当前 Hunk / 二次确认回滚整文件（历史 Commit / Branch / 单文件视图自动只读保护）；**`e`**：在评论行原地编辑评论，在代码行用 `$EDITOR` 打开编辑
- **`:`**：命令面板（模糊搜索执行任意操作）
- **`?`**：可滚动快捷键帮助；**`q`**：退出

---

## 单文件 / Plan 方案批注模式（`rexeditor review`）

```bash
rexeditor review PLAN.md
```

在不依赖 Git Diff 的情况下直接审阅任意文件或 Agent 生成的方案文档：
- 支持用 **`/`** 文内搜索、**`v/c`** 逐行/多行打批注（`Tab` 切 `issue`/`question`/`suggestion`/`nit`）、**`m → s`** 一键导出发回 Agent（支持同窗口对端 Rex 面板自动探测）；
- 在非 Git 目录中自动采用**纯内存评论模式**，不在磁盘新建 `.git` 或任何配置文件。

---

## 可选：为 `4:Turns` 接入回合快照 Hook（默认无需安装）

日常使用 **`c` 写评论 + `m → s` 一键回填给 `agy` / `claude` / `codex`** 完全不需要安装任何项目 Hook。

仅当你希望在某个仓库启用按轮次自动记录 `Per Turn` 快照时，可先用 `--dry-run` 预览将写入的文件路径，确认后再执行（不会修改 `AGENTS.md`）：

```bash
rexeditor install --agent agy --dry-run --repo /path/to/repo
rexeditor install --agent agy --repo /path/to/repo
```
