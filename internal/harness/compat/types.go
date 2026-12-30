// Package compat holds neutral shared value types and streaming/question
// helpers used by the legacy Runner wire and journal compatibility seams.
// internal/agent re-exports these still-neutral names so existing host packages
// keep compiling unchanged while internal/core imports no agent implementation.
package compat

import (
	"strings"

	"cove/internal/harness"
)

// Shared contract value aliases used by the legacy runner wire.
type (
	PermissionMode    = harness.PermissionModeID
	PlanStep          = harness.PlanStep
	UsageStats        = harness.Usage
	ToolAction        = harness.ToolAction
	BackgroundTask    = harness.BackgroundTask
	Goal              = harness.Goal
	QuestionOption    = harness.QuestionOption
	QuestionItem      = harness.QuestionItem
	QuestionTextInput = harness.QuestionTextInput
	QuestionNumber    = harness.QuestionNumber
	QuestionAnswer    = harness.QuestionAnswer
	SessionToolCall   = harness.SessionToolCall
)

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
)

// SlashCommand describes a composer command available through a CLI agent.
type SlashCommand struct {
	Name        string
	Description string
	InputHint   string
	Trigger     string `json:"trigger,omitempty"`
	Builtin     string `json:"builtin,omitempty"`
}

// TurnOutcome describes a turn that ended without completing normally.
type TurnOutcome string

const (
	TurnFailed      TurnOutcome = "failed"
	TurnCancelled   TurnOutcome = "cancelled"
	TurnInterrupted TurnOutcome = "interrupted"
)

type ContextWindowChoice struct {
	Value string
	Label string
}

type ContextWindowConfig struct {
	Current string
	Choices []ContextWindowChoice
}

// ServiceTier keeps provider-specific wire IDs separate from display names.
type ServiceTier struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PermissionOption describes one selectable native permission mode.
type PermissionOption struct {
	Label       string
	Description string
	Current     bool
	ID          PermissionMode
	FlagHint    string
	LabelKey    string
	DescKey     string
	Danger      bool
}

type SessionConfig struct {
	Modes         []PermissionOption
	ServiceTiers  []ServiceTier
	CurrentTier   string
	Mode          PermissionMode
	ContextWindow *ContextWindowConfig
}

// ApprovalParam is one key-value pair rendered inside an inline ApprovalCard.
type ApprovalParam struct {
	Key   string
	Value string
}

// ApprovalDecision represents the user's choice on an interactive tool
// permission prompt emitted by a bidirectional runner.
type ApprovalDecision int

const (
	ApprovalAllowOnce ApprovalDecision = iota
	ApprovalAllowAlways
	ApprovalDeny
)

// EventKind classifies a normalized streaming event emitted by an agent turn.
type EventKind int

const (
	EventSession EventKind = iota
	EventThinking
	EventText
	EventToolStart
	EventToolUpdate
	EventToolEnd
	EventPlan
	EventQuestions
	EventUsage
	EventStatus
	EventApproval
	EventLog
	EventDone
	EventError
	EventTurnCompleted
	EventCommands
	EventSessionInfo
	EventSuggestions
	EventToolDiscard
	EventSessionConfig
	EventBackgroundTasks
	EventGoal
	EventGoalFallback
)

// Event is the legacy normalized streaming message carried by the background
// run journal wire. Its JSON field shape must remain compatible with persisted
// Agent runs and detached desktop clients.
type Event struct {
	Kind             EventKind
	Goal             *Goal            `json:",omitempty"`
	Tasks            []BackgroundTask `json:",omitempty"`
	SessionID        string
	Text             string
	TextID           string `json:",omitempty"`
	BlockID          string
	ReplaceBlock     bool
	StatusKey        string
	StatusArgs       map[string]any
	ToolID           string
	ToolParentID     string
	ToolKind         string
	ToolAction       ToolAction
	ToolTarget       string
	ToolSummary      string
	ToolLabel        string
	ToolHookName     string
	ToolMeta         string
	ToolDetail       string
	ToolFullOutput   string `json:",omitempty"`
	ToolImages       []string
	ToolCommand      string
	ToolExitCode     *int
	ToolError        bool
	PlanSteps        []PlanStep
	QuestionID       string
	AsyncQuestionID  string
	Questions        []QuestionItem
	QuestionRequest  QuestionResponder
	Usage            *UsageStats
	ApprovalID       string
	ApprovalHeadline string
	ApprovalRisk     string
	ApprovalNote     string
	ApprovalParams   []ApprovalParam
	ApprovalOptions  []ApprovalDecision
	Commands         []SlashCommand
	SessionTitle     string
	SessionConfig    *SessionConfig
	Suggestions      []string
	Err              string
	Outcome          TurnOutcome
}

// TitleForSession ignores metadata from other sessions multiplexed on this stream.
// Some CLIs (including Pi) omit the ID on their own title updates.
func (e Event) TitleForSession(sessionID string) string {
	if e.SessionID != "" && sessionID != "" && e.SessionID != sessionID {
		return ""
	}
	return truncateLine(strings.Join(strings.Fields(e.SessionTitle), " "), 48)
}

func truncateLine(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
