# AGENTS.md — rexlens

Before any Go coding, review, debugging, troubleshooting, or setup task, load the `samber/cc-skills-golang@golang-how-to` skill first — it routes to whichever other Go skills the task needs.

`rexlens` is a pure-Go, single static binary diff viewer and AI agent (`agy` / `claude` / `codex`) review popup/sidebar for the **Rex** terminal. **Scope boundary:** never build a full code editor or LSP client.

## Commands

```bash
make fmt      # gofmt -s -w .
make vet      # go vet ./...
make test     # go test -v -race ./...
make lint     # golangci-lint run ./...
make build    # build bin/rexlens
make install  # install ~/.local/bin/rexlens and ~/.config/rex/plugins/rexlens.lua
```

## Core Principles & Guardrails

1. **Non-breaking evolution:** Preserve existing UX habits, keybindings, and configuration compatibility by default. If a breaking change is genuinely required, explain the impact and get user confirmation first.
2. **Native capabilities first:** Prefer Bubble Tea v2, Lip Gloss v2, native Rex APIs, and the Go standard library over hand-rolled abstractions.
3. **Track upstream on demand:** Do not blindly audit dependency versions on every task. When hitting a limitation or maintenance milestone where a newer Rex or Bubble Tea release solves the problem natively, evaluate and propose an upgrade.
4. **Zero intrusion & atomic writes:** Never modify the user's real Git index (`.git/index`). All workspace and metadata disk writes must go through `internal/fsatomic.WriteFile`.

## Detailed Documentation (Read on Demand)

Load the relevant doc before modifying its area:

- [docs/architecture.md](./docs/architecture.md) — Package boundaries, engine contracts, TUI performance & translucent canvas rules, testing & benchmark conventions
- [docs/rex-integration.md](./docs/rex-integration.md) — Rex Lua/CLI contracts, `REX_*` env vars, cross-layer deduplication, test isolation, and config reload verification
