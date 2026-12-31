package core

import "cove/internal/harness"

// JournalRunRequest is the neutral request shape persisted inside
// config.SavedAgentRun.Request and sent to the detached desktop background-run
// service. Field names and JSON tags match the historical legacy RunRequest wire
// so existing persisted runs and detached desktop clients keep decoding.
type JournalRunRequest struct {
	GoalResearch           bool          `json:",omitempty"`
	SessionGoal            *harness.Goal `json:",omitempty"`
	MonitorTasks           bool
	Provider               string
	WorktreePath           string
	Prompt                 string
	Images                 []string
	Files                  []string
	SessionID              string
	ForkSession            bool
	Model                  string
	ServiceTier            string
	Effort                 string
	Mode                   harness.PermissionModeID
	AddDirs                []string
	WebSearch              bool
	HookURL                string
	ThreadID               string
	MCPServers             []map[string]any
	AuthMode               string
	Environment            []string `json:"-"`
	HandoffSnapshot        string   `json:"handoff_snapshot,omitempty"`
	RequireResume          bool     `json:",omitempty"`
	SessionCacheGeneration string   `json:"session_cache_generation,omitempty"`
	ContextWindow          string
}

// JournalApprovalDecision represents the user's choice on an interactive tool
// permission prompt stored in the background run journal. Its integer encoding
// (0..2) is part of the persisted journal wire schema.
type JournalApprovalDecision int

const (
	JournalApprovalAllowOnce JournalApprovalDecision = iota
	JournalApprovalAllowAlways
	JournalApprovalDeny
)

// JournalEventKind classifies a streaming event stored in the background run
// journal. Its integer values (0..22) are part of the persisted wire schema.
type JournalEventKind int

const (
	JournalEventSession JournalEventKind = iota
	JournalEventThinking
	JournalEventText
	JournalEventToolStart
	JournalEventToolUpdate
	JournalEventToolEnd
	JournalEventPlan
	JournalEventQuestions
	JournalEventUsage
	JournalEventStatus
	JournalEventApproval
	JournalEventLog
	JournalEventDone
	JournalEventError
	JournalEventTurnCompleted
	JournalEventCommands
	JournalEventSessionInfo
	JournalEventSuggestions
	JournalEventToolDiscard
	JournalEventSessionConfig
	JournalEventBackgroundTasks
	JournalEventGoal
	JournalEventGoalFallback
)

// JournalAgentEvent is the core-owned wire shape carried inside JournalEvent.Agent.
// Its field names, Go types, and JSON tags match the historical persisted journal
// schema so existing runs and detached desktop clients decode identically.
type JournalAgentEvent struct {
	Kind             JournalEventKind
	Goal             *harness.Goal            `json:",omitempty"`
	Tasks            []harness.BackgroundTask `json:",omitempty"`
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
	ToolAction       harness.ToolAction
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
	PlanSteps        []harness.PlanStep
	QuestionID       string
	AsyncQuestionID  string
	Questions        []harness.QuestionItem
	QuestionRequest  harness.QuestionResponder
	Usage            *harness.Usage
	ApprovalID       string
	ApprovalHeadline string
	ApprovalRisk     string
	ApprovalNote     string
	ApprovalParams   []harness.ApprovalParam
	ApprovalOptions  []JournalApprovalDecision
	Commands         []harness.SlashCommand
	SessionTitle     string
	SessionConfig    *harness.SessionConfig
	Suggestions      []string
	Err              string
	Outcome          harness.TurnOutcome
}
