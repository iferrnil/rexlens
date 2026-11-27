# Architecture & Engineering Guardrails

在修改模块边界、TUI 渲染/交互、引擎包（`internal/*`）或 CLI/Hook 时阅读本文档。

## 目录与分层边界

- `cmd/rexlens/`：极简 `main.go`（信号处理、调用 `run()` 与退出码）+ CLI 子命令路由；所有输出走注入的 `io.Writer`，禁止直接写 `os.Stdout`/`os.Stderr` 以便单测。
- `internal/tui/`：纯 Go TUI 展示层（Bubble Tea v2 + Lip Gloss v2 + Chroma）；按职责拆分为 `model.go`（核心状态与分发）、`loader.go`（异步命令与热重载）、`navigation.go`（树/视口导航与布局几何）、`overlays.go`（命令面板/帮助/评论/全仓搜索/Base 选择模态框）、`render.go`（行缓存与 Diff 渲染）、`sidebar.go`/`tree.go`、`reviewed.go`、`highlight.go`、`rexsend.go` 与 `keymap.go`。**不自造整文件编辑器或 LSP 客户端**（深度手改按 `e` 交接 `$EDITOR`）。
- `internal/` 其他包（零 TUI 依赖）：
  - `internal/snapshot`：`repo.go`（仓库上下文/指纹/分支基准）、`turns.go`（临时 `GIT_INDEX_FILE` + `git write-tree` 快照）、`snapshot.go`（结构化 Diff 与预览）、`parser.go`（流式 Unified Diff 与词级差异）、`risk.go`（风险分类）与 `revert.go`。**绝不触碰用户真实 `.git/index`**。降级边界：单文件 >2MB 或 >5 万行、二进制文件直接占位；超大变更集降级汇总。
  - `internal/comments`：`.git/rexlens/comments.json` 评论契约（含代码片段与上下文 sha256 锚点，严禁只靠行号；状态含 `open|sent|resolved|stale`，漂移时标 `stale` 不静默丢弃；非 Git 目录纯内存模式）。
  - `internal/fsatomic`：唯一写盘关口 `WriteFile` / `WriteJSON`（sha256 乐观锁 + 同目录临时文件 + `fsync` + 原子 `rename` + 保留原权限）。所有工作区修改与元数据落盘必须经过它。
  - `internal/hook`：适配 **`agy`（主力）、`claude`（Claude Code）、`codex`（Codex CLI）** 三家；必须永远 `exit 0`、无多余 stdout、同步路径 <200ms（重活后台化），并具备断轮自愈。
  - `internal/watch`：自适应 `fsnotify` 监听（FD 预算控制 + single-flight 重载队列）。
- `rex/rexlens.lua`：Rex 宿主编排插件（详见 [rex-integration.md](./rex-integration.md)）。

## TUI 性能与视觉红线

- **热路径零阻塞**：`Update()` / `View()` 严禁同步执行外部子进程、阻塞式磁盘或网络 I/O，必须走 `tea.Cmd` 异步执行并设超时。
- **透明画布（SGR 49）**：根画布禁止铺实心背景色，保留终端默认透明以透出 Rex 毛玻璃背景；仅在增删行、词级差异块和选中项处点缀低饱和背景。
- **失焦礼仪与零噪音**：失焦时不抢焦点、不跳光标；日常浏览态禁止向宿主持续发子进程或推送无关状态徽标，外部探测仅在明确动作（如 `s` 发送）时按需触发。

## 测试约定

- `*_test.go` 与源码同目录，优先 `t.Parallel()`、`t.TempDir()` 与表驱动测试。
- 微基准位于对应模块 `*_bench_test.go`（Go 1.24+ `b.Loop()`）；大仓库/渲染帧/Watcher 重负载压测使用 `//go:build stress` 标签隔离在 `stress_test.go`，不拖慢日常 `make test`。
- 涉及 Git 快照、Diff/词级解析、评论锚定、原子写盘的改动必须补齐单测。
- 通用 Go 编码规范与错误处理已由 `samber/cc-skills-golang@golang-how-to` 与 `.golangci.yml` 覆盖，不在此重复。
