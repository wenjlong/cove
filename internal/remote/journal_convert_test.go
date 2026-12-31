package remote

import (
	"bytes"
	"encoding/json"
	"testing"

	"cove/internal/agent"
	"cove/internal/core"
)

func TestJournalConversionPreservesWireShapeAndDecisions(t *testing.T) {
	if agentEventToJournal(nil) != nil {
		t.Fatal("agentEventToJournal(nil) != nil")
	}

	decisionCases := []struct {
		agentDec   agent.ApprovalDecision
		journalDec core.JournalApprovalDecision
	}{
		{agent.ApprovalAllowOnce, core.JournalApprovalAllowOnce},
		{agent.ApprovalAllowAlways, core.JournalApprovalAllowAlways},
		{agent.ApprovalDeny, core.JournalApprovalDeny},
	}
	for _, tc := range decisionCases {
		if got := approvalDecisionToJournal(tc.agentDec); got != tc.journalDec {
			t.Fatalf("approvalDecisionToJournal(%v) = %v, want %v", tc.agentDec, got, tc.journalDec)
		}
		gotAgent, ok := approvalDecisionFromJournal(tc.journalDec)
		if !ok || gotAgent != tc.agentDec {
			t.Fatalf("approvalDecisionFromJournal(%v) = (%v, %v), want (%v, true)", tc.journalDec, gotAgent, ok, tc.agentDec)
		}
	}
	for _, invalid := range []core.JournalApprovalDecision{-1, 3, 99} {
		if _, ok := approvalDecisionFromJournal(invalid); ok {
			t.Fatalf("approvalDecisionFromJournal(%v) unexpectedly accepted invalid value", invalid)
		}
	}

	kindCases := []struct {
		agentKind   agent.EventKind
		journalKind core.JournalEventKind
	}{
		{agent.EventSession, core.JournalEventSession},
		{agent.EventThinking, core.JournalEventThinking},
		{agent.EventText, core.JournalEventText},
		{agent.EventToolStart, core.JournalEventToolStart},
		{agent.EventToolUpdate, core.JournalEventToolUpdate},
		{agent.EventToolEnd, core.JournalEventToolEnd},
		{agent.EventPlan, core.JournalEventPlan},
		{agent.EventQuestions, core.JournalEventQuestions},
		{agent.EventUsage, core.JournalEventUsage},
		{agent.EventStatus, core.JournalEventStatus},
		{agent.EventApproval, core.JournalEventApproval},
		{agent.EventLog, core.JournalEventLog},
		{agent.EventDone, core.JournalEventDone},
		{agent.EventError, core.JournalEventError},
		{agent.EventTurnCompleted, core.JournalEventTurnCompleted},
		{agent.EventCommands, core.JournalEventCommands},
		{agent.EventSessionInfo, core.JournalEventSessionInfo},
		{agent.EventSuggestions, core.JournalEventSuggestions},
		{agent.EventToolDiscard, core.JournalEventToolDiscard},
		{agent.EventSessionConfig, core.JournalEventSessionConfig},
		{agent.EventBackgroundTasks, core.JournalEventBackgroundTasks},
		{agent.EventGoal, core.JournalEventGoal},
		{agent.EventGoalFallback, core.JournalEventGoalFallback},
	}
	for _, tc := range kindCases {
		if got := eventKindToJournal(tc.agentKind); got != tc.journalKind {
			t.Fatalf("eventKindToJournal(%v) = %v, want %v", tc.agentKind, got, tc.journalKind)
		}
		if int(tc.agentKind) != int(tc.journalKind) {
			t.Fatalf("wire integer mismatch: agent kind %d != journal kind %d", tc.agentKind, tc.journalKind)
		}
	}

	exitCode := 2
	ev := agent.Event{
		Kind:             agent.EventToolEnd,
		Goal:             &agent.Goal{Objective: "ship"},
		Tasks:            []agent.BackgroundTask{{ID: "task-1", Label: "build"}},
		SessionID:        "sess-1",
		Text:             "hello",
		TextID:           "txt-1",
		BlockID:          "blk-1",
		ReplaceBlock:     true,
		StatusKey:        "status.key",
		StatusArgs:       map[string]any{"count": float64(3)},
		ToolID:           "tool-1",
		ToolParentID:     "parent-1",
		ToolKind:         "command",
		ToolAction:       agent.ToolActionCommand,
		ToolTarget:       "Makefile",
		ToolSummary:      "make test",
		ToolLabel:        "Bash",
		ToolHookName:     "pre-tool",
		ToolMeta:         "meta",
		ToolDetail:       "detail",
		ToolFullOutput:   "full",
		ToolImages:       []string{"img.png"},
		ToolCommand:      "go test ./...",
		ToolExitCode:     &exitCode,
		ToolError:        true,
		PlanSteps:        []agent.PlanStep{{Title: "step 1", Status: "done"}},
		QuestionID:       "q-1",
		AsyncQuestionID:  "aq-1",
		Questions:        []agent.QuestionItem{{Prompt: "choose"}},
		Usage:            &agent.UsageStats{InputTokens: 10, OutputTokens: 20},
		ApprovalID:       "ap-1",
		ApprovalHeadline: "Run command",
		ApprovalRisk:     "high",
		ApprovalNote:     "careful",
		ApprovalParams:   []agent.ApprovalParam{{Key: "command", Value: "go test"}},
		ApprovalOptions:  []agent.ApprovalDecision{agent.ApprovalAllowOnce, agent.ApprovalAllowAlways, agent.ApprovalDeny},
		Commands:         []agent.SlashCommand{{Name: "/help", Description: "help", Trigger: "/", Builtin: "help"}},
		SessionTitle:     "My Session",
		SessionConfig:    &agent.SessionConfig{Mode: agent.ModeAuto, CurrentTier: "fast"},
		Suggestions:      []string{"try again"},
		Err:              "boom",
		Outcome:          agent.TurnFailed,
	}
	converted := agentEventToJournal(&ev)
	wantJSON, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal agent.Event: %v", err)
	}
	gotJSON, err := json.Marshal(converted)
	if err != nil {
		t.Fatalf("marshal core.JournalAgentEvent: %v", err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("JSON wire mismatch:\n got=%s\nwant=%s", gotJSON, wantJSON)
	}

	// Mutating source pointers/slices/maps must not mutate the converted event.
	*ev.ToolExitCode = 99
	ev.Goal.Objective = "changed"
	ev.StatusArgs["count"] = float64(999)
	ev.ToolImages[0] = "changed.png"
	if *converted.ToolExitCode != 2 || converted.Goal.Objective != "ship" ||
		converted.StatusArgs["count"] != float64(3) || converted.ToolImages[0] != "img.png" {
		t.Fatalf("converted event aliased mutable source fields: %+v", converted)
	}
}
