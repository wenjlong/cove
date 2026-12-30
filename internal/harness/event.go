package harness

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// Event is the closed event union emitted during a run. Only types in this
// package implement the unexported marker method.
type Event interface{ isEvent() }

type SessionBound struct{ Session SessionRef }

type SessionInfo struct {
	Session *SessionRef // nil = current run's session
	Title   string
}

type TextDelta struct {
	TextID  string
	BlockID string
	Text    string
	Replace bool
}

type ReasoningDelta struct {
	BlockID string
	Text    string
	Replace bool
}

type ToolPhase string

const (
	ToolStarted  ToolPhase = "started"
	ToolUpdated  ToolPhase = "updated"
	ToolFinished ToolPhase = "finished"
)

type ToolEvent struct {
	Phase    ToolPhase
	ID       string
	ParentID string
	BlockID  string
	Kind     string
	Action   ToolAction
	Target   string
	Summary  string
	Label    string
	HookName string
	Command  string
	Output   string
	Meta     string
	ExitCode *int
	Failed   bool
	Images   []string
}

type ToolDiscarded struct{ ID string }

type PlanUpdated struct{ Steps []PlanStep }

type UsageUpdated struct{ Usage Usage }

type StatusNote struct {
	Key    string
	Args   map[string]any
	Text   string
	Detail string
}

type CommandsChanged struct{ Commands []Command }

type SessionConfigChanged struct {
	Session               SessionRef
	PermissionModes       []PermissionModeOption
	CurrentPermissionMode PermissionModeID
	ServiceTiers          []ServiceTierOption
	CurrentServiceTier    ServiceTierID
	ContextWindow         *ContextWindowOption
}

type InteractionRequested struct{ Request InteractionRequest }

type InteractionClosed struct{ Ref InteractionRef }

type BackgroundTasksChanged struct {
	Session *SessionRef
	Tasks   []BackgroundTask
}

type GoalChanged struct {
	Session *SessionRef
	Goal    *Goal
	Err     string
}

type GoalUnsupported struct{ Command string }

type SuggestionsUpdated struct{ Suggestions []string }

type LogEntry struct {
	Name  string
	Level string
	Text  string
}

func (SessionBound) isEvent()           {}
func (SessionInfo) isEvent()            {}
func (TextDelta) isEvent()              {}
func (ReasoningDelta) isEvent()         {}
func (ToolEvent) isEvent()              {}
func (ToolDiscarded) isEvent()          {}
func (PlanUpdated) isEvent()            {}
func (UsageUpdated) isEvent()           {}
func (StatusNote) isEvent()             {}
func (CommandsChanged) isEvent()        {}
func (SessionConfigChanged) isEvent()   {}
func (InteractionRequested) isEvent()   {}
func (InteractionClosed) isEvent()      {}
func (BackgroundTasksChanged) isEvent() {}
func (GoalChanged) isEvent()            {}
func (GoalUnsupported) isEvent()        {}
func (SuggestionsUpdated) isEvent()     {}
func (LogEntry) isEvent()               {}

// PlanStep is one step in an agent's live task / plan checklist.
type PlanStep struct {
	Title  string
	Status string // "pending", "in_progress", "done", "failed", "skipped"
}

// Usage reports token accounting and optional USD cost for a turn.
type Usage struct {
	InputTokens    int
	OutputTokens   int
	CachedTokens   int
	ThinkingTokens int
	TotalTokens    int
	ContextUsed    int
	ContextWindow  int
	CostUSD        float64
}

// ToolAction classifies the user-facing semantic intent of a tool call,
// normalized across Harnesses.
type ToolAction string

const (
	ToolActionRead      ToolAction = "read"       // Read or inspect file contents
	ToolActionEdit      ToolAction = "edit"       // Modify or patch existing file(s)
	ToolActionWrite     ToolAction = "write"      // Create or write a file
	ToolActionDelete    ToolAction = "delete"     // Delete or move a file
	ToolActionSearch    ToolAction = "search"     // Search code or text (grep, rg)
	ToolActionFind      ToolAction = "find"       // Find or list files/directories (glob, ls)
	ToolActionCommand   ToolAction = "command"    // Run a shell command
	ToolActionWebSearch ToolAction = "web_search" // Search the web
	ToolActionWebFetch  ToolAction = "web_fetch"  // Fetch or read a URL
	ToolActionSubagent  ToolAction = "subagent"   // Invoke or coordinate a subagent
	ToolActionPlan      ToolAction = "plan"       // Update task steps / plan checklist
	ToolActionMCP       ToolAction = "mcp"        // Call an MCP server tool
	ToolActionAsk       ToolAction = "ask"        // Ask the user a question
	ToolActionTool      ToolAction = "tool"       // Generic / unrecognized tool
)

// BackgroundTask identifies a Harness-owned task within the current run.
// IDs are opaque provider handles, never operating-system process IDs.
type BackgroundTask struct {
	ID     string `json:"task_id"`
	ToolID string `json:"tool_use_id"`
	Label  string `json:"description"`
}

// Goal is an immutable session snapshot.
type Goal struct {
	Objective       string `json:"objective"`
	Status          string `json:"status"`
	ID              string `json:"id,omitempty"`
	TimeUsedSeconds int64  `json:"timeUsedSeconds,omitempty"`
	TokensUsed      int64  `json:"tokensUsed,omitempty"`
	TokenBudget     int64  `json:"tokenBudget,omitempty"`
	Checks          int    `json:"checks,omitempty"`
	LastCheck       string `json:"lastCheck,omitempty"`
}

// QuestionOption represents one selectable choice inside a questionnaire.
type QuestionOption struct {
	Number      int    `json:"number"`
	Label       string `json:"label"`
	LabelKey    string `json:"label_key,omitempty"`
	Description string `json:"description"`
	Recommended bool   `json:"recommended"`
	Value       string `json:"-"` // Original label when the protocol expects it verbatim.
}

// QuestionItem represents a single clarifying question with selectable choices.
type QuestionItem struct {
	Prompt      string             `json:"prompt"`
	MultiSelect bool               `json:"multi_select"`
	Options     []QuestionOption   `json:"options"`
	HasOther    bool               `json:"has_other"` // Suppresses the card's additional free-text option.
	Required    bool               `json:"required"`
	IsSecret    bool               `json:"is_secret,omitempty"`
	Number      *QuestionNumber    `json:"number,omitempty"`
	TextInput   *QuestionTextInput `json:"text_input,omitempty"`
}

type QuestionTextInput struct {
	Placeholder string `json:"placeholder,omitempty"`
	Prefill     string `json:"prefill,omitempty"`
	Multiline   bool   `json:"multiline,omitempty"`
}

type QuestionNumber struct {
	Integer bool     `json:"integer,omitempty"`
	Minimum *float64 `json:"minimum,omitempty"`
	Maximum *float64 `json:"maximum,omitempty"`
}

// Parse validates and converts a free-text numeric answer.
func (n QuestionNumber) Parse(text string) (any, bool) {
	text = strings.TrimSpace(text)
	if !json.Valid([]byte(text)) {
		return nil, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) ||
		(n.Minimum != nil && value < *n.Minimum) || (n.Maximum != nil && value > *n.Maximum) {
		return nil, false
	}
	if n.Integer {
		i, err := strconv.ParseInt(text, 10, 64)
		return i, err == nil
	}
	return value, true
}

type QuestionAnswer struct {
	Selected []int  `json:"selected"` // Zero-based positions in QuestionItem.Options.
	Other    string `json:"other"`
}
