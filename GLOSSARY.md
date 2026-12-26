# Cove

Cove is a workspace for running and reviewing multiple AI coding agents in parallel across isolated Git worktrees, including persistent Bots that act across schedules and connectors.

## Language

### Bots

**Bot**:
A persistent agent persona with its own identity, memories, authorized repositories, and schedules.
_Avoid_: Assistant, persona

**Bot Host**:
The local workspace or a connected remote server that owns, stores, and executes a set of Bots.
_Avoid_: Remote Bot, Bot backend

**Bot Turn**:
A single execution of a Bot against an underlying coding agent, from first-turn context assembly through approval checks and clean post-turn memory handling.
_Avoid_: Bot run, bot stream, bot task

**Interactive Bot Turn**:
A Bot Turn attached to a live chat or worker conversation that streams incremental progress and can surface owner approvals or questions.
_Avoid_: Chat stream, remote stream

**Unattended Bot Turn**:
A Bot Turn triggered without a live user session (by an automation, heartbeat, or inbound connector) that rejects non-auto-allowed approvals, dismisses interactive questions, and fails if the turn errors or ends incomplete.
_Avoid_: Background run, resident executor, auto task

**Self-Management CLI**:
A single, unchained `cove automations` or `cove bot` command permitted to execute automatically during a Bot Turn when provided through structured command metadata rather than display text.
_Avoid_: Safe command, control approval

### Turn Stream

**Activity**:
A non-prose step emitted during a turn (such as a tool call, reasoning block, or status note) ordered alongside assistant prose.
_Avoid_: Worklog item

**Reasoning Block**:
A segment of model thought output recorded as an Activity inside a turn's timeline.
_Avoid_: Thinking

**Content Block**:
A provider-ordered segment of streamed output identified so later snapshots can correct or remove it in place.
_Avoid_: Chunk, delta

**Text Anchor**:
The boundary in assistant prose where an Activity sits, adjusted whenever earlier Content Blocks change.
_Avoid_: Cursor, byte index

### Workspace

**Workspace Host**:
The active local desktop session or headless server that owns, persists, and serves repositories, threads, and turns to connected clients.
_Avoid_: Backend, workspace daemon

**Workspace Engine**:
The single canonical runtime that owns workspace state, turn execution, queues, approvals, questions, and persistence for a Workspace Host.
_Avoid_: Desktop runtime, headless engine, workspace adapter

**Workspace Seam**:
The narrow desktop read and mutation boundary over the Workspace Engine (`internal/ui/workspace.go`). Reads expose ordered repository/thread indexes and per-ID immutable pulls with revisions; mutations are typed semantic operations routed by ID ownership through the composite adapter.
_Avoid_: Workspace mirror, desktop store, projection layer

**Semantic Mutation**:
A typed Workspace Engine operation such as rename, model/permission/session/goal change, message edit/retry/delete, queue action, approval/question resolution, or PR/CI/review metadata update. The Engine validates, persists, commits, and only then publishes invalidation; failures leave the last committed canonical value visible.
_Avoid_: Thread patch, structural update, optimistic write, UI state mutation

**Sidecar**:
Ephemeral desktop UI state owned by the single UI-thread-confined Sidecar store and keyed by canonical repository, thread, or message ID, such as navigation/selection, open flags, scroll position, drafts, terminals, TUI state, diff buffers, expanded work-log state, and rendering caches. Sidecars are created lazily, pruned by workspace index reconciliation, and never persisted, synced, read by the Workspace Engine, or treated as domain truth. Canonical fields never live in a Sidecar.
_Avoid_: Mirror, shadow copy, view model, canonical cache

**Derived View Cache**:
An App-owned, UI-thread-confined transient cache of rendered `*Thread`/`*Message` views keyed by canonical thread ID and revision, composed from immutable workspace reads plus Sidecars. It exists only to skip unchanged revisions and reuse rendered pointers/backing arrays; it is never persisted, synced, read by the Workspace Engine, or treated as canonical truth, and it is not a Sidecar.
_Avoid_: Canonical cache, mirror, projection store

**Demo Fixture**:
An ephemeral sample repository or thread shown during onboarding or previews, owned only by the UI-local Demo Fixture adapter behind the composite Workspace Seam. Demo Fixtures never enter Workspace Engine state, persistence, remote sync, or notifications, and production views and handlers contain no Demo identity branches.
_Avoid_: Mock thread, seed workspace, demo repo

**Background Run Journal**:
The desktop adapter implementing `core.RunJournal` that routes detached background-client turns through the Workspace Engine's single turn lifecycle, persistence, approvals, questions, steering, cancellation, acknowledgement, recovery, and resubmission. It is the only background-turn path; no UI-owned background runtime or persistence helper exists.
_Avoid_: Background runtime, detached turn state, background cache
