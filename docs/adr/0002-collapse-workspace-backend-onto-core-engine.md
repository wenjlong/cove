---
status: accepted
---

# Collapse Dual `WorkspaceBackend` Implementations onto `core.Engine`

Cove previously maintained two separate implementations of `internal/remote.WorkspaceBackend` (34 methods across 5 interfaces): `*core.Engine` (~4,348 lines across `internal/core/`, used only in detached `cove-serve`) and `*coveui.desktopRemoteAdapter` (~1,819 lines across `internal/ui/remote_bridge*.go`, bridging desktop `*App` over `a.runOnUISync` with a 5-second UI-thread timeout). Those two runtimes duplicated domain types (`internal/ui/model.go` vs `internal/core/types.go`), turn/queue/approval/question state machines, git/PR/diff/file workflows, and `agent.HookServer` ownership, which had produced ~12 concrete behavioral divergences.

We decided to make `*core.Engine` the single canonical Workspace Engine and `WorkspaceBackend` implementation for both headless `cove-serve` and desktop Cove, retiring `desktopRemoteAdapter` completely behind a narrow ports-and-adapters boundary.

## Decision Details

- **Keep `WorkspaceBackend` as the transport port**: Retain `WorkspaceBackend` and its optional sub-interfaces (`queueBackend`, `extendedWorkspaceBackend`, `hostAdminBackend`, `botApprovalBackend`) in `internal/remote/backend.go` so `remote.Server` stays decoupled from `*core.Engine` internals and `internal/remote` tests keep their 5 lightweight fake stubs.
- **Off-UI-thread state ownership**: `*core.Engine` owns canonical workspace state, `sync.RWMutex` locking, and persistence on background goroutines. Desktop Cove reacts via an observer/event hook calling `app.Win.Update(...)`, eliminating the 5-second `runOnUISync` bottleneck on remote callers.
- **Dependency-clean `internal/core` with optional ports**: `internal/core` continues to have zero imports of `internal/ui`, `internal/bots`, `internal/remote`, or `github.com/egoist/mygo/ui`. Desktop- and host-specific capabilities are injected as narrow optional ports/callbacks: `BotApprovalResolver`, live steering hook, `PRWatcher`, `Notifier`, agent update/model cache, `HostInfoFunc`, localizer, UI observer, and Bot `PreToolUse` hook fallback.
- **Single turn state machine and `HookServer`**: `*core.Engine` owns the canonical turn lifecycle, queue, approvals, questions, `RunJournal`, and the single loopback `agent.HookServer`. Desktop-only features (`tui_sync`, `prwatch`, `tasks`, `goals`, OS notifications, live steering) attach as lifecycle/event hooks rather than running a competing state machine in `internal/ui/runtime.go`.
- **Canonical domain structs + UI sidecars**: Promote persisted domain metadata (`ServiceTier`, `ContextWindow*`, `Goal*`, `ReviewNotes`, `ExternalSource/ID`, `Handoff*`, `ImportedDir`, `AvatarPath`, `Pinned`, `RemoteHost`, `RemoteSlug`, `DetachedHead`, `CurrentBranch`, `PRBadge` metadata) onto `core.Repo`, `core.Thread`, and `core.Message`. Keep ephemeral widget/rendering state (`*ui.Signal`, `*editor.DiffState`, `*terminal.Terminal`, markdown caches, collapsible `Open` flags) exclusively in the UI-thread-confined `sidecarStore` keyed by ID. Rendered thread/message views are composed transiently from canonical reads plus Sidecars and cached outside Sidecars by thread ID + revision.
- **Demo Fixtures stay UI-local**: Keep Demo Fixture repositories and threads only in the UI-local Demo Fixture adapter behind the composite workspace seam, never in `*core.Engine`, so persistence, `Snapshot()`, and `remote.Server` never see demo data and production views and handlers contain no demo identity flags or branches.
- **Built-in `message.delta` coalescing**: Move 80ms `message.delta` throttling into `*core.Engine`'s event publishing path (flushing immediately before terminal lifecycle events such as `thread.finished`, `thread.status`, and `approval.requested`), protecting the 5,000-event `EventBus` ring buffer in both headless and desktop modes.
- **Keep `resident` attach/detach handoff unchanged**: Do not redesign the yamux/lease IPC protocol in this refactor. When desktop Cove attaches to `resident`, `resident` continues to drain its headless engine and proxy `/api/v1/*` to desktop Cove's handler, which now wraps desktop's `*core.Engine` directly.

## Resolved Behavioral Divergences

| Area | Canonical Contract |
| --- | --- |
| `Snapshot.Approvals` | Pending only (`Decision == ""`), matching active approval cards in `remote_view.go`. |
| `CreateThread` (non-git `RepoPath`) | Preserve `core.Engine`'s intentional `main`-mode fallback (`engine.go:534`). |
| `CreateThread` (`in.ModelID == nil`) | Leave `modelID = ""` so the agent picks its default (do not store the display label in `ModelID`). |
| `DeleteThread` (`removeWorktree=true`) | Remove sibling threads sharing that worktree and run `git.RemoveWorktree` with `context.WithoutCancel(ctx)`. |
| `UpdateThread` | Always emit `thread.updated` (including unread-only updates) and clear `serviceTier` when `ModelID` changes. |
| `CancelThread` | Emit `thread.finished` alongside `thread.status` when cancelling an active turn. |
| `AnswerQuestion` | Scan pending questions across all messages when a background run is active, and localize the `"Other"` option (`chat.questionOther`). |
| `ResolveApproval` | Reject already-resolved approvals consistently and support matching `HookApprovalID`. |
| `ResolveBotApproval` | Implement `botApprovalBackend` on `*core.Engine` via an optional injected callback (returning `false` when nil). |
| `RefreshThreadDiffs` | Return real `git` errors (never swallow to `[], nil`) and publish `diff.updated`. |
| `ThreadPR` | Persist newly discovered `PRURL`/`PRNumber` and publish `pr.updated`. |
| `AgentInfo.DefaultModel` | Report `prefs.DefaultModels[id]` (fixes desktop's `m.Label` bug). |
| `HostAgents` | Merge live `updater.ProbeInstalledVersion` fallback with cached `LatestVersion`/`UpdateAvailable` via the optional update-cache port. |

## Desktop Workspace Seam (Spec #32/#33)

The desktop UI consumes canonical workspace values through the narrow seam in `internal/ui/workspace.go`:

- `workspaceReader` exposes ordered repository values, the ordered thread ID index, per-ID immutable thread/message pulls, and index/thread/message revision identities. Rendering pulls by ID when invalidation is observed and skips unchanged identities.
- `workspaceMutator` exposes only typed semantic operations: repository upsert/rename/reorder/remove; thread rename/generated-title/model/service-tier/context/permission/session/handoff/goal/unread/pin/branch/worktree/imported-dir/PR/review-notes/diffs/cache-generation; message edit/retry/delete/changed-files/CI/PR/approval-history; approval/question resolution; queue add/edit/move/promote/send/steer/remove/clear; TUI capture; external import/sync; and local-session import. Structural patch payloads, UI-assembled whole transcripts, whole-queue replacements, and generic message-presentation patches are deleted. Mutations validate, persist, commit, and only then publish invalidation; returned values and immediate reads reflect committed state, and failures restore the last committed canonical view.
- `engineWorkspaceAdapter` owns real IDs through `*core.Engine`; `demoWorkspaceAdapter` owns UI-local Demo Fixture values; `compositeWorkspace` routes by ID ownership and merges Demo Fixtures only at the read seam. Demo values never enter Engine state, persistence, snapshots, or remote sync, and production views/handlers contain no Demo identity fields or branches.
- Canonical reads expose generated `Title` and `CustomTitle` separately. Desktop derives display title as custom title when non-empty, otherwise generated title. `Snapshot()` and remote wire events keep the existing display-title-in-`title` shape for mobile compatibility; SSE event kinds/payloads and update responses are unchanged.
- **Final Sidecar ownership**: `sidecarStore` is the single UI-thread-confined session-memory store for all ephemeral Sidecar state keyed by repository/thread/message IDs: navigation (panes/tabs/focus/selection/history), drafts, scroll positions, open/expanded flags, terminals and TUI capture/cancellation state, diff editor buffers/previews, work-log disclosure, and markdown/tool rendering caches. Entries are created lazily by ID, carry per-ID revisions, and are pruned by reconciling against the reader index whenever the index invalidates; selection, tabs, and navigation fall back safely when IDs vanish. Sidecars are never persisted, synced, snapshotted, or mutated off the UI thread; Engine observers only post UI work through `app.Win.Update`/the UI frame queue.
- **Invalidation-driven rendering**: Engine events are invalidation signals, not UI state patches. The UI pulls current immutable header/message values by ID, skips unchanged thread/message revisions, reuses unchanged message pointers and transcript slice backing arrays during live streaming, and leaves unaffected sidebar rows comparable/equal so the native list reuses them.
- Detached background-client turns use `backgroundRunJournal` implementing `core.RunJournal`, so they flow through the Engine's single turn lifecycle, approvals, questions, cancellation, steering, persistence, and events. The adapter owns background recovery/resubmission, acknowledgement, cancellation actions, and session cache generation; the legacy UI background runtime, UI-side persistence helpers, and separate launch paths are deleted.
- **Legacy path deletion**: UI-side projection/event mappers, view-to-core record converters, desktop seed copies, structural mutation escape hatches, Demo identity branches/seed branches, echo-suppression/muted mutation wrappers, stale-projection re-reads, legacy question repair, and UI-owned status writes are deleted from production code. The shared adapter contract suites run the same scenarios against both adapters and through the composite router, pinning routing, revisions, commit-then-publish, deletion/pruning, and demo-isolation invariants.

## Considered Options

- **Keep a thinner `desktopRemoteAdapter` sharing helpers with `internal/core`**: Rejected because it leaves dual domain types, dual turn/queue/approval state machines, dual `HookServer` instances, and the `runOnUISync` 5-second timeout in place.
- **Remove `WorkspaceBackend` and bind `remote.Server` directly to `*core.Engine`**: Rejected because `internal/remote` tests rely on lightweight fake backends and keeping the narrow seam matches ADR-0001.
- **Keep `coveui.*` structs permanently as mirrored projections**: Rejected for the end state because it preserves ~930 lines of parallel domain definitions in `internal/ui/model.go` alongside ongoing drift risk; migration is staged to keep PRs reviewable.
- **Delegate `SendMessage`/`CancelThread`/`UpdateQueue` back into `ui/runtime.go`**: Rejected because it keeps two competing turn engines alive.
- **Re-architect desktop as a yamux client of `resident`'s engine**: Deferred so IPC/daemon redesign does not couple to the `WorkspaceBackend` collapse.

## Consequences

- `desktopRemoteAdapter` and its `runOnUISync` marshaling path are deleted. Desktop and headless `cove-serve` share one contract-tested runtime, one `HookServer`, one delta coalescer, and one canonical set of domain structs.
- The staged spec #32/#33 migration is complete: the desktop consumes canonical values only through `workspaceReader`/`workspaceMutator`, ephemeral state lives in `sidecarStore`, Demo Fixtures live only in the UI-local Demo Fixture adapter behind `compositeWorkspace`, detached background-client turns route through `backgroundRunJournal`, and legacy projection/repair/echo/background/UI-status paths are deleted.
- Shared contract suites exercise the Engine adapter, Demo Fixture adapter, and composite router; headless UI suites cover Light/Dark rendering, deletion/pruning, streaming reuse, persistence failures, and concurrency; remote/mobile wire shapes remain unchanged.
