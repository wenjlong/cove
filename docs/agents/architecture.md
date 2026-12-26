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
- `internal/ui/workspace.go`: UI-owned `workspaceReader` / `workspaceMutator` seam contracts, Engine adapter, and typed mutation inputs/results. Reads expose ordered indexes plus per-ID immutable pulls and revisions; mutations are typed semantic operations only.
- `internal/ui/workspace_composite.go`: composite ID router (`compositeWorkspace`) that routes reads/writes by ownership between the Engine adapter and the UI-local Demo Fixture adapter and merges demo values only at the read seam.
- `internal/ui/workspace_demo.go`, `workspace_demo_seed.go`: UI-local Demo Fixture adapter and synthetic onboarding/demo fixtures. Demo values never enter Engine state, persistence, snapshots, remote sync, or notifications.
- `internal/ui/workspace_wiring.go`, `workspace_ownership.go`: App wiring for the workspace seam, Sidecar store initialization, ownership checks, and derived-view cache reconciliation on workspace invalidation.
- `internal/ui/sidecars.go`: single UI-thread-confined Sidecar store keyed by repo/thread/message ID with lazy creation, per-ID revisions, and index-driven pruning. Sidecars own all ephemeral desktop state: navigation/tabs/panes/selection, drafts/scroll, terminals and TUI capture/cancellation state, diff editor buffers and previews, expanded work-log state, and rich rendering caches. Nothing in a Sidecar is persisted, synced, snapshotted, or treated as canonical truth.
- `internal/ui/repo_views.go`, `thread_views.go`: transient view composition and the App-owned derived view cache (keyed by thread ID + revision) built from canonical reads plus Sidecars. The cache is separate from Sidecars, never persisted or treated as canonical, and exists to skip unchanged revisions and reuse rendered slices/pointers.
- `internal/ui/thread_views.go`, `thread_settings_ui.go`, `workspace_metadata.go`: typed UI handlers for thread metadata/settings/handoff/goal/workspace metadata mutations, restoring committed canonical state and surfacing feedback on failure.
- `internal/ui/engine*.go`: desktop adapters/hooks onto `internal/core` (`*core.Engine`). Core workspace operations are split across `thread_ops.go`, `semantic_ops.go`, `queue_ops.go`, `message_ops.go`, `capture_ops.go`, `workspace_read.go`, and `commit.go` (transactional commit/rollback helper). Engine events invalidate; the UI pulls canonical values by ID, skipping unchanged thread/message revisions and leaving unaffected sidebar rows unchanged for native list reuse. Failed semantic mutations restore the last committed canonical value and show feedback.
- `internal/ui/background_journal.go`: the only `core.RunJournal` adapter, routing detached background-client turns, recovery/resubmission, cancellation, approvals, questions, steering, acknowledgement, persistence, and events through the Workspace Engine. Legacy UI background runtime/persistence helpers are deleted.
- Legacy production ownership paths are gone: no UI-side projection/event mappers, structural patch/whole-transcript/whole-queue mutation seams, view-to-core converters, desktop seed copies, Demo identity branches, echo suppression, legacy question repair, stale-projection re-reads, or UI-owned status writes remain. Demo Fixtures live only in the UI-local Demo Fixture adapter behind the composite seam.
- `internal/ui/chat.go`, `sidebar.go`, `diffpanel.go`, `settings.go`, `onboarding.go`: primary workspace surfaces.
- `internal/ui/bots*.go`, `remote*.go`: local and remote Bots workspaces and companion-host UI.
- `internal/ui/*_test.go`: headless `ui.NewTester` interaction and screenshot tests; shared helpers such as `newHeadlessApp` and `frameUntil` live in `app_test.go`. Workspace contract suites (`workspace_*_contract_test.go`) run against Engine, Demo Fixture, and composite adapters; streaming/concurrency suites (`workspace_concurrency_ui_test.go`, `chat_sidecar_ui_test.go`) prove unchanged-entity skipping, transcript/sidebar reuse, and UI-thread-confined Sidecars; background journal suites prove detached turns match normal Engine turns.
