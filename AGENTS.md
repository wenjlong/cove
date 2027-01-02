# AGENTS.md

Cove is a lightweight, pure-Go desktop workspace for running and reviewing multiple AI coding agents in parallel across isolated Git worktrees. It is built on [MyGo](https://github.com/egoist/mygo)'s GPU-rendered native UI (`package ui`) with zero WebView and zero CGO.

**Read [DESIGN.md](DESIGN.md) before modifying or adding any UI.** It defines Cove's color tokens, typography, spacing, component contracts, and visual guardrails.

## Hard Rules

- **Pure Go, `CGO_ENABLED=0` always.** Never introduce `import "C"` or CGO-dependent libraries (such as `git2go` or CGO SQLite). Shell out to system `git` / `gh` via `os/exec` and use MyGo's purego `plugins/terminal` (`libghostty-vt`) for embedded terminals.
- **Native UI only.** Do not add WebView pages, HTML/JS frontends, Node, or Bun runtime dependencies. All UI is written in Go using `github.com/egoist/mygo/ui`, `ui/editor`, `ui/markdown`, and `plugins/terminal`.
- **Prefer Lucide for icons.** Reuse existing icons when possible. For new general-purpose UI icons, search [Lucide](https://lucide.dev/icons/) first. If no icon fits, use a matching alternative. Preserve official brand marks.
- **Keep review screenshots out of the repository.** Save previews and test screenshots in a temporary directory outside the project. Attach them directly to the PR if useful. Only commit screenshots when explicitly requested.
- **Strict package boundary.** `internal/components` is Cove's reusable, domain-agnostic native UI kit. It must never import `internal/ui` or reference Cove domain types (`Repo`, `Thread`, `ChatTab`). Dependency flow is strictly unidirectional (`main` -> `internal/ui` -> other `internal/*` packages -> `github.com/egoist/mygo/ui`); see [docs/agents/architecture.md](docs/agents/architecture.md) for the package map.
- **Unique keys everywhere.** Every dynamic list item, tab, split pane, menu item, and per-tab input must use a stable, unique `c.Key(...)`. Remember that two split panes can render simultaneously; scope per-pane and per-tab widget keys with `pane.ID` / `tab.ID`. `ui.NewTester` panics on duplicate keys under the same parent.
- **Never block the UI frame.** Run `git`, `gh`, CLI agent streams, update checks/downloads, local hook servers, and Engine persistence on background goroutines, then post UI state updates through `app.postOnUI`/`app.runOnUI` (backed by `app.Win.Update` or the headless UI frame queue). Engine mutations validate, persist, and commit before publishing invalidation; UI observers render from canonical workspace reads plus Sidecars.
- **Keep headless tests deterministic and isolated.** Never spawn real PTY shells or hit the public internet in unit tests (use `httptest.NewServer` for HTTP logic). Tests must call `app.DisableLiveTerminal()` and use synthetic fixtures only.
- **Keep translations in sync.** All user-facing UI strings belong in all 8 bundled catalogs under `internal/i18n/locales/` (`en`, `zh-Hans`, `zh-Hant`, `ja`, `ko`, `es`, `fr`, `de`, verified by `TestCatalogKeyAndPlaceholderParity`). Never hardcode new UI copy in views.
- **Wire up slash commands for every new Agent.** Surface its available chat commands in the `/` composer menu via `agent.EventCommands`, and route invocations through the Agent's supported prompt or command API with arguments intact. Keep command discovery scoped to the session or worktree and off the UI thread. Cover discovery and invocation with synthetic tests, and document any terminal-only commands or upstream limitations in the integration.

## Commands

Run all commands from the repository root. On Windows PowerShell 5.1, set env vars (`$env:CGO_ENABLED = '0'`, `$env:COVE_SCREENSHOT_DIR = "$env:TEMP\cove-shots"`) instead of POSIX prefixes; see [CONTRIBUTING.md](CONTRIBUTING.md#desktop-and-headless-host).

```sh
# Launch the native desktop app
CGO_ENABLED=0 go run .

# Compile and static-check all packages
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...

# Run all headless UI and component unit tests (matches CI)
CGO_ENABLED=0 go test -count=1 ./...

# Debug a single test with verbose output
CGO_ENABLED=0 go test -v -run TestName ./pkg

# Render Light/Dark workspace, split-pane, and context-menu PNG snapshots for visual review
COVE_SCREENSHOT_DIR=/tmp/cove-shots CGO_ENABLED=0 go test -v ./internal/ui
```

## Development & Verification Checklist

1. **Reusable UI first:** Before styling a new control inline in `internal/ui`, check `internal/components` and add a reusable primitive there if it is domain-agnostic.
2. **Test behavior changes with `ui.NewTester`:** Exercise clicks, right-clicks (`tester.RightClick`), tab/pane transitions, and both Light (`ThemeMode = 1`) and Dark (`ThemeMode = 2`) themes.
3. **Wait for async UI work with `frameUntil`:** Never sleep in tests. For Engine turns, SSE streams, and other async work, wait via `frameUntil` (or `waitUntil` without a mounted tester) on observable state (for example `len(runner.reqs) == 1 && th.Status == StatusReady`). `RunHandle` is not a desktop-turn completion signal, and a single `tester.Frame()` is not a wait. See [CODING_STANDARDS.md](CODING_STANDARDS.md).
4. **Verify before finishing (Evidence before confidence):** Always run `CGO_ENABLED=0 go build ./...`, `CGO_ENABLED=0 go vet ./...`, and `CGO_ENABLED=0 go test -count=1 ./...`, plus the runtime smoke lever (`CGO_ENABLED=0 go run ./cmd/cove-smoke --flow all`) when touching `cmd/cove-serve`, `internal/core`, `internal/remote`, `internal/bots`, `internal/agent`, or `internal/harness`. Cite exact commands, exit status, and observed output—never write only "tests pass". Inspect rendered PNG frames whenever changing layout, spacing, overlays, or typography. See [docs/agents/verification.md](docs/agents/verification.md).
5. **Non-author review for complex changes:** For cross-package, Engine, Remote, Bots, concurrency, or high-risk changes, run an independent-context review (e.g., a fresh Review Subagent) checking Standards, Spec, and verification evidence. Skip for trivial typo/doc edits.
6. **Coding standards:** Follow [CODING_STANDARDS.md](CODING_STANDARDS.md); the `code-review` Standards axis reads it.

## Architecture & Directory Map

See [docs/agents/architecture.md](docs/agents/architecture.md) before navigating the codebase or adding an internal package.

## Mobile Companions

When modifying Android or iOS companion code under `mobile/`, read [docs/agents/mobile.md](docs/agents/mobile.md) for CI commands, Kotlin/Swift pitfalls, and locale parity checks. Skip it for Go-only changes.

## Versioning & Release Convention

See [docs/agents/release.md](docs/agents/release.md) before bumping versions, cutting a release, or changing release artifacts.

## Agent skills

### Issue tracker

GitHub Issues on `wenjlong/cove` (`gh` CLI). See `docs/agents/issue-tracker.md`.

### Triage labels

Canonical defaults (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context (`GLOSSARY.md` and `docs/adr/` at repo root). See `docs/agents/domain.md`.
