# Cove

Cove is a workspace for running and reviewing multiple AI coding agents in parallel across isolated Git worktrees, including persistent Bots that act across schedules and connectors.

## Language

### Bots

**Bot**:
A persistent agent persona with its own identity, memories, authorized repositories, and schedules.
_Avoid_: Assistant, persona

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
