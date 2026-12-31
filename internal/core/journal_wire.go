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
