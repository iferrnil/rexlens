# rexeditor

**A pure-Go, zero-intrusion terminal Diff viewer & AI coding-agent review sidebar/popup for Rex (with `tmux` and standalone terminal support).**  
为 **Rex 终端** 构建的纯 Go 单静态二进制 Diff 展示与 AI Agent 代码审查浮窗/侧边栏（原生兼容 `agy`、`Claude Code`、`Codex CLI`，同时支持 `tmux` 与普通终端独立运行）。不做代码编辑器、不引入 LSP、不魔改 Rex。

- **4 Review Scopes**: `1:All Changes` · `2:Per Turn` · `3:Commit Tree` · `4:Branch` (vs `main`/`master`)
- **Agent Review Loop**: Line/multi-line comments (`issue` / `question` / `suggestion` / `nit`) + general comments + `full`/`compact` token-saving export + one-key bracketed paste back into `agy` / `claude` / `codex` (`rex send` / `tmux paste-buffer`)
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
| `<git-dir>/rexeditor/turns.json`、`last-event` | 仅在显式配置并触发 `hook` 时 | 记录每轮快照的 Git tree hash（最多保留 50 轮） |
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
  default_mode = "float", -- "float"（居中自适应浮窗）| "split"（右侧分屏）
  tree_side = "right",    -- "right" | "left"
  tree_mode = "all",      -- "all"（全仓目录树）| "changed"（仅变更文件）
  keymap = "cmd+shift+f", -- 唤起 / 最小化 / 恢复
})
```

### tmux 浮窗使用（非 Rex 环境）
```tmux
# 在 ~/.tmux.conf 绑定快捷键以 popup 唤起（m → s 自动回填到来源 tmux pane）：
bind-key R display-popup -E -w 90% -h 90% -d "#{pane_current_path}" \
  "rexeditor ui --source-tmux-pane #{pane_id}"
```

---

## 常用快捷键

- **`Cmd+Shift+F`**：在任意 Rex 面板唤起 / 最小化 / 恢复 `rexeditor` 浮窗
- **`h/j/k/l`** 或方向键：移动、折叠/展开目录、左右滚动（`0` 重置横滚）
- **`/` 或 `Ctrl+F`**：文内搜索（`n`/`N` 跳下/上一个匹配或 Hunk）；**`Ctrl+P`**：筛选文件树；**`Ctrl+G`**：全仓搜索；**`o`**：当前文件大纲（支持 Go/JS/TS/Py/Rust/Markdown 标题）；**`Ctrl+O`**：返回上一跳
- **`1` / `2` / `3` / `4`**：切换 `All Changes` / `Per Turn` / `Commit Tree` / `Branch`（对比主干分支终审）；**`,` / `.`**：切换上/下一轮或提交
- **`Space` / `R`**：标记/取消当前文件已审 **`✓`** 并自动跳到下一个待审文件（文件被重新编辑后自动失效）
- **`v` / `c` / `Ctrl+Y`**：多行选区 / 添加行内评论（评论框内按 `Tab` 切换 `issue` / `question` / `suggestion` / `nit` 意图标签）/ 复制选区纯代码（不含行号与 `+/-`）
- **`m`**：打开全局评论总览与跳转面板（面板内 **`s`** 一键回填到来源 Rex/`tmux` 输入框、**`a`** 添加全局总评、**`v`** 切换完整/精简导出省 Token、**`e`** 修改评论、**`y`** 复制 Markdown、**`Enter`** 跨文件跳转、**`t`** 标已解决、**`D`** 删除、**`x`** 清理已完成）
- **`x` / `X`**：原子回滚当前 Hunk / 二次确认回滚整文件（历史 Commit / Branch / 单文件视图自动只读保护）；**`e`**：在评论行原地编辑评论，在代码行用 `$EDITOR` 打开编辑
- **`:` 或 `Ctrl+K`**：命令面板（模糊搜索执行任意操作）
- **`?`**：可滚动快捷键帮助；**`q`**：退出

---

## 单文件 / Plan 方案批注模式（`rexeditor review`）

```bash
rexeditor review PLAN.md
```

在不依赖 Git Diff 的情况下直接审阅任意文件或 Agent 生成的方案文档：
- 支持用 `o` 浏览 Markdown 标题大纲（`#`–`####`）、`v/c` 逐行/多行打批注（`Tab` 切 `issue`/`question`/`suggestion`/`nit`）、`m → s` / `Y` 一键导出发回 Agent；
- 在非 Git 目录中自动采用**纯内存评论模式**，不在磁盘新建 `.git` 或任何配置文件。

---

## 可选：为 `2:Per Turn` 接入回合快照 Hook（默认无需安装）

日常使用 **`c` 写评论 + `m → s` 一键回填给 `agy` / `claude` / `codex`** 完全不需要安装任何项目 Hook。

仅当你希望在某个仓库启用按轮次自动记录 `Per Turn` 快照时，可先用 `--dry-run` 预览将写入的文件路径，确认后再执行（不会修改 `AGENTS.md`）：

```bash
rexeditor install --agent agy --dry-run --repo /path/to/repo
rexeditor install --agent agy --repo /path/to/repo
```
