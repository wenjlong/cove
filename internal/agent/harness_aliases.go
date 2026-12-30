package agent

import (
	"encoding/json"
	"slices"
	"strings"

	"cove/internal/harness"
	"cove/internal/harness/compat"
)

// Shared neutral value types. internal/harness/compat remains the source of
// truth for legacy wire helpers; internal/harness holds contract value types.
type PlanStep = harness.PlanStep
type UsageStats = harness.Usage
type ToolAction = harness.ToolAction
type BackgroundTask = harness.BackgroundTask
type Goal = harness.Goal
type QuestionOption = compat.QuestionOption
type QuestionItem = compat.QuestionItem
type QuestionTextInput = compat.QuestionTextInput
type QuestionNumber = compat.QuestionNumber
type QuestionAnswer = compat.QuestionAnswer
type SessionToolCall = compat.SessionToolCall
type PermissionMode = compat.PermissionMode
type PermissionOption = compat.PermissionOption
type SlashCommand = compat.SlashCommand
type TurnOutcome = compat.TurnOutcome
type ContextWindowChoice = compat.ContextWindowChoice
type ContextWindowConfig = compat.ContextWindowConfig
type ServiceTier = compat.ServiceTier
type SessionConfig = compat.SessionConfig
type ApprovalParam = compat.ApprovalParam
type ApprovalDecision = compat.ApprovalDecision
type EventKind = compat.EventKind
type Event = compat.Event
type QuestionPrompt = compat.QuestionPrompt
type QuestionResponder = compat.QuestionResponder
type TurnStream = compat.TurnStream
type ReasoningItem = compat.ReasoningItem
type ReasoningOps = compat.ReasoningOps
type TextStream = compat.TextStream
type TextBlocks = compat.TextBlocks
type TextBuffer = compat.TextBuffer
type FinalTextCollector = compat.FinalTextCollector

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

	TurnFailed      = compat.TurnFailed
	TurnCancelled   = compat.TurnCancelled
	TurnInterrupted = compat.TurnInterrupted

	ApprovalAllowOnce   = compat.ApprovalAllowOnce
	ApprovalAllowAlways = compat.ApprovalAllowAlways
	ApprovalDeny        = compat.ApprovalDeny

	EventSession         = compat.EventSession
	EventThinking        = compat.EventThinking
	EventText            = compat.EventText
	EventToolStart       = compat.EventToolStart
	EventToolUpdate      = compat.EventToolUpdate
	EventToolEnd         = compat.EventToolEnd
	EventPlan            = compat.EventPlan
	EventQuestions       = compat.EventQuestions
	EventUsage           = compat.EventUsage
	EventStatus          = compat.EventStatus
	EventApproval        = compat.EventApproval
	EventLog             = compat.EventLog
	EventDone            = compat.EventDone
	EventError           = compat.EventError
	EventTurnCompleted   = compat.EventTurnCompleted
	EventCommands        = compat.EventCommands
	EventSessionInfo     = compat.EventSessionInfo
	EventSuggestions     = compat.EventSuggestions
	EventToolDiscard     = compat.EventToolDiscard
	EventSessionConfig   = compat.EventSessionConfig
	EventBackgroundTasks = compat.EventBackgroundTasks
	EventGoal            = compat.EventGoal
	EventGoalFallback    = compat.EventGoalFallback
)

// Question helpers re-exported for existing agent callers and tests.
func ExtractQuestionPrompt(text string) (*QuestionPrompt, bool) {
	return compat.ExtractQuestionPrompt(text)
}

func ParseStructuredQuestions(rawInput json.RawMessage) []QuestionItem {
	return compat.ParseStructuredQuestions(rawInput)
}

func FormatQuestionReply(items []QuestionItem, answers []QuestionAnswer, otherLabel string) string {
	return compat.FormatQuestionReply(items, answers, otherLabel)
}

func PublicQuestions(items []QuestionItem) []QuestionItem {
	return compat.PublicQuestions(items)
}

func PublicAnswers(items []QuestionItem, answers []QuestionAnswer) []QuestionAnswer {
	return compat.PublicAnswers(items, answers)
}

func FormatAsyncReply(items []QuestionItem, answers []QuestionAnswer) string {
	return compat.FormatAsyncReply(items, answers)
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
