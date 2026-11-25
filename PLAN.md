# rexeditor 总方案：Rex 终端的极致 Diff 展示与 Agent 审查侧边栏

更新日期：2026-11-25。  
核心定位：**不做代码编辑器，专注把 Diff 的展示与审查体验做到比 `agy /diff` 更好。**  
它作为单个纯 Go 静态二进制跑在 Rex 的侧边分屏里，紧邻 `agy` / `Claude Code` / `Codex`，提供常驻静默刷新、三档范围对比（`Last Turn` / `Uncommitted` / `Branch`）、语法高亮与词级行内差异、紧凑变更目录树、行级评论闭环与单 hunk 安全回滚；真需要手改代码时按 `e` 交接外部 `$EDITOR`。

---

## 0. 核心技术选型（纯 Go 单静态二进制）

- **唯一实现语言**：**Go**（零外部运行时，单二进制 ~10MB，<10ms 弹窗冷启动，直接遵循 `samber/cc-skills-golang` 规范）。
- **TUI 展示层**：**Bubble Tea v2（`Ultraviolet` 细胞级增量渲染引擎）+ Lip Gloss v2 + Chroma**（纯 Go 200+ 语言语法高亮，零 WASM 依赖）。
- **Rex 半透明弹窗适配**：根画布**严禁填充实心背景色（保持终端默认透明 SGR 49）**，100% 透出 Rex 面板与 `rex.session.new_layer` 浮动弹窗的原生半透明毛玻璃效果；通过 OSC 11 感知深浅背景自适应低饱和配色，仅在增删行、词级差异块和选中项处点缀柔和背景。
- **宿主编排层**：**Rex `init.lua`**（支持 `rex.session.new_layer` 居中毛玻璃弹窗 与 `rex.layout` 侧边常驻分屏双模式，不 patch Rex 二进制）。
- **前期 Agent 适配范围**：仅聚焦 **`agy`（主力一等适配）+ `Claude Code` + `Codex`** 三家，附带断轮自愈兜底。

---

## 1. 相比 `agy /diff` 的核心增量价值

| 痛点 | `rexeditor` 解法 |
|---|---|
| 每次都要手动敲 `/diff`，看完就退出 | Rex 侧边分屏常驻；Agent 改完自动静默更新徽标（失焦时不抢焦点、不跳光标） |
| 只能看当前未提交全量，分不清上一轮改了啥 | 临时 `GIT_INDEX_FILE` + `git write-tree` 快照（不碰用户真实暂存区），一键切 `Last Turn / Uncommitted / Branch` |
| 窄屏 Diff 难读、缺少文件树与词级高亮 | 左侧自适应变更文件树（窄屏自动折叠为单行摘要）+ 右侧语法高亮 + 词级行内差异 + 窄屏 `unified` / 宽屏 `split` |
| 看完想提意见还得手动描述文件名和行号 | 选中行直接写评论 → 写入 `.git/rexeditor/comments.json`（带上下文 sha256 哈希防漂移）→ 下一轮自动喂回 Agent |
| Agent 改歪了某一段，整文件回滚太粗暴 | 支持整轮 / 整文件 / **单 hunk** 反向补丁回滚（经 `fsatomic.WriteFile` 原子写盘，回滚前后落快照） |

---

## 2. 两层精简架构

### 一、引擎层（`internal/`，纯 Go 零 TUI 依赖）
1. **`internal/snapshot`（快照与 Diff 解析）**
   - 临时 `GIT_INDEX_FILE` + `git write-tree` 落私有快照树到 `.git/rexeditor/`，绝不修改用户真实 Git 暂存区。
   - 支持 `Last Turn`（两棵快照树 diff）、`Uncommitted`（工作区 vs `HEAD`）、`Branch`（`merge-base` vs 工作区）三档。
   - 解析 unified diff 为结构化模型（文件列表 + kind + oldPath + 增删计数 + hunk 列表 + 词级行内 diff 片段）。
   - 降级边界：单文件 >2MB 或 >5 万行、二进制文件直接占位；单轮 >2 万文件仅报总数。
2. **`internal/comments`（文件制评论契约）**
   - 持久化至 `.git/rexeditor/comments.json`；每条评论含 `id`、`path`、`side(old|new)`、`startLine/endLine`、`snippet`、`contextHash(sha256)`、`body`、`status(open|resolved|stale)`。
   - 锚点漂移时标 `stale` 保留，不静默丢弃。
3. **`internal/fsatomic`（唯一原子写盘关口）**
   - 所有引擎落盘（评论保存、单 hunk/文件回滚）必经 `WriteFile`：sha256 乐观锁校验 → 同目录临时文件 → `fsync` → 原子 `rename` → 保留原权限。
4. **`internal/hook`（三家 Agent 统一 Hook 与自愈）**
   - 统一命令：`rexeditor hook --agent <agy|claude|codex> --event <turn-start|turn-end|after-edit>`。
   - 纪律：永远 `exit 0`、无多余 stdout、同步路径 <200ms（重活 detach 到后台打快照）。
   - 断轮自愈：`turn-end` 缺配对 `turn-start` 用上一基线收轮；连续 `turn-start` 自动收拢上一轮。
   - 上下文提醒注入：`turn-start` 检测到 `open` 评论时注入轻量提醒，配合仓库内 `AGENTS.md` 片段形成闭环。

### 二、TUI 展示层（`internal/tui` + `cmd/rexeditor`）
- **布局自适应（Rex 窄宽优先）**：
  - `≥100 列`：左变更树（28–34 列）+ 右 Diff（支持 `split` / `unified` 切换）
  - `60–99 列`：左紧凑文件列表（22–26 列）+ 右 `unified` Diff
  - `<60 列`：隐藏侧边树，顶部单行文件切换摘要 + 全宽 `unified` Diff
- **Diff 渲染品质**：
  - Chroma 语法高亮 + 柔和红绿行背景 + 词级变更区间强调色；
  - 清晰的 hunk 分隔头（带函数上下文 `@@ ... @@ func Foo()`）、双栏行号（旧行号 | 新行号）、评论角标与展开行内批注框。
- **核心交互（纯键盘为主 + 幂等鼠标）**：
  - 导航：`j/k` 上下滚、`n/N` 跳上/下一个 hunk、`[` / `]` 切文件、`Tab` 切焦（树 ↔ Diff）、`s` 切 `unified/split`、`1/2/3` 切 `Last Turn/Uncommitted/Branch`、`/` 过滤文件、`?` 帮助。
  - 审查动作：`c` 当前行/选区写评论、`r` 回滚当前 hunk、`R` 回滚当前文件、`e` 挂起 TUI 交接 `$EDITOR`、`q` 退出（有未发送 `open` 评论时拦截确认）。
- **Rex 宿主守则**：
  - 键位不依赖 `Cmd`（留给 Rex 宿主分屏）；保留 `Shift+拖拽` 原生选择；
  - 失焦时惰性刷新（仅顶部安静提示「Agent 更新了 N 个文件」，不抢焦点、不跳滚动位置）。

---

## 3. Agent 适配矩阵（前期仅三家）

| Agent | 优先级 | 轮次事件（始 → 终） | Hook 配置位置 | 适配要点 |
|---|---|---|---|---|
| **agy (Antigravity)** | **P0（主力）** | `PreInvocation` → `Stop` | plugin hooks | 第一批端到端打通；Rex 真机实测基准场景；指令片段写 `AGENTS.md` / `GEMINI.md`。 |
| **Claude Code** | **P1** | `UserPromptSubmit` → `Stop` | `.claude/settings.json` 或 `.claude/settings.local.json` | stdin JSON；`StopFailure` 靠断轮自愈兜底；支持 `AGENTS.md` / `CLAUDE.md`。 |
| **Codex CLI** | **P1** | `UserPromptSubmit` → `Stop` | `~/.codex/hooks.json` 或 `<repo>/.codex/hooks.json` | 与 Claude 同构；**安装器必须提示用户在 Codex 内通过 `/hooks` 完成信任确认**。 |

---

## 4. 落地路线图

- **Phase 1：Git 快照与结构化 Diff 引擎**
  - 完成临时 `GIT_INDEX_FILE` 快照、`Last Turn / Uncommitted / Branch` 真实 Diff 计算、Hunk 解析、词级行内差异（word-level diff）与完整单测。
- **Phase 2：Bubble Tea TUI 极致 Diff 展示闭环**
  - 接入 Bubble Tea + Lip Gloss + Chroma，实现窄屏自适应布局、变更目录树、语法高亮 + 词级高亮 Diff、hunk 跳转、`unified/split` 切换与 Rex 真机验证。
- **Phase 3：评论闭环、单 Hunk 回滚与三家 Agent Hook**
  - 打通 TUI 内行评论写入 `.git/rexeditor/comments.json`、单 hunk/整文件回滚、`$EDITOR` 交接；
  - 优先端到端打通 **agy**，再补齐 **Claude Code** 与 **Codex** 的 Hook 安装器。
- **Phase 4：Rex 编排与体验打磨**
  - 完善 [rex/init.lua](file:///Users/lang/workspace/rexeditor/rex/init.lua) 一键侧边呼出/折叠、失焦静默刷新与未处理评论退出守卫。
