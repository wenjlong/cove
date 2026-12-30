package agent

import "cove/internal/harness"

// Shared neutral contract value types. Existing provider runners and tests use
// these aliases while internal/harness remains the source of truth.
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
