package bots

import (
	"encoding/json"
	"testing"

	"cove/internal/agent"
)

func TestBotMessageWorklogChronologicalInterleaving(t *testing.T) {
	var m BotMessage

	// Consecutive unkeyed thinking chunks coalesce into a single thinking entry.
	m.AppendThinking("Checking ")
	m.AppendThinking("repository layout...")

	// First tool call starts after initial thinking.
	m.ApplyToolStart(agent.Event{
		Kind:        agent.EventToolStart,
		ToolID:      "tc-1",
		ToolLabel:   "Read",
		ToolCommand: "internal/bots/types.go",
	}, true, func(label, cmd string) string { return label + ": " + cmd })
	m.ApplyToolEnd(agent.Event{Kind: agent.EventToolEnd, ToolID: "tc-1"}, false, nil)

	// Thinking after a tool call starts a NEW chronological thinking entry.
	m.AppendThinking("Now updating ")
	m.AppendThinking("the renderer.")

	// Second tool call (with repeated ToolStart update for the same ToolID, e.g. Pi).
	m.ApplyToolStart(agent.Event{
		Kind:      agent.EventToolStart,
		ToolID:    "tc-2",
		ToolLabel: "Bash",
	}, true, func(label, cmd string) string { return label })
	m.ApplyToolStart(agent.Event{
		Kind:        agent.EventToolStart,
		ToolID:      "tc-2",
		ToolLabel:   "Bash",
		ToolCommand: "go test ./...",
	}, true, func(label, cmd string) string { return label + ": " + cmd })
	exitOne := 1
	m.ApplyToolEnd(agent.Event{Kind: agent.EventToolEnd, ToolID: "tc-2", ToolExitCode: &exitOne}, false, nil)

	entries := m.ResolvedWorklog()
	if len(entries) != 4 {
		t.Fatalf("len(ResolvedWorklog) = %d, want 4: %+v", len(entries), entries)
	}
	if entries[0].Kind != WorklogKindThinking || entries[0].Text != "Checking repository layout..." {
		t.Fatalf("entries[0] = %+v, want first thinking block", entries[0])
	}
	if entries[1].Kind != WorklogKindTool || entries[1].Tool.ID != "tc-1" || entries[1].Tool.Label != "Read" || !entries[1].Tool.Done || entries[1].Tool.Failed {
		t.Fatalf("entries[1] = %+v, want completed tc-1", entries[1])
	}
	if entries[2].Kind != WorklogKindThinking || entries[2].Text != "Now updating the renderer." {
		t.Fatalf("entries[2] = %+v, want second thinking block", entries[2])
	}
	if entries[3].Kind != WorklogKindTool || entries[3].Tool.ID != "tc-2" || entries[3].Tool.Command != "go test ./..." || !entries[3].Tool.Done || !entries[3].Tool.Failed {
		t.Fatalf("entries[3] = %+v, want failed tc-2 with updated command", entries[3])
	}

	// Legacy Thinking and ToolCalls fields stay populated for backward compatibility.
	if m.Thinking != "Checking repository layout...\n\nNow updating the renderer." {
		t.Fatalf("legacy Thinking = %q", m.Thinking)
	}
	if len(m.ToolCalls) != 2 || len(m.Tools) != 2 {
		t.Fatalf("legacy ToolCalls=%+v Tools=%+v, want 2 entries", m.ToolCalls, m.Tools)
	}

	// JSON round-trip preserves exact chronological order and tool references (including ToolIndex 0).
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded BotMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	got := decoded.ResolvedWorklog()
	if len(got) != 4 {
		t.Fatalf("decoded len(ResolvedWorklog) = %d, want 4: %+v", len(got), got)
	}
	if got[0].Kind != WorklogKindThinking || got[0].Text != "Checking repository layout..." ||
		got[1].Kind != WorklogKindTool || got[1].Tool.ID != "tc-1" ||
		got[2].Kind != WorklogKindThinking || got[2].Text != "Now updating the renderer." ||
		got[3].Kind != WorklogKindTool || got[3].Tool.ID != "tc-2" || !got[3].Tool.Failed {
		t.Fatalf("decoded ResolvedWorklog mismatch: %+v", got)
	}
}

func TestBotMessageWorklogDiscardToolAndReindex(t *testing.T) {
	var m BotMessage
	m.AppendThinking("First thought")
	m.ApplyToolStart(agent.Event{Kind: agent.EventToolStart, ToolID: "tc-1", ToolLabel: "Read", ToolCommand: "a.go"}, true, func(l, c string) string { return l })
	m.ApplyToolStart(agent.Event{Kind: agent.EventToolStart, ToolID: "tc-discard", ToolLabel: "Proposed"}, true, func(l, c string) string { return l })
	m.AppendThinking("Second thought")
	m.ApplyToolStart(agent.Event{Kind: agent.EventToolStart, ToolID: "tc-2", ToolLabel: "Bash", ToolCommand: "go vet"}, true, func(l, c string) string { return l })

	m.DiscardTool("tc-discard")

	if len(m.ToolCalls) != 2 || len(m.Tools) != 2 {
		t.Fatalf("ToolCalls=%+v Tools=%+v, want 2 remaining", m.ToolCalls, m.Tools)
	}
	entries := m.ResolvedWorklog()
	if len(entries) != 4 {
		t.Fatalf("len(ResolvedWorklog) = %d, want 4 (discarded tool removed): %+v", len(entries), entries)
	}
	if entries[0].Kind != WorklogKindThinking || entries[0].Text != "First thought" {
		t.Fatalf("entries[0] = %+v", entries[0])
	}
	if entries[1].Kind != WorklogKindTool || entries[1].Tool.ID != "tc-1" {
		t.Fatalf("entries[1] = %+v", entries[1])
	}
	if entries[2].Kind != WorklogKindThinking || entries[2].Text != "Second thought" {
		t.Fatalf("entries[2] = %+v", entries[2])
	}
	if entries[3].Kind != WorklogKindTool || entries[3].Tool.ID != "tc-2" || entries[3].Tool.Command != "go vet" {
		t.Fatalf("entries[3] = %+v, want reindexed tc-2", entries[3])
	}
}

func TestBotMessageWorklogKeyedReplaceBlockPreservesPosition(t *testing.T) {
	var m BotMessage
	m.ApplyThinking(agent.Event{Kind: agent.EventThinking, BlockID: "t-1", Text: "draft"})
	m.ApplyToolStart(agent.Event{Kind: agent.EventToolStart, ToolID: "tc-1", ToolLabel: "Read", ToolCommand: "app.go"}, false, nil)
	// Late snapshot replacement for pre-tool block t-1 must update in place before tc-1.
	m.ApplyThinking(agent.Event{Kind: agent.EventThinking, BlockID: "t-1", Text: "final reasoning", ReplaceBlock: true})
	// Retry clear of an empty block removes that block without leaving empty entries.
	m.ApplyThinking(agent.Event{Kind: agent.EventThinking, BlockID: "t-2", Text: "temporary retry"})
	m.ApplyThinking(agent.Event{Kind: agent.EventThinking, BlockID: "t-2", Text: "", ReplaceBlock: true})
	m.ApplyThinking(agent.Event{Kind: agent.EventThinking, BlockID: "t-3", Text: "post-tool thought"})

	entries := m.ResolvedWorklog()
	if len(entries) != 3 {
		t.Fatalf("len(ResolvedWorklog) = %d, want 3: %+v", len(entries), entries)
	}
	if entries[0].Kind != WorklogKindThinking || entries[0].Text != "final reasoning" {
		t.Fatalf("entries[0] = %+v", entries[0])
	}
	if entries[1].Kind != WorklogKindTool || entries[1].Tool.ID != "tc-1" {
		t.Fatalf("entries[1] = %+v", entries[1])
	}
	if entries[2].Kind != WorklogKindThinking || entries[2].Text != "post-tool thought" {
		t.Fatalf("entries[2] = %+v", entries[2])
	}
	if m.Thinking != "final reasoning\n\npost-tool thought" {
		t.Fatalf("Thinking = %q", m.Thinking)
	}
}

func TestBotMessageWorklogLegacyFallback(t *testing.T) {
	// Older persisted messages only have Thinking + ToolCalls (no Worklog slice).
	m := BotMessage{
		ID:       "legacy-1",
		Kind:     "assistant",
		Thinking: "Legacy accumulated reasoning.",
		ToolCalls: []BotToolCall{
			{ID: "tc-1", Label: "Read", Command: "README.md", Done: true},
			{ID: "tc-2", Label: "Bash", Command: "go test", Done: true},
		},
	}
	entries := m.ResolvedWorklog()
	if len(entries) != 3 {
		t.Fatalf("len(ResolvedWorklog) = %d, want 3: %+v", len(entries), entries)
	}
	if entries[0].Kind != WorklogKindThinking || entries[0].Text != "Legacy accumulated reasoning." {
		t.Fatalf("entries[0] = %+v", entries[0])
	}
	if entries[1].Kind != WorklogKindTool || entries[1].Tool.ID != "tc-1" {
		t.Fatalf("entries[1] = %+v", entries[1])
	}
	if entries[2].Kind != WorklogKindTool || entries[2].Tool.ID != "tc-2" {
		t.Fatalf("entries[2] = %+v", entries[2])
	}
}

func TestBotStreamTrackerInterleavedTextOffsetsAndSemanticMetadata(t *testing.T) {
	var m BotMessage
	var tracker BotStreamTracker

	// Phase 1: pre-text tools (offset 0) with rich semantic metadata.
	tracker.ApplyToolStart(&m, agent.Event{
		Kind:       agent.EventToolStart,
		ToolID:     "tc-1",
		ToolKind:   "file",
		ToolAction: agent.ToolActionRead,
		ToolTarget: "internal/bots/types.go",
		ToolLabel:  "Read internal/bots/types.go",
	}, true, func(label, cmd string) string { return label })
	m.ApplyToolEnd(agent.Event{Kind: agent.EventToolEnd, ToolID: "tc-1"}, true, nil)

	// Phase 2: intermediate narration arrives without trailing newline.
	if !tracker.ApplyText(&m, agent.Event{Kind: agent.EventText, Text: "Checked current config."}) {
		t.Fatal("expected first text delta to apply")
	}
	offsetAfterPhase2 := len(m.Text)

	// Phase 3: thinking + command tool at offsetAfterPhase2.
	if !tracker.ApplyThinking(&m, agent.Event{Kind: agent.EventThinking, Text: "Running tests now."}) {
		t.Fatal("expected post-text thinking to apply")
	}
	tracker.ApplyToolStart(&m, agent.Event{
		Kind:        agent.EventToolStart,
		ToolID:      "tc-2",
		ToolKind:    "command",
		ToolAction:  agent.ToolActionCommand,
		ToolLabel:   "Command",
		ToolSummary: "Run bot unit tests",
	}, true, func(label, cmd string) string { return label })
	// Deferred command arrives on EventToolUpdate without wiping Action/Summary.
	m.ApplyToolUpdate(agent.Event{
		Kind:        agent.EventToolUpdate,
		ToolID:      "tc-2",
		ToolCommand: "go test ./internal/bots",
	}, true, func(label, cmd string) string { return label + ": " + cmd })
	m.ApplyToolEnd(agent.Event{Kind: agent.EventToolEnd, ToolID: "tc-2"}, true, nil)

	// Phase 4: final reply arrives without leading newline; tracker separates paragraphs cleanly.
	if !tracker.ApplyText(&m, agent.Event{Kind: agent.EventText, Text: "All checks passed."}) {
		t.Fatal("expected second text delta to apply")
	}
	if m.Text != "Checked current config.\n\nAll checks passed." {
		t.Fatalf("m.Text = %q, want paragraph break between phases", m.Text)
	}

	entries := m.ResolvedWorklog()
	if len(entries) != 3 {
		t.Fatalf("len(entries) = %d, want 3: %+v", len(entries), entries)
	}
	if entries[0].Kind != WorklogKindTool || entries[0].TextOffset != 0 ||
		entries[0].Tool.Action != agent.ToolActionRead || entries[0].Tool.Target != "internal/bots/types.go" || entries[0].Tool.Kind != "file" {
		t.Fatalf("entries[0] = %+v", entries[0])
	}
	if entries[1].Kind != WorklogKindThinking || entries[1].TextOffset != offsetAfterPhase2 || entries[1].Text != "Running tests now." {
		t.Fatalf("entries[1] = %+v, want offset %d", entries[1], offsetAfterPhase2)
	}
	if entries[2].Kind != WorklogKindTool || entries[2].TextOffset != offsetAfterPhase2 ||
		entries[2].Tool.Action != agent.ToolActionCommand || entries[2].Tool.Command != "go test ./internal/bots" || entries[2].Tool.Summary != "Run bot unit tests" {
		t.Fatalf("entries[2] = %+v, want offset %d with preserved semantic fields", entries[2], offsetAfterPhase2)
	}

	// JSON round-trip preserves TextOffset and semantic tool metadata.
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded BotMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	got := decoded.ResolvedWorklog()
	if len(got) != 3 || got[0].TextOffset != 0 || got[1].TextOffset != offsetAfterPhase2 || got[2].TextOffset != offsetAfterPhase2 {
		t.Fatalf("decoded offsets mismatch: %+v", got)
	}
	if got[0].Tool.Action != agent.ToolActionRead || got[2].Tool.Summary != "Run bot unit tests" {
		t.Fatalf("decoded semantic tool metadata lost: %+v", got)
	}
}

func TestBotStreamTrackerThinkingDoesNotCoalesceAcrossText(t *testing.T) {
	var m BotMessage
	var tracker BotStreamTracker

	tracker.ApplyThinking(&m, agent.Event{Kind: agent.EventThinking, Text: "Thought before prose."})
	tracker.ApplyText(&m, agent.Event{Kind: agent.EventText, Text: "First paragraph."})
	afterFirst := len(m.Text)
	tracker.ApplyThinking(&m, agent.Event{Kind: agent.EventThinking, Text: "Thought after prose."})

	entries := m.ResolvedWorklog()
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2 separate thinking segments: %+v", len(entries), entries)
	}
	if entries[0].TextOffset != 0 || entries[0].Text != "Thought before prose." {
		t.Fatalf("entries[0] = %+v", entries[0])
	}
	if entries[1].TextOffset != afterFirst || entries[1].Text != "Thought after prose." {
		t.Fatalf("entries[1] = %+v, want offset %d", entries[1], afterFirst)
	}
}

func TestBotStreamTrackerKeyedBlockReanchorsOffsets(t *testing.T) {
	var m BotMessage
	var tracker BotStreamTracker

	tracker.ApplyText(&m, agent.Event{Kind: agent.EventText, BlockID: "b1", Text: "Draft"})
	tracker.ApplyToolStart(&m, agent.Event{Kind: agent.EventToolStart, BlockID: "b2", ToolID: "tc-1", ToolLabel: "Read", ToolCommand: "a.go"}, false, nil)
	// Later snapshot expands b1 before tc-1; tc-1's offset must shift to the new end of b1.
	tracker.ApplyText(&m, agent.Event{Kind: agent.EventText, BlockID: "b1", Text: "Expanded first paragraph.", ReplaceBlock: true})
	tracker.ApplyText(&m, agent.Event{Kind: agent.EventText, BlockID: "b3", Text: "Second paragraph."})

	entries := m.ResolvedWorklog()
	if len(entries) != 1 {
		t.Fatalf("len(entries) = %d, want 1", len(entries))
	}
	wantOffset := len("Expanded first paragraph.")
	if entries[0].TextOffset != wantOffset {
		t.Fatalf("tc-1 TextOffset = %d, want %d (text=%q)", entries[0].TextOffset, wantOffset, m.Text)
	}
}

func TestBotStreamTrackerOrdersKeyedBlocksAndEarlyToolAnchors(t *testing.T) {
	var m BotMessage
	var tracker BotStreamTracker

	// Keyed tool arrives before any keyed text block.
	tracker.ApplyToolStart(&m, agent.Event{
		Kind:      agent.EventToolStart,
		BlockID:   "b-030",
		ToolID:    "tc-1",
		ToolLabel: "Run check",
	}, false, nil)
	tracker.ApplyText(&m, agent.Event{Kind: agent.EventText, BlockID: "b-010", Text: "Intro."})
	// Late keyed reasoning snapshot between b-010 and b-030 must sort before tc-1
	// while keeping tc-1's ToolIndex pointing at ToolCalls[0].
	if !tracker.ApplyThinking(&m, agent.Event{Kind: agent.EventThinking, BlockID: "b-020", Text: "Interim thought."}) {
		t.Fatal("expected keyed reasoning to apply")
	}
	if tracker.ApplyThinking(&m, agent.Event{Kind: agent.EventThinking, BlockID: "b-020", Text: "Interim thought.", ReplaceBlock: true}) {
		t.Fatal("expected identical keyed reasoning snapshot to report changed=false")
	}

	entries := m.ResolvedWorklog()
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2: %+v", len(entries), entries)
	}
	wantOffset := len("Intro.")
	if entries[0].Kind != WorklogKindThinking || entries[0].BlockID != "b-020" || entries[0].TextOffset != wantOffset {
		t.Fatalf("entries[0] = %+v, want reasoning b-020 at offset %d", entries[0], wantOffset)
	}
	if entries[1].Kind != WorklogKindTool || entries[1].BlockID != "b-030" || entries[1].Tool.ID != "tc-1" || entries[1].TextOffset != wantOffset {
		t.Fatalf("entries[1] = %+v, want tool b-030 (tc-1) at offset %d", entries[1], wantOffset)
	}
}
