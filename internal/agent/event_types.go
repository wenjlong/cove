package agent

// ApprovalDecision represents the user's choice on an interactive tool
// permission prompt emitted by a bidirectional runner. Its integer encoding
// matches the persisted background run journal wire schema.
type ApprovalDecision int

const (
	ApprovalAllowOnce ApprovalDecision = iota
	ApprovalAllowAlways
	ApprovalDeny
)

// EventKind classifies a normalized streaming event emitted by a Runner turn.
// Its integer values match the persisted background run journal wire schema.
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

// Event is the normalized streaming message emitted by internal/agent Runners.
// Its field names, types, and JSON tags mirror the persisted journal wire shape
// converted explicitly by internal/remote.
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
