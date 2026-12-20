---
status: accepted
---

# Unify Local and Remote Bots Behind a UI-Layer `botHost` Seam

Cove's local Bots workspace (`internal/ui/bots*.go`) and remote Bots workspace (`internal/ui/remote_bots.go`, 2,894 lines) evolved separately and forked state, transcript rendering, inspector tabs, and modals over the same `internal/bots` domain types. We decided to unify both views behind an unexported `botHost` ports-and-adapters interface inside `internal/ui` (`bots_host.go`, `bots_host_local.go`, `bots_host_remote.go`), deleting `remote_bots.go` completely.

## Decision Details

- **Seam placement**: Keep `botHost` inside `internal/ui`, matching Cove's unidirectional package boundary and avoiding premature cross-package interfaces.
- **Lean core port + optional sub-interfaces**: Expose direct zero-copy read methods, lifecycle/connection status, per-host `rev` signal, required `markdownOptions()` / `markdownWorkdir()` safety hooks, and shared commands on the core `botHost` interface. Gate local-only capabilities (templates, Orca import, simulate, OAuth/CLI connectors, webhook secret rotation, item reassignment, custom-image avatar upload, `AGENTS.md` render, Push PR, Move to Chat, question cards, inline offers, `@mention`, attachments) behind small optional sub-interfaces, hiding unsupported controls rather than filling the remote UI with disabled buttons.
- **Keep `internal/remote` unchanged in this pass**: Do not expand `cove-serve` routes or wire types as part of the UI unification. Immediately unlock existing-API parity already supported by `internal/remote/bots_api.go` (model/effort/service-tier picker, avatar mascot/emoji editing, Allowed Repos, automation edit, group `routing_mode`, manual connector forms for all 25 `ConnectorKind`s, client-side `bot.json`).
- **No DTO layer and no optimistic remote writes**: Pass `internal/bots` domain types across the seam directly. Keep remote mutations snapshot-refresh driven via SSE invalidation rather than mixing optimistic rollback semantics into a structural refactor.
- **Per-host UI state & shared invariants**: Give each Bot Host its own `botsUIState` instance (preserving selection, drafts, `collapsed`, `unreadChats`, and scroll positions across host switches), mount modals at app root, drop the `rb-` widget-key fork, normalize scroll/run keys, and lift stale-diff request sequencing (`diffRequestSeq`) and no-sync-mutation-during-render into the shared diff loader.

## Considered Options

- **Extend `cove-serve` APIs simultaneously for full parity**: Deferred so protocol versioning and server-side work do not couple to the UI refactor; future server endpoints plug into the unified seam directly.
- **One flat ~60-method `BotBackend` interface**: Rejected because it would force dozens of `ErrUnsupported` stubs onto the remote adapter instead of using the Go compiler to enforce capability boundaries.
- **Deep-copied immutable `BotViewSnapshot` on every change**: Rejected because local streaming ticks and reactive timeline/file views already read zero-copy from `*bots.Manager` using a per-host revision signal.
- **Cross-package port in `internal/bots`**: Rejected for now; only `internal/ui` consumes the view seam.

## Consequences

- `remote_bots.go` is fully retired; UI-only remote bugs (invisible reconnect/error banner and `Escape` failing to close transient Bot menus) are fixed cleanly in the shared view.
- Server-side remote gaps (multi-instance connector status key omitting `c.ID`, hardcoded `"en"` locale in `TurnTextResolver`, and synthetic fallback reply when `bh.runner == nil`) remain deferred to a separate `internal/remote` PR.
- Existing `remote_bots_test.go` tests that inspect `r.bots.*` internals will migrate onto the unified `botsUIState` alongside a small dual-adapter contract test suite.
