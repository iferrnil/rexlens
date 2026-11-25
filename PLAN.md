# rexeditor 总方案：在 Rex 终端中构建 IDE 级代码编辑器与 Agent 协作工作台

更新日期：2026-11-25。  
定位变更说明：原 `rexview` 方案聚焦于「只读 Diff 审查 + 轻度快改」（刻意不做整文件编辑与 LSP）。本次更新将项目正式定位于 **给 Rex 终端添加一个像 IDE 一样的编辑器（`rexeditor`）**，在保留原方案中高质量的 **Agent 轮次快照、文件制评论契约与 Rex 宿主适配经验** 的前提下，重构 UI 与编辑器底座选型，并将前期 Agent 适配聚焦于 **agy、Claude Code、Codex** 三家。

---

## 0. 核心结论与技术选型

**不要从零手写编辑器内核，也不要用 OpenTUI / Bubble Tea 硬拼整文件编辑器。**

经过对 2025–2026 年主流及前沿终端 IDE 方案的深度调研，确立以下技术路线：

- **主方案（Plan A）：`Fresh`（Rust 非模态终端 IDE）作为编辑器底座 + `rexeditor` 轻量协作引擎（CLI） + Fresh TypeScript 插件 + Rex Lua 宿主编排**
- **备选方案（Plan B）：`Neovim`（LazyVim / `snacks.nvim` / `claudecode.nvim` / `diffview.nvim`）+ 同套协作引擎与 Rex Lua 编排**（仅当 Phase 0 实测中 Fresh 的中文 IME 或插件 API 存在不可绕过的阻断项，或用户明确偏好 Vim 模态键位时启用）
- **前期 Agent 适配范围（聚焦三家）**：**`agy`（主力一等适配）+ `Claude Code` + `Codex`**，配合「断轮自愈」兜底；暂不为其他十余家 agent 投入适配工程。

---

## 1. 主流与前沿方案深度调研对比（2025–2026）

| 方案 | 代表项目 / 技术栈 | 形态与核心能力 | 优势 | 劣势 / 风险 | 结论 |
|---|---|---|---|---|---|
| **新一代非模态 Rust 终端 IDE（主选）** | **Fresh** (`sinelaw/fresh`, >9k★) | VS Code 风格非模态编辑、Piece Tree、目录树、原生多 LSP、多光标、内置 Review Diff、TS 插件（QuickJS/Deno 沙箱）、`fresh --cmd script` 外部脚本驱动 | 开箱即 IDE；单静态二进制（`brew install fresh-editor`）；内存 <40MB 秒开大文件；TS 插件与外部驱动极易接入 Agent 协作回路；无需造编辑器/LSP/树轮子 | 生态仍较年轻；底层 `ratatui`+`crossterm` 在 Ghostty/Rex 下的 macOS 中文 IME 与窄屏表现需真机实测 | **Plan A（首选）** |
| **传统终端 IDE 霸主（备选）** | **Neovim** + `claudecode.nvim` / `code-preview.nvim` / `review.nvim` | 模态编辑 + 完整 LSP / Tree-sitter / 插件生态 + `--server`/`--remote` RPC | 内核、CJK IME、大仓库、Diff 插件与 Claude Code WebSocket MCP 生态最成熟 | 模态（Vim）键位有门槛；配置体系重 | **Plan B（可靠兜底）** |
| **新一代模态 Rust 编辑器** | **Helix** + Steel (Scheme) 插件 | 选择优先模态编辑 + 零配置 LSP + 社区树插件（`grove.hx`/`forest.hx`） | 极速、零配置 LSP | 仍为模态；Steel 插件体系偏小众且尚在演进；缺少内置 AI Review Diff 与外部脚本接口 | 不选 |
| **一体化三栏 Rust 终端工作台** | **Croft** / **TermIDE** | 目录树 + 编辑器 + 内置 PTY 终端 | 单二进制开箱即三栏 | **在 Rex 里属反模式**：Rex 本身是 libghostty 原生多路复用器，嵌套内置终端会导致快捷键冲突和双重渲染；插件扩展弱于 Fresh | 不选 |
| **从零自研 TUI 编辑器（原 PLAN）** | Go 引擎 + **OpenTUI** / Bubble Tea | 自写目录树 + Diff + `Textarea` | 审查流程可 100% 定制 | OpenTUI `Textarea` 无查找替换/多光标/自动缩进/增量高亮/LSP；从零造 IDE 内核是无底洞 | **放弃作为编辑器路线** |
| **Patch 宿主 / Webview 伴侣面** | `rexmod`（Swift patch）/ `code-server` | 直接改 Rex 二进制或外挂 Web IDE | 原生感强或 Web UI 丰富 | `rexmod` 随 Rex 更新易失效；Rex 目前未开放通用 Webview block flavor | 暂不采用（持续观察 Rex 官方能力） |

---

## 2. 产品定位与四层架构

核心体验：**在 Rex 的一个工作区里，左边是真正的 VS Code 风格 IDE（可完整写代码、LSP 补全/跳转/诊断、目录树、全局搜索），右边是 Agent Pane（`agy` / `claude` / `codex`），两者通过文件契约与轻量 CLI 无缝联动——能看每轮改动、写行评论发回 Agent、单 hunk 回滚，也能随时直接手写代码。**

### 第一层：宿主编排层（Rex `init.lua` + Rex CLI）
不 patch Rex 二进制，完全基于 Rex 原生 Lua API（`rex.layout`、`rex.bind`、`rex.ui`、`rex do`）与 `OSC 7501` 协议构建：
- **一键 IDE 工作区布局**：通过 `rex.layout.horizontal` / `vertical` 编排「左 65% `fresh` IDE + 右 35% Agent Pane」，快捷键支持一键最大化编辑器、一键唤出/折叠 Agent Pane、双向聚焦切换。
- **原生 UI 逃生口**：高频快捷输入（如快速写单条评论或切工作区）可按需调用 `rex.ui.input` / `rex.ui.pick`（Rex 原生弹窗，天然免疫终端 IME 坑）。
- **状态感知**：利用 Rex 原生 `OSC 7501` 状态协议与 Agent Hook，在编辑器状态栏安静提示 Agent 当前状态（working / idle / 有新改动）。

### 第二层：编辑器底座（Fresh）
承担全部 IDE 核心职责，项目不重复造轮子：
- 整文件编辑（Piece Tree、多光标、查找替换、撤销/重做、鼠标滚动条）
- 目录树侧边栏 + 模糊文件跳转（`Ctrl+P`）+ 全局搜索
- 原生多 LSP 客户端（补全、跳转定义、Hover、实时诊断、Code Actions）
- 语法高亮与内联 Git Gutter / Live Diff

### 第三层：Fresh 插件层（TypeScript，`~/.config/fresh/plugins/rexeditor/`）
通过 Fresh 的 `getEditor()` API 与 **Virtual Buffer / Panel** 能力，将「Agent 代码审查与协作」无缝嵌入 IDE：
- **Agent 变更面板（Virtual Panel）**：展示 **Last Turn（上一轮 Agent 改动）/ Uncommitted / Branch** 三档变更清单与增删统计，点击直达对应文件与行号。
- **行级评论闭环**：在编辑器或 Diff 视图当前行/选区触发快捷键添加评论，自动抓取上下文代码片段与哈希写入 `.git/rexeditor/comments.json`；支持查看 `open / resolved / stale` 状态列表与一键跳转。
- **精细回滚**：支持「整轮回滚 / 整文件回滚 / 单 hunk 回滚」（调用引擎层生成反向补丁并原子应用，回滚前后落快照，不污染 Agent 轮次）。
- **外部驱动与惰性刷新**：Agent 轮次结束时，Hook 通过 `fresh --cmd script run -` 静默通知 Fresh 插件刷新变更计数与状态栏——**严格遵守失焦礼仪：不抢焦点、不强跳光标、不强制重排当前编辑中的 buffer**；仅在 buffer 干净时自动重载外部变更，buffer 脏时弹出冲突提示（对比/覆盖/放弃）。

### 第四层：协作引擎层（轻量 CLI：`rexeditor-core`，Go 单静态二进制）
采用 **Go** 实现（单静态二进制、零运行时依赖、被 Agent Hook 高频触发时毫秒级启动、原子写盘与 Git 进程控制稳定），职责极度聚焦：
1. **无感 Git 快照**：使用临时 `GIT_INDEX_FILE` 执行 `git write-tree`，把工作区写入 `.git/rexeditor/` 下的私有快照索引，**绝不触碰用户真实 Git 暂存区**。两棵树 diff 即精确的 `Last Turn`。
2. **文件制评论契约（`.git/rexeditor/comments.json`）**：
   - 字段：id、文件路径、侧（old/new）、行范围、**代码片段 + 上下文 sha256 哈希**、评论正文、状态（`open` / `resolved` / `stale`）、归属（human/agent）。
   - 锚点绝不只依赖行号；后续改动导致锚点失配时标为 `stale` 保留，不静默丢弃。
3. **写盘安全关口（针对回滚与批处理写入）**：
   - 仅引擎层负责反向补丁/回滚写盘：sha256 内容哈希校验 → 同目录临时文件 → fsync → 原子 rename → 保留原权限；上下文漂移导致单 hunk 补丁套不上时最多模糊匹配一次，失败则报错并保留原状。
4. **降级边界**：单文件 >2MB 或 >5 万行不做 Diff 渲染仅占位；单轮改动 >2 万文件仅报总数；所有快照与契约均落在 `.git/rexeditor/` 内，不污染 `git status`。

---

## 3. Agent 适配层（前期仅聚焦三家：agy、Claude Code、Codex）

### 统一 Hook 入口与工程纪律
引擎提供唯一入口：
`rexeditor hook --agent <agy|claude|codex> --event <turn-start|turn-end|after-edit>`

- **纪律**：永远 `exit 0`（不阻断 Agent 运行）、默认无多余 stdout、面向 Agent harness 的同步部分 <200ms（重活 detach 到后台打快照）。
- **上下文提醒注入**：在支持向 prompt 注入上下文的 `turn-start` 事件中，若 `.git/rexeditor/comments.json` 存在未处理（`open`）评论，自动注入一行轻量提醒，对冲模型忘记主动读文件的问题。
- **断轮自愈**：Hook 可能因手动中断、超时或 API 报错（如 Claude 的 `StopFailure`）漏触发。引擎按「事件不可靠」设计：`turn-end` 缺配对 `turn-start` 时用上一基线收轮；连续两次 `turn-start` 自动收拢上一轮。
- **统一指令通道**：三家均通过仓库内带围栏标记的 **`AGENTS.md`**（agy 兼容 `GEMINI.md`，Claude Code 兼容 `CLAUDE.md` / `AGENTS.md`）注入同一份约 15 行的评论处理规范：读取 `.git/rexeditor/comments.json` → 逐条修复 `open` 项 → 回写 `resolved`。

### 三家适配矩阵（前期全部范围）

| Agent | 优先级 | 轮次事件（始 → 终） | Hook 配置位置 | 关键适配细节与安装器注意项 |
|---|---|---|---|---|
| **agy (Antigravity)** | **P0（主力一等适配）** | `PreInvocation` → `Stop` | plugin hooks | 全链路端到端最先打通；所有 Rex 真机实测均以 `agy` 在隔壁 pane 运行为基准场景；指令片段写 `AGENTS.md` / `GEMINI.md`。 |
| **Claude Code** | **P1** | `UserPromptSubmit` → `Stop` | `.claude/settings.json` 或 `.claude/settings.local.json` | stdin 传入 JSON（含 `session_id`/`cwd`）；`UserPromptSubmit` 无 matcher、支持注入上下文；中断/报错触发 `StopFailure` 不触发 `Stop`，靠引擎自愈兜底。后续可选增强：按需评估 `claudecode.nvim` 同款 WebSocket MCP 协议做选区直传。 |
| **Codex CLI** | **P1** | `UserPromptSubmit` → `Stop` | `~/.codex/hooks.json` 或 `<repo>/.codex/hooks.json` | JSON 结构与 Claude 同构（顶层 `"hooks"` + `"matcher": ".*"`）。**安全门注意**：Codex 对本地 Hook 做内容哈希信任校验，首次写入或修改后会提示用户通过 `/hooks` 审核确认——安装器必须明确提示用户完成信任确认。 |

*(其余 Agent 如 OpenCode、Cursor CLI、Copilot CLI、Pi、Aider 等前期一律不做；通用契约已解耦，后续真有需要再按需增量补写配置器。)*

---

## 4. Rex 宿主约束与体验守则

1. **键位天花板**：`Cmd` 级和弦被 Rex/Ghostty 宿主消费，编辑器与插件核心快捷键必须仅靠 `Ctrl` / `Alt` / `Shift` + 普通键完整可用；Rex 层用 `Cmd` 组合控制分屏布局与面板呼出。
2. **窄分屏友好**：Rex 常见为 1/2 屏甚至 1/3 屏。Fresh 侧边栏需配置快捷开关与窄宽自动折叠，避免在 60–80 列宽下挤压代码区；Rex 服务端会话可能被不同尺寸客户端重连，缩放后视图需稳定不乱码。
3. **鼠标与原生选择**：
   - 点击未聚焦的 Rex pane 第一下可能仅用于聚焦，文件树/变更列表的点击打开操作必须幂等。
   - 保留 `Shift+拖拽` 作为 Ghostty/Rex 原生文本选择逃生口，绝不绑定 `Shift+点击` 功能。
4. **中文 IME（最高优先级实测项）**：
   - macOS 拼音/双拼在终端 TUI 中依赖硬件光标定位候选窗，且 Kitty 键盘协议与 `crossterm` 的组合存在吞字/双字或候选窗掉左下角的历史风险。
   - **硬性门槛**：Phase 0 必须在真 Rex 终端下用 macOS 拼音实测 Fresh，测不通则检查 Kitty 键盘协议配置或直接切换 Plan B（Neovim）。
5. **与 Agent 并排的刷新礼仪**：
   - 隔壁 Agent 改完文件时，用户可能正在专注读代码或写另一份文件。
   - 严禁自动抢焦点、严禁自动滚动或自动跳走当前编辑光标；只在状态栏/变更面板徽标安静提示「Agent 本轮修改了 N 个文件」。

---

## 5. 落地路线图

### Phase 0：真机可行性预检（Go / No-Go，约 0.5–1 天）
在真实 Rex 终端中执行，全部通过再写正式代码：
1. 安装 `brew install fresh-editor`，在 Rex 分屏（左 65% Fresh / 右 35% agy）实测日常编码手感、LSP（Go/TS/Python）、目录树与内置 Review Diff。
2. **IME 实测**：在 Fresh 编辑区与输入框用 macOS 拼音/双拼输入中文，验证候选窗位置、吞字/重字与退格行为。
3. **Rex 交互实测**：验证未聚焦点击、鼠标滚轮/滚动条、`Shift+拖拽` 原生复制、拖拽改变 pane 宽度（含 60 列窄屏）。
4. **插件与外部驱动验证**：跑通一个最小 Fresh TS 插件（注册命令 + 打开 Virtual Panel）+ 外部终端执行 `fresh --cmd script run -` 静默更新状态栏。
- *决策点*：若 Fresh 在 IME 或插件 API 上出现硬阻断，立即切至 **Plan B（Neovim 底座）**，Phase 1–4 的引擎、契约、Hook 与 Rex 编排保持不变。

### Phase 1：协作引擎 `rexeditor-core`（最小闭环）
1. 实现临时 `GIT_INDEX_FILE` 快照、`Last Turn / Uncommitted / Branch` diff JSON 输出。
2. 实现 `.git/rexeditor/comments.json` 读写与上下文哈希锚定校验（`open / resolved / stale`）。
3. 实现安全写盘关口与单 hunk / 整文件 / 整轮回滚。
4. 实现统一 `rexeditor hook` 入口（detach 后台快照 + 断轮自愈 + 幂等安装/卸载器）。

### Phase 2：Fresh 插件 + Rex 工作区编排
1. 编写 Fresh TypeScript 插件：Agent 变更面板、行评论添加与列表跳转、单 hunk 回滚触发、状态栏静默提醒。
2. 编写 Rex `init.lua` 模板与命令：一键拉起 IDE + Agent 双栏布局、快捷最大化/折叠 Agent pane、`rex.ui.input` 快捷评论入口。

### Phase 3：三家 Agent 端到端打通
1. **agy**（首要打通）：配置 plugin hook（`PreInvocation` / `Stop`）+ `AGENTS.md` 片段，在 Rex 里跑通「agy 改代码 → Fresh 静默提示 → 审 diff 写评论 → agy 自动读取修复并标 resolved」完整闭环。
2. **Claude Code**：补齐 `.claude/settings.json` 写入器（`UserPromptSubmit` / `Stop`）并实测中断自愈。
3. **Codex**：补齐 `.codex/hooks.json` 写入器（`UserPromptSubmit` / `Stop`），安装输出明确引导用户完成 `/hooks` 信任确认。

### Phase 4：打磨与按需增强
- Fresh 外部文件变更冲突提示打磨（区分干净自动重载 vs 脏 buffer 保护）。
- 退出守卫（存在未发给 Agent 的 `open` 评论时提醒）。
- 视日常体验决定是否接入 Claude Code IDE WebSocket MCP 协议（支持在编辑器选区直接 `@` 发送给 Agent）。

---

## 6. 风险与未定项

1. **Fresh + Ghostty/Rex 的 macOS 中文 IME 兼容性**（最高风险）：Phase 0 一票否决项，已备好 Plan B（Neovim）。
2. **Fresh 外部文件自动重载边界**：Agent 在后台高频改文件时，Fresh 打开的 buffer 与内置 Review Diff 面板的自动刷新行为需实测（社区已有相关跟踪 issue），必要时通过插件 + `fresh --cmd script` 显式触发安全重载。
3. **Codex Hook 信任确认门**：安装器不可静默假装已生效，必须明示用户执行一次 `/hooks` 审核。
4. **Fresh 插件 API 演进**：Fresh 迭代快，需锁定 `fresh-editor` 版本并在插件中封装薄适配层。
