# Architecture & Engineering Guardrails

Read this document before modifying package boundaries, TUI rendering/interaction, engine packages (`internal/*`), CLI routing, or agent hooks.

## Package Layout & Boundaries

| Path | Responsibility & Contracts |
| --- | --- |
| `cmd/rexlens/` | Minimal `main.go` (signal handling, `run()`, exit codes) and CLI subcommand routing (`cli.go`). Write all output through injected `io.Writer`s — never write directly to `os.Stdout`/`os.Stderr` so CLI paths remain unit-testable. |
| `internal/tui/` | Pure-Go TUI layer (Bubble Tea v2 + Lip Gloss v2 + Chroma), split by concern: `model.go` (core state & dispatch), `actions.go` (review actions, revert, `$EDITOR` handoff), `loader.go` (async `tea.Cmd`s & live reload), `navigation.go` (tree/viewport navigation & layout geometry), `overlays.go` (floating modals: Command Palette, Help, Comments, Repo Search, Branch Base Picker, Comment Composer), `render.go` (viewport row cache & diff rendering), `sidebar.go`/`tree.go`, `browse.go`/`fullfile.go`, `reviewed.go`, `highlight.go`, `clipboard.go` (OSC 52 + native fallback), `sanitize.go`, `rexsend.go`, `input.go`, `theme.go`, and `keymap.go`. **Never build an inline full-file editor or LSP client** (delegate deep edits to `$EDITOR` via `e`). |
| `internal/snapshot/` | Zero-TUI-dependency Git & diff engine: `repo.go` (repo context, fingerprint including `.git/index`, branch base), `turns.go` (temporary `GIT_INDEX_FILE` + `git write-tree` snapshots), `snapshot.go` (structured diff, read-only `all`/`staged`/`unstaged` sub-filters, worktree/commit/index previews), `parser.go` (streaming unified diff & word-level diff), `pathguard.go` (repo path & ref guards), `risk.go` (heuristic risk classification), and `revert.go`. **Never touch the user's real `.git/index`.** When seeding a temporary index from `.git/index` in `captureTree`, preserve the original `ModTime` via `os.Chtimes` so Git's racy-git check still re-hashes same-second edits. Degradation limits: placeholder for binary files or files >2 MB / >50k lines; summary fallback for oversized changesets. |
| `internal/comments/` | `<git-dir>/rexlens/comments.json` review store. Comments must anchor on code snippets + sha256 context hashes (never line numbers alone). Supports bidirectional authors (`human` vs agent authors such as `agy`/`claude`/`codex` via `rexlens comment add\|list`) and kinds (`issue \| question \| suggestion \| nit \| note`), with default batch sends/exports/quit-confirm scoped to open human comments. Statuses: `open \| sent \| resolved \| stale`; mark drifted comments `stale` instead of silently dropping them. Use pure in-memory storage outside Git repos. |
| `internal/fsatomic/` | Sole disk-write & locking gateway: `WriteFile` / `WriteJSON` (sha256 optimistic concurrency check + same-directory temp file + `fsync` + atomic `rename` + permission preservation), `WithLock` / `WithLockContext` (in-process mutex + Unix `flock`), and `ReadRootFileLimited` (bounded regular-file reads via `*os.Root`). Every workspace or metadata write must pass through this package. |
| `internal/hook/` | Turn-snapshot hook adapters for **`agy` (primary)**, **`claude` (Claude Code)**, and **`codex` (Codex CLI)**. Must always exit `0`, emit no extraneous stdout (only `{}` for `agy`), keep synchronous paths fast (bounded 3s hook timeout, clean-worktree `HEAD` fast path, and reusing an open `agy` turn across mid-turn `PreInvocation` calls), and self-heal interrupted turns. |
| `internal/watch/` | Adaptive `fsnotify` watcher with FD-budget control and a single-flight reload queue. |
| `rex/rexlens.lua` | Pure Rex Lua host orchestration plugin (see [rex-integration.md](./rex-integration.md)). |

## Security & Path Safety Guardrails

- **Repo containment:** Validate relative paths through `snapshot.ValidateRelPath` / `ResolveSafeRepoPath` and read repo files via `os.OpenRoot` (`fsatomic.ReadRootFileLimited`) to prevent symlink escapes and path traversal.
- **Git command safety:** Validate user-supplied Git refs via `validateGitRef` and pass `--end-of-options` and `--` before refs/paths to prevent flag injection.
- **Terminal & text safety:** Sanitize untrusted/external single-line metadata with `internal/tui/sanitize.go` before rendering or pasting into host panes. Never slice an original string using byte indices computed from `strings.ToLower` (Unicode case folding can change UTF-8 byte length).

## TUI Performance & Visual Guardrails

- **Zero-blocking hot paths:** Never execute external subprocesses, blocking disk I/O, or network I/O synchronously inside `Update()` or `View()`. Run them asynchronously via `tea.Cmd` with explicit timeouts.
- **Translucent root canvas (SGR 49):** Never fill the root canvas with a solid background color — preserve the terminal's default background so Rex's frosted-glass backdrop shows through. Apply subtle, low-saturation backgrounds only to diff add/del lines, word-diff spans, and active selections.
- **Unfocused etiquette & zero noise:** When unfocused, never steal focus or jump the user's cursor. During idle browsing, do not poll host subprocesses or emit noisy status badges; trigger external probes on demand only during explicit actions (such as sending comments with `s`).

## Testing & Benchmarking Conventions

- Place `*_test.go` alongside source files. Prefer `t.Parallel()`, `t.TempDir()`, and table-driven tests.
- Keep micro-benchmarks in `*_bench_test.go` using Go 1.24+ `b.Loop()`.
- Isolate heavy stress tests (large repos, high-line-count frame latency, watcher write bursts) behind `//go:build stress` in `stress_test.go` so daily `make test` stays fast.
- Any change touching Git snapshots, diff/word-diff parsing, risk classification, comment anchoring, or atomic writes must include unit test coverage.
- General Go idioms, error handling, and lint rules are governed by `samber/cc-skills-golang@golang-how-to` and `.golangci.yml` — do not duplicate them here.
