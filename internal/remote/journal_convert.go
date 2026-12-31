package remote

import (
	"maps"
	"slices"

	"cove/internal/agent"
	"cove/internal/core"
)

func approvalDecisionToJournal(decision agent.ApprovalDecision) core.JournalApprovalDecision {
	switch decision {
	case agent.ApprovalAllowOnce:
		return core.JournalApprovalAllowOnce
	case agent.ApprovalAllowAlways:
		return core.JournalApprovalAllowAlways
	case agent.ApprovalDeny:
		return core.JournalApprovalDeny
	default:
		return core.JournalApprovalDecision(decision)
	}
}

func approvalDecisionFromJournal(decision core.JournalApprovalDecision) (agent.ApprovalDecision, bool) {
	switch decision {
	case core.JournalApprovalAllowOnce:
		return agent.ApprovalAllowOnce, true
	case core.JournalApprovalAllowAlways:
		return agent.ApprovalAllowAlways, true
	case core.JournalApprovalDeny:
		return agent.ApprovalDeny, true
	default:
		return 0, false
	}
}

func eventKindToJournal(kind agent.EventKind) core.JournalEventKind {
	switch kind {
	case agent.EventSession:
		return core.JournalEventSession
	case agent.EventThinking:
		return core.JournalEventThinking
	case agent.EventText:
		return core.JournalEventText
	case agent.EventToolStart:
		return core.JournalEventToolStart
	case agent.EventToolUpdate:
		return core.JournalEventToolUpdate
	case agent.EventToolEnd:
		return core.JournalEventToolEnd
	case agent.EventPlan:
		return core.JournalEventPlan
	case agent.EventQuestions:
		return core.JournalEventQuestions
	case agent.EventUsage:
		return core.JournalEventUsage
	case agent.EventStatus:
		return core.JournalEventStatus
	case agent.EventApproval:
		return core.JournalEventApproval
	case agent.EventLog:
		return core.JournalEventLog
	case agent.EventDone:
		return core.JournalEventDone
	case agent.EventError:
		return core.JournalEventError
	case agent.EventTurnCompleted:
		return core.JournalEventTurnCompleted
	case agent.EventCommands:
		return core.JournalEventCommands
	case agent.EventSessionInfo:
		return core.JournalEventSessionInfo
	case agent.EventSuggestions:
		return core.JournalEventSuggestions
	case agent.EventToolDiscard:
		return core.JournalEventToolDiscard
	case agent.EventSessionConfig:
		return core.JournalEventSessionConfig
	case agent.EventBackgroundTasks:
		return core.JournalEventBackgroundTasks
	case agent.EventGoal:
		return core.JournalEventGoal
	case agent.EventGoalFallback:
		return core.JournalEventGoalFallback
	default:
		return core.JournalEventKind(kind)
	}
}

// agentEventToJournal copies an agent.Event onto the core-owned journal wire
// struct using explicit field assignments (no reflection, no JSON roundtrip).
func agentEventToJournal(ev *agent.Event) *core.JournalAgentEvent {
	if ev == nil {
		return nil
	}
	var goal *agent.Goal
	if ev.Goal != nil {
		copied := *ev.Goal
		goal = &copied
	}
	var exitCode *int
	if ev.ToolExitCode != nil {
		copied := *ev.ToolExitCode
		exitCode = &copied
	}
	var usage *agent.UsageStats
	if ev.Usage != nil {
		copied := *ev.Usage
		usage = &copied
	}
	var approvalOptions []core.JournalApprovalDecision
	if ev.ApprovalOptions != nil {
		approvalOptions = make([]core.JournalApprovalDecision, len(ev.ApprovalOptions))
		for i, opt := range ev.ApprovalOptions {
			approvalOptions[i] = approvalDecisionToJournal(opt)
		}
	}
	var sessionConfig *agent.SessionConfig
	if ev.SessionConfig != nil {
		copied := *ev.SessionConfig
		sessionConfig = &copied
	}
	return &core.JournalAgentEvent{
		Kind:             eventKindToJournal(ev.Kind),
		Goal:             goal,
		Tasks:            slices.Clone(ev.Tasks),
		SessionID:        ev.SessionID,
		Text:             ev.Text,
		TextID:           ev.TextID,
		BlockID:          ev.BlockID,
		ReplaceBlock:     ev.ReplaceBlock,
		StatusKey:        ev.StatusKey,
		StatusArgs:       maps.Clone(ev.StatusArgs),
		ToolID:           ev.ToolID,
		ToolParentID:     ev.ToolParentID,
		ToolKind:         ev.ToolKind,
		ToolAction:       ev.ToolAction,
		ToolTarget:       ev.ToolTarget,
		ToolSummary:      ev.ToolSummary,
		ToolLabel:        ev.ToolLabel,
		ToolHookName:     ev.ToolHookName,
		ToolMeta:         ev.ToolMeta,
		ToolDetail:       ev.ToolDetail,
		ToolFullOutput:   ev.ToolFullOutput,
		ToolImages:       slices.Clone(ev.ToolImages),
		ToolCommand:      ev.ToolCommand,
		ToolExitCode:     exitCode,
		ToolError:        ev.ToolError,
		PlanSteps:        slices.Clone(ev.PlanSteps),
		QuestionID:       ev.QuestionID,
		AsyncQuestionID:  ev.AsyncQuestionID,
		Questions:        slices.Clone(ev.Questions),
		QuestionRequest:  ev.QuestionRequest,
		Usage:            usage,
		ApprovalID:       ev.ApprovalID,
		ApprovalHeadline: ev.ApprovalHeadline,
		ApprovalRisk:     ev.ApprovalRisk,
		ApprovalNote:     ev.ApprovalNote,
		ApprovalParams:   slices.Clone(ev.ApprovalParams),
		ApprovalOptions:  approvalOptions,
		Commands:         slices.Clone(ev.Commands),
		SessionTitle:     ev.SessionTitle,
		SessionConfig:    sessionConfig,
		Suggestions:      slices.Clone(ev.Suggestions),
		Err:              ev.Err,
		Outcome:          ev.Outcome,
	}
}
