package agent

import (
	"encoding/json"
	"slices"
	"strings"

	"cove/internal/harness"
)

// Shared neutral value types. The Harness contract package is the source of
// truth for both contract and legacy wire helper shapes; internal/agent
// aliases them so existing callers and tests keep compiling unchanged.
type PlanStep = harness.PlanStep
type UsageStats = harness.Usage
type ToolAction = harness.ToolAction
type BackgroundTask = harness.BackgroundTask
type Goal = harness.Goal
type QuestionOption = harness.QuestionOption
type QuestionItem = harness.QuestionItem
type QuestionTextInput = harness.QuestionTextInput
type QuestionNumber = harness.QuestionNumber
type QuestionAnswer = harness.QuestionAnswer
type SessionToolCall = harness.SessionToolCall
type PermissionMode = harness.PermissionModeID
type PermissionOption = harness.PermissionOption
type SlashCommand = harness.SlashCommand
type TurnOutcome = harness.TurnOutcome
type ContextWindowChoice = harness.ContextWindowChoice
type ContextWindowConfig = harness.ContextWindowConfig
type ServiceTier = harness.ServiceTier
type SessionConfig = harness.SessionConfig
type ApprovalParam = harness.ApprovalParam
type ApprovalDecision = harness.LegacyApprovalDecision
type EventKind = harness.LegacyEventKind
type Event = harness.LegacyEvent
type QuestionPrompt = harness.QuestionPrompt
type QuestionResponder = harness.QuestionResponder
type TurnStream = harness.TurnStream
type ReasoningItem = harness.ReasoningItem
type ReasoningOps = harness.ReasoningOps
type TextStream = harness.TextStream
type TextBlocks = harness.TextBlocks
type TextBuffer = harness.TextBuffer
type FinalTextCollector = harness.FinalTextCollector

const (
	ToolActionRead      = harness.ToolActionRead
	ToolActionEdit      = harness.ToolActionEdit
	ToolActionWrite     = harness.ToolActionWrite
	ToolActionDelete    = harness.ToolActionDelete
	ToolActionSearch    = harness.ToolActionSearch
	ToolActionFind      = harness.ToolActionFind
	ToolActionCommand   = harness.ToolActionCommand
	ToolActionWebSearch = harness.ToolActionWebSearch
	ToolActionWebFetch  = harness.ToolActionWebFetch
	ToolActionSubagent  = harness.ToolActionSubagent
	ToolActionPlan      = harness.ToolActionPlan
	ToolActionMCP       = harness.ToolActionMCP
	ToolActionAsk       = harness.ToolActionAsk
	ToolActionTool      = harness.ToolActionTool

	TurnFailed      = harness.TurnFailed
	TurnCancelled   = harness.TurnCancelled
	TurnInterrupted = harness.TurnInterrupted

	ApprovalAllowOnce   = harness.LegacyApprovalAllowOnce
	ApprovalAllowAlways = harness.LegacyApprovalAllowAlways
	ApprovalDeny        = harness.LegacyApprovalDeny

	EventSession         = harness.LegacyEventSession
	EventThinking        = harness.LegacyEventThinking
	EventText            = harness.LegacyEventText
	EventToolStart       = harness.LegacyEventToolStart
	EventToolUpdate      = harness.LegacyEventToolUpdate
	EventToolEnd         = harness.LegacyEventToolEnd
	EventPlan            = harness.LegacyEventPlan
	EventQuestions       = harness.LegacyEventQuestions
	EventUsage           = harness.LegacyEventUsage
	EventStatus          = harness.LegacyEventStatus
	EventApproval        = harness.LegacyEventApproval
	EventLog             = harness.LegacyEventLog
	EventDone            = harness.LegacyEventDone
	EventError           = harness.LegacyEventError
	EventTurnCompleted   = harness.LegacyEventTurnCompleted
	EventCommands        = harness.LegacyEventCommands
	EventSessionInfo     = harness.LegacyEventSessionInfo
	EventSuggestions     = harness.LegacyEventSuggestions
	EventToolDiscard     = harness.LegacyEventToolDiscard
	EventSessionConfig   = harness.LegacyEventSessionConfig
	EventBackgroundTasks = harness.LegacyEventBackgroundTasks
	EventGoal            = harness.LegacyEventGoal
	EventGoalFallback    = harness.LegacyEventGoalFallback
)

// Question helpers re-exported for existing agent callers and tests.
func ExtractQuestionPrompt(text string) (*QuestionPrompt, bool) {
	return harness.ExtractQuestionPrompt(text)
}

func ParseStructuredQuestions(rawInput json.RawMessage) []QuestionItem {
	return harness.ParseStructuredQuestions(rawInput)
}

func FormatQuestionReply(items []QuestionItem, answers []QuestionAnswer, otherLabel string) string {
	return harness.FormatQuestionReply(items, answers, otherLabel)
}

func PublicQuestions(items []QuestionItem) []QuestionItem {
	return harness.PublicQuestions(items)
}

func PublicAnswers(items []QuestionItem, answers []QuestionAnswer) []QuestionAnswer {
	return harness.PublicAnswers(items, answers)
}

func FormatAsyncReply(items []QuestionItem, answers []QuestionAnswer) string {
	return harness.FormatAsyncReply(items, answers)
}

// ParsePermissionMode maps legacy UI permission aliases onto semantic modes.
func ParsePermissionMode(raw string) PermissionMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto_edit", "autoedit", "auto":
		return ModeAuto
	case "plan_only", "plan":
		return ModePlan
	case "ask":
		return ModeAsk
	default:
		return PermissionMode(strings.TrimSpace(raw))
	}
}

func questionPrompt(parts ...string) string {
	var lines []string
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" && !slices.Contains(lines, part) {
			lines = append(lines, part)
		}
	}
	return strings.Join(lines, "\n")
}

func yesNoOptions() []QuestionOption {
	return []QuestionOption{
		{Number: 1, Label: "Yes", LabelKey: "chat.questionYes"},
		{Number: 2, Label: "No", LabelKey: "chat.questionNo"},
	}
}
