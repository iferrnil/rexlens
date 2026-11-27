# AGENTS.md — rexeditor

Before any Go coding, review, debugging, troubleshooting, or setup task, load the `samber/cc-skills-golang@golang-how-to` skill first — it routes to whichever other Go skills the task needs.

`rexeditor` 是为 **Rex 终端** 构建的纯 Go 单静态二进制 Diff 展示与 AI Agent（`agy` / `claude` / `codex`）审查浮窗/侧边栏；**不做代码编辑器或 LSP 客户端**。

## 常用命令

```bash
make fmt      # gofmt -s -w .
make vet      # go vet ./...
make test     # go test -v -race ./...
make lint     # golangci-lint run ./...
make build    # 编译 bin/rexeditor
make install  # 安装到 ~/.local/bin/rexeditor 与 ~/.config/rex/plugins/rexeditor.lua
```

## 演进原则与红线

1. **非破坏性演进**：默认保持既有交互习惯、快捷键与配置向后兼容；若新设计确需破坏性变更，先说明影响并征得用户确认。
2. **原生能力优先**：优先复用 Bubble Tea v2、Lip Gloss v2、Rex 原生 API 与 Go 标准库能力，不手动重复造轮子。
3. **按需跟进上游**：无需每次任务盲查依赖版本；遇到限制/痛点或在维护节点发现 Rex / Bubble Tea 新版本可原生解决问题时，主动评估并提出升级建议。
4. **零侵入与安全写盘**：绝不修改用户真实 Git 暂存区（`.git/index`）；所有工作区与元数据写盘必经 `internal/fsatomic.WriteFile`。

## 按需参考文档

修改对应模块前再按需阅读：

- [docs/architecture.md](./docs/architecture.md) — 分层边界、引擎契约、TUI 性能与透明画布规范、测试约定
- [docs/rex-integration.md](./docs/rex-integration.md) — Rex Lua/CLI 契约、`REX_*` 环境变量、跨层查重、单测隔离与重载校验
