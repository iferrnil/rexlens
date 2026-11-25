# AGENTS.md — rexeditor 开发规范

Before any Go coding, review, debugging, troubleshooting, or setup task, load the `samber/cc-skills-golang@golang-how-to` skill first — it routes to whichever other Go skills the task needs.

## 项目定位与架构边界

`rexeditor` 是为 **Rex 终端** 构建的 **纯 Go 单静态二进制 Diff 展示与 Agent 审查侧边栏**（详见 [PLAN.md](./PLAN.md)）。核心原则：**不做代码编辑器，专注把 Diff 展示与审查体验做到极致**。开发时必须严守以下边界：

1. **宿主编排层（`rex/init.lua`）**：纯 Rex Lua 配置（`rex.layout`、`rex.bind`、`rex.ui`），**禁止 patch Rex 二进制**。
2. **TUI 展示层（`internal/tui/`，纯 Go）**：基于 Bubble Tea + Lip Gloss + Chroma 实现自适应变更目录树、语法高亮与词级差异 Diff 展示、行评论与回滚交互；**不自造整文件编辑器或 LSP 客户端**（需要深度手改时按 `e` 交接 `$EDITOR`）；遵守 Rex 失焦礼仪（不抢焦点、不跳光标）。
3. **协作引擎层（`cmd/rexeditor/` + `internal/`，纯 Go 零 TUI 依赖）**：
   - `internal/snapshot`：临时 `GIT_INDEX_FILE` + `git write-tree` 快照、`last-turn|uncommitted|branch` 结构化 Diff 与词级差异计算（**绝不触碰用户真实 Git 暂存区**）。
   - `internal/comments`：`.git/rexeditor/comments.json` 文件制评论契约（必须带代码片段与上下文 sha256 哈希锚点，严禁只靠行号）。
   - `internal/fsatomic`：唯一写盘关口 `WriteFile`（sha256 乐观锁 + 同目录临时文件 + `fsync` + 原子 `rename` + 保留权限）。
   - `internal/hook`：前期仅适配 **`agy`（主力）、`claude`（Claude Code）、`codex`（Codex CLI）** 三家；Hook 必须永远 `exit 0`、无多余 stdout、同步路径 <200ms。

## 目录结构约定

- `cmd/rexeditor/`：极简 `main.go`（只处理信号、调用 `run()` 与退出码）+ CLI 子命令路由；所有输出走注入的 `io.Writer`，禁止直接写 `os.Stdout`/`os.Stderr` 以便单测。
- `internal/`：私有业务包，按职责拆分，包名全小写单数（引擎逻辑与 TUI 严格解耦）。
- `rex/`：Rex Lua 布局与快捷键编排模板。

## Go 编码与质量规范（对齐 `samber/cc-skills-golang`）

- **错误处理**：
  - 所有返回的 `error` 必须显式检查，严禁 `_` 吞掉错误。
  - 使用 `fmt.Errorf("context: %w", err)` 包装错误；错误信息全小写、无末尾标点。
  - 单次处理原则（Single Handling Rule）：错误要么返回、要么记录日志，**禁止既打日志又返回**。
  - 使用 `errors.Is` / `errors.As` 检查错误，禁止直接 `==` 或裸类型断言。
  - 预期错误绝不使用 `panic`。
- **代码风格**：
  - 优先 early return 降低嵌套，去掉冗余 `else`。
  - Slice 与 Map 显式初始化（`[]T{}`、`map[K]V{}`），避免 JSON 序列化为 `null` 或写 nil map panic。
  - 结构体字面量必须带字段名；函数参数超过 4 个时封装为 Request/Options 结构体；`context.Context` 永远作为第一参数。
  - 所有数据落盘或修改工作区文件必须经过 `internal/fsatomic.WriteFile`。
- **测试要求**：
  - `*_test.go` 与源码同目录，优先使用 `t.Parallel()`、`t.TempDir()` 与表驱动测试。
  - 涉及 Git 快照、Diff/词级差异解析、评论锚定、原子写盘的改动必须补齐单元测试。

## 常用验证命令

每次修改 Go 代码后，必须执行以下命令确保通过：

```bash
make fmt    # gofmt -s -w .
make vet    # go vet ./...
make test   # go test -v -race ./...
make build  # 编译 bin/rexeditor
make lint   # golangci-lint run ./...
```
