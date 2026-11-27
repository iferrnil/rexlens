# Rex Host Integration Contract

在修改 `rex/rexeditor.lua`、`internal/tui/rexsend.go` 或涉及 Rex 宿主交互时阅读本文档。

## 宿主边界

- 宿主编排全部写在 `rex/rexeditor.lua`（纯 Rex Lua 配置），**禁止 patch Rex 二进制**。
- TUI 内部键位不抢占 `Cmd` 组合键（留给 Rex 宿主编排）。

## Rex 运行时与 API 避坑

- **环境变量与可执行文件解析**：Rex 向面板注入 `REX_BLOCK`、`REX_SERVER`、`REX_BIN_DIR`（不一定存在 `REX_SESSION`）。判断宿主环境与解析 `rex` 二进制须兼容 `REX_BLOCK` 与 `$REX_BIN_DIR/rex`，会话 ID 缺失时通过 `rex whoami --json` 回退解析。
- **单测环境隔离**：在 Rex 终端内运行 `go test` 时会继承宿主 `REX_*` 环境变量；涉及 Rex 探测的单测**必须**使用 `t.Setenv` 显式清空或设定 `REX_BLOCK` / `REX_SESSION` / `REX_BIN_DIR`，防止环境污染。
- **CLI vs Lua 方法名差异**：
  - 命令行 `rex block call` 使用**短方法名**（如 `process`、`modes`、`program_status`）。
  - Lua 插件 `rex.call` 使用完整命名空间（如 `com.superlogical.terminal.*`）。
- **焦点与跨层查重模型**：
  - 当前焦点块位于窗口级 `window.focused_block_id`（而非 `layer` 上）。
  - 分屏模式下被最小化的面板会被 Rex 移至 `floating` 层（`state == "minimized"`），因此复用查找必须跨所有层（`tiled` + `floating`）扫描，避免重复创建面板。
- **发送前按需探测**：向对端 Agent 面板发送评论前，通过并发短超时探测 `process`（空闲 shell 保护）、`modes`（DEC 2004 自适应 Bracketed Paste）与 `program_status`（Agent 忙态温和提示）。

## 本地部署与生效校验

- `make install`：同步编译产物到 `~/.local/bin/rexeditor` 并复制 `rex/rexeditor.lua` 到 `~/.config/rex/plugins/rexeditor.lua`。
- 修改 `rex/rexeditor.lua` 并 `make install` 后，可执行 `rex api call server.config_reload "{}"` 验证配置重载无诊断报错（`diagnostics: []`）。
