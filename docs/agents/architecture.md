# Architecture & Directory Map

Cove is a pure-Go MyGo desktop workspace with a headless server daemon and native mobile companions. Treat this as a package-level map, not a file cache: use `rg` / read tools for symbols and file layout.

```text
cove/
├── main.go                       # Desktop window bootstrap, native app menu, shutdown cleanup
├── go.mod                        # Pure-Go module depending on github.com/egoist/mygo
├── DESIGN.md                     # Visual design system specification
├── AGENTS.md                     # Engineering rules and pointers for coding agents
├── GLOSSARY.md                   # Domain vocabulary
├── docs/                         # ADRs, localized docs, and agent skill references
├── cmd/
│   └── cove-serve/               # Headless daemon (zero GUI dependencies)
├── mobile/
│   ├── android/                  # Native Kotlin/Jetpack Compose companion app
│   └── ios/                      # Native SwiftUI companion app (+ Live Activity)
└── internal/
    ├── core/                     # Engine-owned canonical workspace state, turns, persistence, hooks, event bus (ADR-0002)
    ├── ui/                       # Cove desktop views & state (package coveui)
    ├── components/               # Reusable, domain-agnostic native UI kit (see DESIGN.md; never imports internal/ui)
    ├── agent/                    # Local CLI provider runners/parsers, ACP sessions, models, slash commands, hook server
    ├── bots/                     # Resident bots domain: connectors, scheduler, memory, goals, MCP OAuth
    ├── remote/                   # Host/companion protocol, pairing/auth, relay/LAN/Tailscale transport, APNs, PTY & files
    ├── git/                      # Wrappers around system git/gh/jj: worktrees, diffs, PRs, overlap detection
    ├── config/                   # Atomic local JSON preferences and presentation mapping
    ├── i18n/                     # 8-locale registry, T/Tf, and embedded locales/*.json catalogs
    ├── updater/                  # Pure-Go GitHub Releases updater (SemVer, SHA-256 verify, atomic swap)
    ├── diagram/                  # Mermaid/ASCII/SVG diagram parsing and rendering
    ├── extsync/                  # One-way import of Orca / T3 Code workspace data
    ├── process/                  # Cross-platform process, shell, console, and lock helpers
    └── pty/                      # Cross-platform PTY plumbing
```

## Dependency direction

`main` and `cmd/*` wire `internal/ui` and `internal/remote`/`internal/core`. `internal/ui` depends on the domain packages above and MyGo's UI packages; `internal/components` stays domain-agnostic and never imports `internal/ui`. See the Hard Rules in `AGENTS.md` for the enforced boundary.

## Desktop UI highlights

- `internal/ui/app.go`: root App state, shortcuts, layout, and actions.
- `internal/ui/workspace.go`: UI-owned `workspaceReader` / `workspaceMutator` seam, Engine adapter, Demo Fixture adapter, and composite ID routing.
- `internal/ui/sidecars.go`: single UI-thread Sidecar store keyed by repo/thread/message ID with index-driven pruning. Sidecars own ephemeral terminals, TUI capture/cancellation state, diff editor buffers and previews, expanded work-log state, drafts/scroll, and rich rendering caches; none are persisted or synced.
- `internal/ui/background_journal.go`: `core.RunJournal` adapter routing background-client turns through the Workspace Engine.
- `internal/ui/engine*.go`: desktop adapter/projection onto `internal/core` (`*core.Engine`).
- `internal/ui/chat.go`, `sidebar.go`, `diffpanel.go`, `settings.go`, `onboarding.go`: primary workspace surfaces.
- `internal/ui/bots*.go`, `remote*.go`: local and remote Bots workspaces and companion-host UI.
- `internal/ui/*_test.go`: headless `ui.NewTester` interaction and screenshot tests; shared helpers such as `newHeadlessApp` and `frameUntil` live in `app_test.go`.
