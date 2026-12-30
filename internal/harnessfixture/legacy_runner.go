package harnessfixture

import (
	"context"
	"sync"

	"cove/internal/agent"
	"cove/internal/harness"
	"cove/internal/harness/compat"
)

// Request is the neutral view of a legacy Runner run request exposed to
// deterministic core characterization tests without importing internal/agent.
type Request struct {
	GoalResearch           bool
	SessionGoal            *harness.Goal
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
	Environment            []string
	HandoffSnapshot        string
	RequireResume          bool
	SessionCacheGeneration string
	ContextWindow          string
}

func requestFromLegacy(req agent.RunRequest) Request {
	return Request{
		GoalResearch:           req.GoalResearch,
		SessionGoal:            req.SessionGoal,
		MonitorTasks:           req.MonitorTasks,
		Provider:               string(req.Provider),
		WorktreePath:           req.WorktreePath,
		Prompt:                 req.Prompt,
		Images:                 append([]string(nil), req.Images...),
		Files:                  append([]string(nil), req.Files...),
		SessionID:              req.SessionID,
		ForkSession:            req.ForkSession,
		Model:                  req.Model,
		ServiceTier:            req.ServiceTier,
		Effort:                 req.Effort,
		Mode:                   harness.PermissionModeID(req.Mode),
		AddDirs:                append([]string(nil), req.AddDirs...),
		WebSearch:              req.WebSearch,
		HookURL:                req.HookURL,
		ThreadID:               req.ThreadID,
		MCPServers:             req.MCPServers,
		AuthMode:               req.AuthMode,
		Environment:            append([]string(nil), req.Environment...),
		HandoffSnapshot:        req.HandoffSnapshot,
		RequireResume:          req.RequireResume,
		SessionCacheGeneration: req.SessionCacheGeneration,
		ContextWindow:          req.ContextWindow,
	}
}

// RunHandle wraps the legacy RunHandle type for neutral core test callbacks.
type RunHandle struct {
	handle *agent.RunHandle
}

func NewRunHandle(cancel func(), done chan struct{}) *RunHandle {
	return &RunHandle{handle: agent.NewRunHandle(cancel, done)}
}

func NewInteractiveRunHandle(cancel func(), done chan struct{}, resolveApproval func(string, compat.ApprovalDecision) bool) *RunHandle {
	return &RunHandle{handle: agent.NewInteractiveRunHandle(cancel, done, resolveApproval)}
}

func (h *RunHandle) WithUserInputResolver(fn func(string, string) bool) *RunHandle {
	if h != nil && h.handle != nil {
		h.handle.WithUserInputResolver(fn)
	}
	return h
}

func (h *RunHandle) WithSteer(fn func(string, []string) bool) *RunHandle {
	if h != nil && h.handle != nil {
		h.handle.WithSteer(fn)
	}
	return h
}

// ScriptedRunner is the legacy runner script handler used by existing core
// characterization tests.
type ScriptedRunner struct {
	mu      sync.Mutex
	LastReq Request
	OnStart func(ctx context.Context, req Request, onEvent func(compat.Event)) (*RunHandle, error)
}

func (f *ScriptedRunner) Request() Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.LastReq
}

func (f *ScriptedRunner) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	neutral := requestFromLegacy(req)
	f.mu.Lock()
	f.LastReq = neutral
	fn := f.OnStart
	f.mu.Unlock()
	if fn != nil {
		handle, err := fn(ctx, neutral, onEvent)
		if handle == nil {
			return nil, err
		}
		return handle.handle, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		onEvent(compat.Event{Kind: compat.EventThinking, Text: "inspecting repository"})
		onEvent(compat.Event{Kind: compat.EventPlan, PlanSteps: []harness.PlanStep{{Title: "patch bug", Status: "done"}}})
		onEvent(compat.Event{Kind: compat.EventToolStart, ToolID: "t-1", ToolKind: "edit", ToolLabel: "edit main.go"})
		onEvent(compat.Event{Kind: compat.EventToolEnd, ToolID: "t-1", ToolMeta: "0.2s", ToolDetail: "updated 2 lines"})
		onEvent(compat.Event{Kind: compat.EventText, Text: "Fixed and verified."})
	}()
	return agent.NewRunHandle(func() {}, done), nil
}

// CaptureRunner records one scripted legacy request asynchronously.
type CaptureRunner struct {
	OnStart func(req Request, onEvent func(compat.Event))
}

func (r *CaptureRunner) Start(_ context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	neutral := requestFromLegacy(req)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if r.OnStart != nil {
			r.OnStart(neutral, onEvent)
		}
	}()
	return agent.NewRunHandle(func() {}, done), nil
}
