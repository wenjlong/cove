package harness

import "strings"

// SlashCommand describes a composer command available through a CLI agent.
// It is the legacy wire/persistence shape; adapter-facing contracts use Command.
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
	ID          PermissionModeID
	FlagHint    string
	LabelKey    string
	DescKey     string
	Danger      bool
}

type SessionConfig struct {
	Modes         []PermissionOption
	ServiceTiers  []ServiceTier
	CurrentTier   string
	Mode          PermissionModeID
	ContextWindow *ContextWindowConfig
}

// LegacyApprovalDecision represents the user's choice on an interactive tool
// permission prompt emitted by a legacy bidirectional runner. Its integer
// encoding is part of the persisted journal wire schema.
type LegacyApprovalDecision int

const (
	LegacyApprovalAllowOnce LegacyApprovalDecision = iota
	LegacyApprovalAllowAlways
	LegacyApprovalDeny
)

// LegacyEventKind classifies a normalized streaming event emitted by a legacy
// Runner turn. The integer values are part of the persisted wire schema.
type LegacyEventKind int

const (
	LegacyEventSession LegacyEventKind = iota
	LegacyEventThinking
	LegacyEventText
	LegacyEventToolStart
	LegacyEventToolUpdate
	LegacyEventToolEnd
	LegacyEventPlan
	LegacyEventQuestions
	LegacyEventUsage
	LegacyEventStatus
	LegacyEventApproval
	LegacyEventLog
	LegacyEventDone
	LegacyEventError
	LegacyEventTurnCompleted
	LegacyEventCommands
	LegacyEventSessionInfo
	LegacyEventSuggestions
	LegacyEventToolDiscard
	LegacyEventSessionConfig
	LegacyEventBackgroundTasks
	LegacyEventGoal
	LegacyEventGoalFallback
)

// LegacyEvent is the legacy normalized streaming message carried by the
// background run journal wire. Its JSON field shape must remain compatible
// with persisted Agent runs and detached desktop clients.
type LegacyEvent struct {
	Kind             LegacyEventKind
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
	Usage            *Usage
	ApprovalID       string
	ApprovalHeadline string
	ApprovalRisk     string
	ApprovalNote     string
	ApprovalParams   []ApprovalParam
	ApprovalOptions  []LegacyApprovalDecision
	Commands         []SlashCommand
	SessionTitle     string
	SessionConfig    *SessionConfig
	Suggestions      []string
	Err              string
	Outcome          TurnOutcome
}

// TitleForSession ignores metadata from other sessions multiplexed on this stream.
// Some CLIs (including Pi) omit the ID on their own title updates.
func (e LegacyEvent) TitleForSession(sessionID string) string {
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
