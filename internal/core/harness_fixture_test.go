package core

import (
	"context"
	"slices"
	"sync"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

// coreFixtureIDs mirrors the canonical registration order expected by core
// tests. Display names and aliases are intentionally not duplicated here; core
// tests that need an alias declare it on the fixture adapter explicitly.
var coreFixtureIDs = []string{
	"claude", "codex", "antigravity", "opencode", "hermes", "zcode", "pi", "grok",
	"mimocode", "kimi", "dsh", "droid", "ohmypi", "codebuddy", "cursor", "copilot",
	"qwen", "kiro", "cline",
}

type corePendingInteraction struct {
	resolved bool
	emit     func(harness.Event)
}

type coreFixtureAdapter struct {
	*harnesstest.Fake
	mu        sync.Mutex
	onTurn    func(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error)
	onResolve func(ref harness.InteractionRef, response harness.InteractionResponse) bool
	pending   map[string]*corePendingInteraction
	lastReq   harness.TurnRequest
	hasReq    bool
}

func (a *coreFixtureAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	a.mu.Lock()
	onTurn := a.onTurn
	if a.pending == nil {
		a.pending = map[string]*corePendingInteraction{}
	}
	a.lastReq = cloneTurnRequest(req)
	a.hasReq = true
	a.mu.Unlock()
	if onTurn == nil {
		return a.Fake.BeginTurn(ctx, req, emit)
	}
	wrappedEmit := func(ev harness.Event) {
		if requested, ok := ev.(harness.InteractionRequested); ok {
			a.mu.Lock()
			a.pending[requested.Request.Ref.ID] = &corePendingInteraction{emit: emit}
			a.mu.Unlock()
		}
		emit(ev)
	}
	return onTurn(ctx, req, wrappedEmit)
}

func (a *coreFixtureAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	a.mu.Lock()
	if a.onTurn == nil {
		a.mu.Unlock()
		return a.Fake.ResolveInteraction(ctx, ref, response)
	}
	pending, ok := a.pending[ref.ID]
	if !ok {
		a.mu.Unlock()
		return harness.ResolutionNotFound, nil
	}
	if pending.resolved {
		a.mu.Unlock()
		return harness.ResolutionAlreadyResolved, nil
	}
	pending.resolved = true
	hook := a.onResolve
	emit := pending.emit
	a.mu.Unlock()
	if hook != nil && !hook(ref, response) {
		return harness.ResolutionNotFound, nil
	}
	if emit != nil {
		emit(harness.InteractionClosed{Ref: ref})
	}
	return harness.ResolutionAccepted, nil
}

func (a *coreFixtureAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return a.Fake.SubscribeInteractions(observer)
}

func (a *coreFixtureAdapter) lastTurnRequest() (harness.TurnRequest, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hasReq {
		return cloneTurnRequest(a.lastReq), true
	}
	return harness.TurnRequest{}, false
}

type coreFixture struct {
	registry harness.Registry
	adapters map[string]*coreFixtureAdapter
	order    []string
}

func newCoreFixture(ids ...string) *coreFixture {
	if len(ids) == 0 {
		ids = coreFixtureIDs
	}
	f := &coreFixture{
		adapters: map[string]*coreFixtureAdapter{},
		order:    slices.Clone(ids),
	}
	adapters := make([]harness.Adapter, 0, len(ids))
	for _, id := range ids {
		adapter := &coreFixtureAdapter{Fake: newCoreFake(id), pending: map[string]*corePendingInteraction{}}
		f.adapters[id] = adapter
		adapters = append(adapters, adapter)
	}
	f.registry = harnesstest.NewRegistry(adapters...)
	return f
}

func newCoreFixtureWithFake(id string) (*harnesstest.Fake, harness.Registry) {
	f := newCoreFixture()
	adapter := f.adapter(id)
	if adapter == nil {
		adapter = &coreFixtureAdapter{Fake: newCoreFake(id), pending: map[string]*corePendingInteraction{}}
		f.adapters[id] = adapter
		f.registry = harnesstest.NewRegistry(append(f.adaptersList(), adapter)...)
	}
	return adapter.Fake, f.registry
}

func (f *coreFixture) adaptersList() []harness.Adapter {
	out := make([]harness.Adapter, 0, len(f.order))
	for _, id := range f.order {
		if adapter := f.adapters[id]; adapter != nil {
			out = append(out, adapter)
		}
	}
	return out
}

func (f *coreFixture) adapter(id string) *coreFixtureAdapter {
	if f == nil {
		return nil
	}
	return f.adapters[id]
}

func (f *coreFixture) onTurn(fn func(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error)) {
	for _, adapter := range f.adapters {
		adapter.mu.Lock()
		adapter.onTurn = fn
		adapter.mu.Unlock()
	}
}

func (f *coreFixture) onResolve(fn func(ref harness.InteractionRef, response harness.InteractionResponse) bool) {
	for _, adapter := range f.adapters {
		adapter.mu.Lock()
		adapter.onResolve = fn
		adapter.mu.Unlock()
	}
}

// turnRequest returns the last TurnRequest handled by provider's adapter.
func (f *coreFixture) turnRequest(provider string) harness.TurnRequest {
	req, _ := f.adapter(provider).lastTurnRequest()
	return req
}

func newCoreFake(id string) *harnesstest.Fake {
	fake := harnesstest.NewFake()
	fake.HarnessID = harness.ID(id)
	fake.AliasList = []string{}
	fake.DisplayInfo = harness.Display{Name: id, Label: id}
	fake.InstallStatus = harness.Status{}

	permissionModes := []harness.PermissionModeOption{
		{ID: "plan", Label: "Plan", ReadOnly: true},
		{ID: "read-only", Label: "Read Only", ReadOnly: true},
		{ID: "auto", Label: "Auto", AutoApprovesTools: true, Default: id != "codex" && id != "zcode"},
		{ID: "accept-edits", Label: "Accept Edits"},
		{ID: "ask", Label: "Ask", Default: id == "codex" || id == "zcode"},
		{ID: "bypass", Label: "Bypass", Danger: true, AutoApprovesTools: true},
	}
	models := make([]harness.ModelOption, 0, 16)
	for _, modelID := range []string{
		"default", "mock-model", "mock-id", "gpt-5", "gpt-5.4", "gpt-5.5", "gpt-5.6", "gpt-5-codex",
		"claude-sonnet", "claude-opus-4", "model-1", "model-2", "example-model",
	} {
		models = append(models, harness.ModelOption{
			ID:            harness.ModelID(modelID),
			Label:         modelID,
			DefaultEffort: "medium",
			Efforts: []harness.EffortOption{
				{ID: "low", Label: "Low"},
				{ID: "medium", Label: "Medium"},
				{ID: "high", Label: "High"},
				{ID: "xhigh", Label: "Extra High"},
				{ID: "max", Label: "Max"},
			},
		})
	}
	goal := harness.GoalSupport{
		Command: "goal",
		Controls: []harness.GoalControl{
			{Action: "status", LabelKey: "goal.status", Command: "/goal"},
			{Action: "pause", LabelKey: "goal.pause", Command: "/goal pause"},
			{Action: "resume", LabelKey: "goal.resume", Command: "/goal resume"},
			{Action: "clear", LabelKey: "goal.clear", Command: "/goal clear"},
		},
	}
	fake.CatalogData = harness.Catalog{
		PermissionModes: permissionModes,
		Models:          models,
		ServiceTiers: []harness.ServiceTierOption{
			{ID: "default", Label: "Default"},
			{ID: "fast", Label: "Fast"},
			{ID: "priority", Label: "Priority"},
			{ID: "standard", Label: "Standard"},
			{ID: "normal", Label: "Normal"},
		},
		ContextWindows: []harness.ContextWindowOption{
			{ID: "200k", Label: "200K"},
			{ID: "1m", Label: "1M"},
			{ID: "200000", Label: "200K"},
			{ID: "1000000", Label: "1M"},
			{ID: "auto", Label: "Auto"},
			{ID: "128k", Label: "128K"},
		},
		Goal: goal,
	}
	legacyPermissionPlan := harness.PermissionModeID("plan")
	if id == "codex" {
		legacyPermissionPlan = "read-only"
	}
	fake.LegacyPermissionModes = map[string]harness.PermissionModeID{
		"plan":         legacyPermissionPlan,
		"plan_only":    legacyPermissionPlan,
		"plan-only":    legacyPermissionPlan,
		"legacy-plan":  legacyPermissionPlan,
		"read-only":    "read-only",
		"read_only":    "read-only",
		"readonly":     "read-only",
		"auto":         "auto",
		"auto_edit":    "auto",
		"auto-edit":    "auto",
		"accept-edits": "accept-edits",
		"ask":          "ask",
		"manual":       "ask",
		"default":      "ask",
		"bypass":       "bypass",
		"yolo":         "bypass",
		"allow-all":    "bypass",
	}
	fake.LegacyModels = map[string]harness.ModelID{
		"legacy-model":  "default",
		"default (cli)": "default",
		"claude-sonnet": "claude-sonnet",
		"claude-opus-4": "claude-opus-4",
	}
	fake.LegacyEfforts = map[string]harness.EffortID{
		"legacy-medium": "medium",
		"extra-high":    "xhigh",
		"extra_high":    "xhigh",
		"extrahigh":     "xhigh",
		"ultra":         "max",
	}
	fake.LegacyServiceTiers = map[string]harness.ServiceTierID{
		"standard-mode": "default",
		"fast-mode":     "fast",
		"fastmode":      "fast",
		"priority-mode": "priority",
		"standard":      "default",
	}
	fake.LegacyContextWindows = map[string]harness.ContextWindowID{"128k": "128k"}
	fake.CommandList = []harness.Command{
		{Name: "goal", Description: "Set or inspect a goal", InputHint: "<objective>", Builtin: "goal"},
		{Name: "review", Description: "Review changes", Trigger: "/", Builtin: "review"},
		{Name: "compact", Description: "Compact context", Trigger: "/", Builtin: "compact"},
		{Name: "skill:docs", Description: "Docs skill", Trigger: "@"},
	}
	defaultEvents := []harness.Event{
		harness.ReasoningDelta{Text: "inspecting repository"},
		harness.PlanUpdated{Steps: []harness.PlanStep{{Title: "patch bug", Status: "done"}}},
		harness.ToolEvent{Phase: harness.ToolStarted, ID: "t-1", Kind: "edit", Label: "edit main.go"},
		harness.ToolEvent{Phase: harness.ToolFinished, ID: "t-1", Meta: "0.2s", Output: "updated 2 lines"},
		harness.TextDelta{Text: "Fixed and verified."},
	}
	fake.DefaultScript = &harnesstest.TurnScript{
		Events:     defaultEvents,
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	}
	return fake
}

// coreRun is a controllable harness.Run used by core tests that need to emit
// sealed events after BeginTurn returns or observe steer/cancel/stop calls.
type coreRun struct {
	emitMu   sync.Mutex
	emit     func(harness.Event)
	done     chan harness.Completion
	doneOnce sync.Once

	mu       sync.Mutex
	ended    bool
	steerFn  func(string, []harness.Attachment) bool
	stopFn   func(string) bool
	cancelFn func()
}

func newCoreRun(emit func(harness.Event)) *coreRun {
	return &coreRun{emit: emit, done: make(chan harness.Completion, 1)}
}

func (r *coreRun) Emit(ev harness.Event) {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	r.mu.Lock()
	ended := r.ended
	r.mu.Unlock()
	if ended || ev == nil {
		return
	}
	if r.emit != nil {
		r.emit(ev)
	}
}

func (r *coreRun) Complete(completion harness.Completion) {
	if completion.Outcome == "" {
		completion.Outcome = harness.OutcomeCompleted
	}
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return
	}
	r.ended = true
	r.mu.Unlock()
	r.doneOnce.Do(func() {
		r.done <- completion
		close(r.done)
	})
}

func (r *coreRun) Cancel() {
	r.mu.Lock()
	cancelFn := r.cancelFn
	r.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	r.Complete(harness.Completion{Outcome: harness.OutcomeCancelled})
}

func (r *coreRun) Steer(prompt string, attachments []harness.Attachment) bool {
	r.mu.Lock()
	fn := r.steerFn
	ended := r.ended
	r.mu.Unlock()
	if ended || fn == nil {
		return false
	}
	return fn(prompt, attachments)
}

func (r *coreRun) StopTask(taskID string) bool {
	r.mu.Lock()
	fn := r.stopFn
	ended := r.ended
	r.mu.Unlock()
	if ended || fn == nil {
		return false
	}
	return fn(taskID)
}

func (r *coreRun) Done() <-chan harness.Completion { return r.done }

func (r *coreRun) withSteer(fn func(string, []harness.Attachment) bool) *coreRun {
	r.mu.Lock()
	r.steerFn = fn
	r.mu.Unlock()
	return r
}

func (r *coreRun) withStop(fn func(string) bool) *coreRun {
	r.mu.Lock()
	r.stopFn = fn
	r.mu.Unlock()
	return r
}

func (r *coreRun) withCancel(fn func()) *coreRun {
	r.mu.Lock()
	r.cancelFn = fn
	r.mu.Unlock()
	return r
}

// coreEventScript builds a completed one-shot TurnScript emitting events.
func coreEventScript(events ...harness.Event) harnesstest.TurnScript {
	return harnesstest.TurnScript{
		Events:     events,
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	}
}
