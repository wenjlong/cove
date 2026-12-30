package harnesstest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"cove/internal/harness"
)

// TurnScript describes the behavior of one scripted Fake turn. It is also the
// synthetic-backend scripting vocabulary shared by Fixture.Driver.
type TurnScript struct {
	// Events are emitted in order, one at a time, through BeginTurn's emit.
	Events []harness.Event
	// Completion is delivered on Done after Events. A zero Outcome completes.
	Completion harness.Completion
	// Hold keeps the run active after emitting Events until Cancel (or until a
	// scripted interaction resolves when CompleteOnResolve is set).
	Hold bool
	// SteerResult and StopTaskResult are the results returned while a held run
	// is active (subject to Capabilities.Controls).
	SteerResult    bool
	StopTaskResult bool
	// CompleteOnResolve completes a held turn after its first interaction is
	// resolved, emitting InteractionClosed first.
	CompleteOnResolve bool
}

// Driver is the synthetic-backend control surface consumed by RunConformance.
// Fake implements Driver directly; a future real adapter fixture wires these
// methods to its injected fake process/transport.
type Driver interface {
	// QueueTurn installs the behavior of the next accepted BeginTurn (one-shot).
	QueueTurn(script TurnScript)
	// PublishInteraction emits an out-of-band request to subscribers and makes
	// it resolvable through Adapter.ResolveInteraction.
	PublishInteraction(req harness.InteractionRequest)
	// ReleasedThreads returns the thread IDs observed by ReleaseThread.
	ReleasedThreads() []string
	// LastTurnRequest returns the last accepted, normalized TurnRequest.
	LastTurnRequest() (harness.TurnRequest, bool)
}

// Fake is a scripted in-memory Harness Adapter. Configure exported fields
// before use; runtime methods are safe for concurrent use.
type Fake struct {
	HarnessID     harness.ID
	AliasList     []string
	DisplayInfo   harness.Display
	InstallStatus harness.Status
	Caps          harness.Capabilities

	CatalogData harness.Catalog
	CatalogErr  error
	// CatalogFunc, when set, computes the catalog per scope instead of
	// returning CatalogData verbatim (test seam for session-scoped metadata).
	CatalogFunc func(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error)

	// DefaultScript, when non-nil, scripts turns that have no one-shot
	// TurnScript queued. Nil keeps the built-in single SessionBound script.
	DefaultScript *TurnScript

	CommandList []harness.Command
	CommandErr  error

	Sessions    []harness.NativeSessionSummary
	Transcripts map[harness.SessionRef]harness.SessionTranscript
	ListErr     error
	ExportErr   error

	LegacyPermissionModes map[string]harness.PermissionModeID
	LegacyModels          map[string]harness.ModelID
	LegacyEfforts         map[string]harness.EffortID
	LegacyServiceTiers    map[string]harness.ServiceTierID
	LegacyContextWindows  map[string]harness.ContextWindowID

	mu               sync.Mutex
	scripts          []TurnScript
	catalogScopes    []harness.CatalogScope
	commandScopes    []harness.CommandScope
	turns            []harness.TurnRequest
	lastTurn         harness.TurnRequest
	hasLastTurn      bool
	released         []string
	createdSessions  map[harness.SessionRef]bool
	pending          map[harness.InteractionRef]*pendingInteraction
	observers        map[int]func(harness.InteractionRequest)
	nextObserver     int
	sessionSeq       int
	commandsOverride []harness.Command
	hasCommandUpdate bool
}

type pendingInteraction struct {
	request           harness.InteractionRequest
	resolved          bool
	run               *fakeRun
	completeOnResolve bool
	completion        harness.Completion
}

// NewFake returns a Fake configured with synthetic catalogs, commands, one
// native session, and all optional capabilities enabled.
func NewFake() *Fake {
	workspace := "/synthetic/workspace"
	ref := harness.SessionRef{Harness: "fake", ID: "native-1"}
	updated := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	catalog := defaultCatalog()
	return &Fake{
		HarnessID:   "fake",
		AliasList:   []string{"fake-alias", "fk"},
		DisplayInfo: harness.Display{Name: "Fake", Label: "Fake Harness"},
		InstallStatus: harness.Status{
			Installed: true,
			Path:      "/synthetic/bin/fake-cli",
		},
		Caps: harness.Capabilities{
			Sessions: harness.SessionCapabilities{
				Resume:                true,
				Fork:                  true,
				RequireExistingResume: true,
			},
			Controls: harness.RunControls{Steer: true, StopTask: true},
			Commands: harness.CommandCapabilities{Discovery: true},
			Interactions: harness.InteractionCapabilities{
				Approvals: true,
				Questions: true,
				OutOfBand: true,
			},
			NativeSessions: harness.NativeSessionCapabilities{List: true, Export: true},
			Inputs: harness.InputCapabilities{
				Images:        true,
				Files:         true,
				ExtraDirs:     true,
				MCPServers:    true,
				Handoff:       true,
				Usage:         true,
				ContextWindow: true,
			},
		},
		CatalogData: catalog,
		CommandList: []harness.Command{
			{Name: "goal", Description: "Set or inspect a goal", InputHint: "<objective>", Builtin: "goal"},
			{Name: "review", Description: "Review changes", Trigger: "/", Builtin: "review"},
			{Name: "compact", Description: "Compact context", Trigger: "/", Builtin: "compact"},
			{Name: "skill:docs", Description: "Docs skill", Trigger: "@"},
		},
		Sessions: []harness.NativeSessionSummary{{
			Ref:          ref,
			Title:        "Synthetic native session",
			WorkspaceDir: workspace,
			UpdatedAt:    updated,
		}},
		Transcripts: map[harness.SessionRef]harness.SessionTranscript{
			ref: {
				Ref:   ref,
				Title: "Synthetic native session",
				Turns: []harness.SessionTurn{
					{IsUser: true, Text: "Hello synthetic"},
					{
						IsUser:    false,
						Text:      "Done synthetic",
						Reasoning: []string{"Synthetic reasoning"},
						Tools: []harness.SessionToolCall{{
							ID:      "tool-1",
							Kind:    "command",
							Action:  harness.ToolActionCommand,
							Target:  "echo synthetic",
							Summary: "Run synthetic command",
							Label:   "Command",
							Detail:  "synthetic output",
						}},
						Usage: &harness.Usage{
							InputTokens:  10,
							OutputTokens: 5,
							TotalTokens:  15,
						},
					},
				},
			},
		},
		LegacyPermissionModes: map[string]harness.PermissionModeID{"legacy-plan": "plan"},
		LegacyModels:          map[string]harness.ModelID{"legacy-model": "fake-model"},
		LegacyEfforts:         map[string]harness.EffortID{"legacy-medium": "medium"},
		LegacyServiceTiers:    map[string]harness.ServiceTierID{"legacy-standard": "standard"},
		LegacyContextWindows:  map[string]harness.ContextWindowID{"legacy-128k": "128k"},
	}
}

func defaultCatalog() harness.Catalog {
	return harness.Catalog{
		PermissionModes: []harness.PermissionModeOption{
			{ID: "plan", LabelKey: "perm.fake.plan", Label: "Plan", DescriptionKey: "perm.fake.planDesc", Description: "Read-only planning", ReadOnly: true},
			{ID: "auto", LabelKey: "perm.fake.auto", Label: "Auto", DescriptionKey: "perm.fake.autoDesc", Description: "Automatic approval", Default: true, AutoApprovesTools: true},
			{ID: "bypass", LabelKey: "perm.fake.bypass", Label: "Bypass", DescriptionKey: "perm.fake.bypassDesc", Description: "Skip approvals", Danger: true, AutoApprovesTools: true},
		},
		Models: []harness.ModelOption{
			{
				ID:            "fake-model",
				Label:         "Fake Model",
				DefaultEffort: "medium",
				Efforts: []harness.EffortOption{
					{ID: "low", Label: "Low"},
					{ID: "medium", Label: "Medium"},
					{ID: "high", Label: "High"},
				},
			},
			{
				ID:            "fake-model-fast",
				Label:         "Fake Model Fast",
				DefaultEffort: "low",
				Efforts: []harness.EffortOption{
					{ID: "low", Label: "Low"},
					{ID: "medium", Label: "Medium"},
					{ID: "high", Label: "High"},
				},
			},
		},
		ServiceTiers: []harness.ServiceTierOption{
			{ID: "standard", Label: "Standard"},
			{ID: "fast", Label: "Fast"},
		},
		ContextWindows: []harness.ContextWindowOption{
			{ID: "128k", Label: "128k"},
			{ID: "200k", Label: "200k"},
		},
		Goal: harness.GoalSupport{
			Command: "goal",
			Controls: []harness.GoalControl{
				{Action: "status", LabelKey: "goal.status", Command: "/goal"},
				{Action: "pause", LabelKey: "goal.pause", Command: "/goal pause"},
				{Action: "resume", LabelKey: "goal.resume", Command: "/goal resume"},
				{Action: "clear", LabelKey: "goal.clear", Command: "/goal clear"},
			},
		},
	}
}

func (f *Fake) ID() harness.ID { return f.HarnessID }

func (f *Fake) Aliases() []string { return slices.Clone(f.AliasList) }

func (f *Fake) Display() harness.Display { return f.DisplayInfo }

func (f *Fake) Status(context.Context) harness.Status { return f.InstallStatus }

func (f *Fake) Capabilities() harness.Capabilities { return f.Caps }

// NormalizeOptions implements harness.OptionNormalizer using the fake
// adapter's catalog and legacy alias maps.
func (f *Fake) NormalizeOptions(ctx context.Context, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if err := contextErr(ctx); err != nil {
		return harness.OptionSelection{}, err
	}
	if f.CatalogErr != nil {
		return harness.OptionSelection{}, f.CatalogErr
	}
	normalized := in
	normalized.Model = harness.ModelID(strings.TrimSpace(string(in.Model)))
	normalized.Effort = harness.EffortID(strings.TrimSpace(string(in.Effort)))
	normalized.PermissionMode = harness.PermissionModeID(strings.TrimSpace(string(in.PermissionMode)))
	normalized.ServiceTier = harness.ServiceTierID(strings.TrimSpace(string(in.ServiceTier)))
	normalized.ContextWindow = harness.ContextWindowID(strings.TrimSpace(string(in.ContextWindow)))
	normalized.LegacyMode = nil
	if normalized.Model != "" {
		id, ok := normalizeID(string(normalized.Model), f.LegacyModels, func(id harness.ModelID) bool {
			return catalogHasModel(f.CatalogData, id)
		})
		if !ok {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		normalized.Model = id
	}
	if normalized.Effort != "" {
		id, ok := normalizeID(string(normalized.Effort), f.LegacyEfforts, func(id harness.EffortID) bool {
			return catalogHasEffort(f.CatalogData, normalized.Model, id)
		})
		if !ok {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		normalized.Effort = id
	}
	modeRaw := string(normalized.PermissionMode)
	if modeRaw == "" && in.LegacyMode != nil {
		modeRaw = f.legacyPermissionMode(*in.LegacyMode)
	}
	if modeRaw != "" {
		id, ok := normalizeID(modeRaw, f.LegacyPermissionModes, func(id harness.PermissionModeID) bool {
			return catalogHasPermissionMode(f.CatalogData, id)
		})
		if !ok {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		normalized.PermissionMode = id
	}
	if normalized.ServiceTier != "" {
		id, ok := normalizeID(string(normalized.ServiceTier), f.LegacyServiceTiers, func(id harness.ServiceTierID) bool {
			return catalogHasServiceTier(f.CatalogData, id)
		})
		if !ok {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		normalized.ServiceTier = id
	}
	if normalized.ContextWindow != "" {
		id, ok := normalizeID(string(normalized.ContextWindow), f.LegacyContextWindows, func(id harness.ContextWindowID) bool {
			return catalogHasContextWindow(f.CatalogData, id)
		})
		if !ok {
			return harness.OptionSelection{}, harness.ErrInvalidOption
		}
		normalized.ContextWindow = id
	}
	return normalized, nil
}

func (f *Fake) legacyPermissionMode(legacy int) string {
	if legacy == 0 {
		for _, option := range f.CatalogData.PermissionModes {
			if option.Default {
				return string(option.ID)
			}
		}
		if len(f.CatalogData.PermissionModes) > 0 {
			return string(f.CatalogData.PermissionModes[0].ID)
		}
		return ""
	}
	if legacy == 2 {
		for _, option := range f.CatalogData.PermissionModes {
			if option.ReadOnly || option.ID == "plan" {
				return string(option.ID)
			}
		}
	}
	if len(f.CatalogData.PermissionModes) > 0 {
		return string(f.CatalogData.PermissionModes[0].ID)
	}
	return ""
}

func (f *Fake) Catalog(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
	if err := contextErr(ctx); err != nil {
		return harness.Catalog{}, err
	}
	f.mu.Lock()
	f.catalogScopes = append(f.catalogScopes, scope)
	f.mu.Unlock()
	if f.CatalogErr != nil {
		return harness.Catalog{}, f.CatalogErr
	}
	if f.CatalogFunc != nil {
		return f.CatalogFunc(ctx, scope)
	}
	return f.CatalogData, nil
}

func (f *Fake) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.commandScopes = append(f.commandScopes, scope)
	override := f.hasCommandUpdate
	commands := f.commandsOverride
	if !override {
		commands = f.CommandList
	}
	f.mu.Unlock()
	if !f.Caps.Commands.Discovery {
		return nil, harness.ErrUnsupported
	}
	if f.CommandErr != nil {
		return nil, f.CommandErr
	}
	return normalizeCommands(commands), nil
}

func (f *Fake) SetCommands(commands []harness.Command) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commandsOverride = slices.Clone(commands)
	f.hasCommandUpdate = true
}

func (f *Fake) QueueTurn(script TurnScript) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts = append(f.scripts, script)
}

func (f *Fake) ReleasedThreads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.released)
}

func (f *Fake) LastTurnRequest() (harness.TurnRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasLastTurn {
		return harness.TurnRequest{}, false
	}
	return cloneTurnRequest(f.lastTurn), true
}

func (f *Fake) CatalogScopes() []harness.CatalogScope {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.catalogScopes)
}

func (f *Fake) CommandScopes() []harness.CommandScope {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.commandScopes)
}

func (f *Fake) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	normalized, sessionRef, err := f.validateAndNormalize(req)
	if err != nil {
		return nil, err
	}

	f.mu.Lock()
	script := f.defaultScriptLocked(sessionRef)
	if f.DefaultScript != nil {
		script = *f.DefaultScript
		hasBound := false
		for _, event := range script.Events {
			if _, ok := event.(harness.SessionBound); ok {
				hasBound = true
				break
			}
		}
		if !hasBound {
			events := make([]harness.Event, 0, len(script.Events)+1)
			events = append(events, harness.SessionBound{Session: sessionRef})
			events = append(events, script.Events...)
			script.Events = events
		}
	}
	if len(f.scripts) > 0 {
		script = f.scripts[0]
		f.scripts = f.scripts[1:]
	}
	if normalized.Session.Mode == harness.SessionNew || normalized.Session.Mode == harness.SessionFork || normalized.Session.Mode == harness.SessionResume && normalized.Session.Ref.ID != sessionRef.ID {
		f.registerSessionLocked(sessionRef)
	}
	f.turns = append(f.turns, cloneTurnRequest(normalized))
	f.lastTurn = cloneTurnRequest(normalized)
	f.hasLastTurn = true
	f.mu.Unlock()

	run := newFakeRun(emit)
	completion := script.Completion
	if completion.Outcome == "" {
		completion.Outcome = harness.OutcomeCompleted
	}
	run.resolveCompletion = completion
	run.steerAccepted = f.Caps.Controls.Steer && script.SteerResult
	run.stopAccepted = f.Caps.Controls.StopTask && script.StopTaskResult
	run.tasks = make(map[string]bool)

	for _, event := range script.Events {
		if bound, ok := event.(harness.SessionBound); ok {
			f.mu.Lock()
			f.registerSessionLocked(bound.Session)
			f.mu.Unlock()
		}
		if ev, ok := event.(harness.CommandsChanged); ok {
			f.mu.Lock()
			f.commandsOverride = normalizeCommands(ev.Commands)
			f.hasCommandUpdate = true
			f.mu.Unlock()
		}
		if ev, ok := event.(harness.BackgroundTasksChanged); ok {
			for _, task := range ev.Tasks {
				if task.ID != "" {
					run.tasks[task.ID] = true
				}
			}
		}
		run.emitEvent(event)
		if requested, ok := event.(harness.InteractionRequested); ok {
			f.registerPending(requested.Request, run, script)
		}
	}

	if !script.Hold {
		run.complete(completion)
	}
	return run, nil
}

func (f *Fake) defaultScriptLocked(sessionRef harness.SessionRef) TurnScript {
	return TurnScript{
		Events:     []harness.Event{harness.SessionBound{Session: sessionRef}},
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	}
}

func (f *Fake) validateAndNormalize(req harness.TurnRequest) (harness.TurnRequest, harness.SessionRef, error) {
	normalized := cloneTurnRequest(req)

	for _, attachment := range normalized.Attachments {
		switch attachment.Kind {
		case harness.AttachmentImage:
			if !f.Caps.Inputs.Images {
				return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrUnsupported
			}
		case harness.AttachmentFile:
			if !f.Caps.Inputs.Files {
				return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrUnsupported
			}
		default:
			return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrInvalidOption
		}
	}
	if len(normalized.AddDirs) > 0 && !f.Caps.Inputs.ExtraDirs {
		return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrUnsupported
	}
	if len(normalized.MCPServers) > 0 && !f.Caps.Inputs.MCPServers {
		return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrUnsupported
	}
	if normalized.Handoff != nil && !f.Caps.Inputs.Handoff {
		return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrUnsupported
	}
	if normalized.ContextWindow != "" && !f.Caps.Inputs.ContextWindow {
		return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrUnsupported
	}

	sessionRef, err := f.validateSession(normalized.Session)
	if err != nil {
		return harness.TurnRequest{}, harness.SessionRef{}, err
	}

	if normalized.Model != "" {
		id, ok := normalizeID(string(normalized.Model), f.LegacyModels, func(id harness.ModelID) bool {
			return catalogHasModel(f.CatalogData, id)
		})
		if !ok {
			return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrInvalidOption
		}
		normalized.Model = id
	}
	if normalized.Effort != "" {
		id, ok := normalizeID(string(normalized.Effort), f.LegacyEfforts, func(id harness.EffortID) bool {
			return catalogHasEffort(f.CatalogData, normalized.Model, id)
		})
		if !ok {
			return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrInvalidOption
		}
		normalized.Effort = id
	}
	if normalized.PermissionMode != "" {
		id, ok := normalizeID(string(normalized.PermissionMode), f.LegacyPermissionModes, func(id harness.PermissionModeID) bool {
			return catalogHasPermissionMode(f.CatalogData, id)
		})
		if !ok {
			return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrInvalidOption
		}
		normalized.PermissionMode = id
	}
	if normalized.ServiceTier != "" {
		id, ok := normalizeID(string(normalized.ServiceTier), f.LegacyServiceTiers, func(id harness.ServiceTierID) bool {
			return catalogHasServiceTier(f.CatalogData, id)
		})
		if !ok {
			return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrInvalidOption
		}
		normalized.ServiceTier = id
	}
	if normalized.ContextWindow != "" {
		id, ok := normalizeID(string(normalized.ContextWindow), f.LegacyContextWindows, func(id harness.ContextWindowID) bool {
			return catalogHasContextWindow(f.CatalogData, id)
		})
		if !ok {
			return harness.TurnRequest{}, harness.SessionRef{}, harness.ErrInvalidOption
		}
		normalized.ContextWindow = id
	}
	return normalized, sessionRef, nil
}

func (f *Fake) validateSession(intent harness.SessionIntent) (harness.SessionRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.ensureSessionMapsLocked()
	switch intent.Mode {
	case harness.SessionNew:
		f.sessionSeq++
		return harness.SessionRef{Harness: f.HarnessID, ID: fmt.Sprintf("fake-session-%d", f.sessionSeq)}, nil
	case harness.SessionResume:
		if !f.Caps.Sessions.Resume {
			return harness.SessionRef{}, harness.ErrUnsupported
		}
		if err := f.validateRefLocked(intent.Ref); err != nil {
			return harness.SessionRef{}, err
		}
		if f.knownSessionLocked(intent.Ref) {
			return intent.Ref, nil
		}
		if intent.RequireExisting {
			if !f.Caps.Sessions.RequireExistingResume {
				return harness.SessionRef{}, harness.ErrUnsupported
			}
			return harness.SessionRef{}, harness.ErrSessionNotFound
		}
		f.sessionSeq++
		return harness.SessionRef{Harness: f.HarnessID, ID: fmt.Sprintf("fake-session-%d", f.sessionSeq)}, nil
	case harness.SessionFork:
		if !f.Caps.Sessions.Fork {
			return harness.SessionRef{}, harness.ErrUnsupported
		}
		if err := f.validateRefLocked(intent.Ref); err != nil {
			return harness.SessionRef{}, err
		}
		if !f.knownSessionLocked(intent.Ref) {
			if intent.RequireExisting {
				if !f.Caps.Sessions.RequireExistingResume {
					return harness.SessionRef{}, harness.ErrUnsupported
				}
				return harness.SessionRef{}, harness.ErrSessionNotFound
			}
		}
		f.sessionSeq++
		return harness.SessionRef{Harness: f.HarnessID, ID: fmt.Sprintf("fake-session-%d", f.sessionSeq)}, nil
	default:
		return harness.SessionRef{}, harness.ErrInvalidSession
	}
}

func (f *Fake) validateRefLocked(ref harness.SessionRef) error {
	if ref.Harness != f.HarnessID || ref.ID == "" {
		return harness.ErrInvalidSession
	}
	return nil
}

func (f *Fake) ensureSessionMapsLocked() {
	if f.createdSessions == nil {
		f.createdSessions = make(map[harness.SessionRef]bool)
	}
	if f.pending == nil {
		f.pending = make(map[harness.InteractionRef]*pendingInteraction)
	}
}

func (f *Fake) registerSessionLocked(ref harness.SessionRef) {
	f.ensureSessionMapsLocked()
	if ref.Harness != "" && ref.ID != "" {
		f.createdSessions[ref] = true
	}
}

func (f *Fake) knownSessionLocked(ref harness.SessionRef) bool {
	if f.createdSessions[ref] {
		return true
	}
	for _, summary := range f.Sessions {
		if summary.Ref == ref {
			return true
		}
	}
	_, ok := f.Transcripts[ref]
	return ok
}

func (f *Fake) ReleaseThread(_ context.Context, threadID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, threadID)
}

func (f *Fake) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	if observer == nil {
		return func() {}
	}
	f.mu.Lock()
	if f.observers == nil {
		f.observers = make(map[int]func(harness.InteractionRequest))
	}
	id := f.nextObserver
	f.nextObserver++
	f.observers[id] = observer
	f.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			f.mu.Lock()
			delete(f.observers, id)
			f.mu.Unlock()
		})
	}
}

func (f *Fake) PublishInteraction(req harness.InteractionRequest) {
	f.mu.Lock()
	f.ensureSessionMapsLocked()
	f.pending[req.Ref] = &pendingInteraction{request: req}
	observers := make([]func(harness.InteractionRequest), 0, len(f.observers))
	for _, observer := range f.observers {
		observers = append(observers, observer)
	}
	f.mu.Unlock()
	for _, observer := range observers {
		observer(req)
	}
}

func (f *Fake) registerPending(req harness.InteractionRequest, run *fakeRun, script TurnScript) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureSessionMapsLocked()
	f.pending[req.Ref] = &pendingInteraction{
		request:           req,
		run:               run,
		completeOnResolve: script.CompleteOnResolve,
		completion:        run.resolveCompletion,
	}
}

func (f *Fake) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	if err := contextErr(ctx); err != nil {
		return "", err
	}
	if ref.Harness != f.HarnessID || strings.TrimSpace(ref.ID) == "" {
		return "", harness.ErrInvalidInteraction
	}
	if (response.Approval == nil) == (response.Question == nil) {
		return "", harness.ErrInvalidInteraction
	}
	if response.Approval != nil && !validDecision(response.Approval.Decision) {
		return "", harness.ErrInvalidInteraction
	}
	if response.Question != nil && response.Question.Cancel && len(response.Question.Answers) > 0 {
		return "", harness.ErrInvalidInteraction
	}

	f.mu.Lock()
	f.ensureSessionMapsLocked()
	pending, found := f.pending[ref]
	if !found {
		f.mu.Unlock()
		if response.Approval != nil && !f.Caps.Interactions.Approvals {
			return "", harness.ErrUnsupported
		}
		if response.Question != nil && !f.Caps.Interactions.Questions {
			return "", harness.ErrUnsupported
		}
		return harness.ResolutionNotFound, nil
	}
	if pending.request.Kind == harness.InteractionApproval && !f.Caps.Interactions.Approvals {
		f.mu.Unlock()
		return "", harness.ErrUnsupported
	}
	if pending.request.Kind == harness.InteractionQuestion && !f.Caps.Interactions.Questions {
		f.mu.Unlock()
		return "", harness.ErrUnsupported
	}
	if pending.request.Kind == harness.InteractionApproval && response.Approval == nil {
		f.mu.Unlock()
		return "", harness.ErrInvalidInteraction
	}
	if pending.request.Kind == harness.InteractionQuestion {
		if response.Question == nil {
			f.mu.Unlock()
			return "", harness.ErrInvalidInteraction
		}
		if response.Question.Cancel && pending.request.Question != nil && !pending.request.Question.CanCancel {
			f.mu.Unlock()
			return "", harness.ErrInvalidInteraction
		}
	}
	if pending.resolved {
		f.mu.Unlock()
		return harness.ResolutionAlreadyResolved, nil
	}
	pending.resolved = true
	run := pending.run
	completeOnResolve := pending.completeOnResolve
	completion := pending.completion
	f.mu.Unlock()

	if run != nil {
		run.emitEvent(harness.InteractionClosed{Ref: ref})
		if completeOnResolve {
			if completion.Outcome == "" {
				completion.Outcome = harness.OutcomeCompleted
			}
			run.complete(completion)
		}
	}
	return harness.ResolutionAccepted, nil
}

func (f *Fake) ListNativeSessions(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error) {
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	if !f.Caps.NativeSessions.List {
		return nil, harness.ErrUnsupported
	}
	if f.ListErr != nil {
		return nil, f.ListErr
	}
	var out []harness.NativeSessionSummary
	for _, summary := range f.Sessions {
		if q.WorkspaceDir != "" && summary.WorkspaceDir != q.WorkspaceDir {
			continue
		}
		if !q.Since.IsZero() && summary.UpdatedAt.Before(q.Since) {
			continue
		}
		out = append(out, summary)
	}
	return out, nil
}

func (f *Fake) ExportSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
	if err := contextErr(ctx); err != nil {
		return harness.SessionTranscript{}, err
	}
	if !f.Caps.NativeSessions.Export {
		return harness.SessionTranscript{}, harness.ErrUnsupported
	}
	if ref.Harness != f.HarnessID || ref.ID == "" {
		return harness.SessionTranscript{}, harness.ErrInvalidSession
	}
	if f.ExportErr != nil {
		return harness.SessionTranscript{}, f.ExportErr
	}
	transcript, ok := f.Transcripts[ref]
	if !ok {
		return harness.SessionTranscript{}, harness.ErrSessionNotFound
	}
	return transcript, nil
}

func contextErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func normalizeCommands(commands []harness.Command) []harness.Command {
	out := make([]harness.Command, len(commands))
	for i, command := range commands {
		if command.Trigger == "" {
			command.Trigger = "/"
		}
		out[i] = command
	}
	return out
}

func normalizeID[T ~string](raw string, legacy map[string]T, valid func(T) bool) (T, bool) {
	if canonical, ok := legacy[raw]; ok {
		if valid(canonical) {
			return canonical, true
		}
		var zero T
		return zero, false
	}
	for alias, canonical := range legacy {
		if strings.EqualFold(alias, raw) {
			if valid(canonical) {
				return canonical, true
			}
			var zero T
			return zero, false
		}
	}
	id := T(raw)
	if !valid(id) {
		var zero T
		return zero, false
	}
	return id, true
}

func catalogHasModel(catalog harness.Catalog, id harness.ModelID) bool {
	return slices.ContainsFunc(catalog.Models, func(m harness.ModelOption) bool { return m.ID == id })
}

func catalogHasEffort(catalog harness.Catalog, model harness.ModelID, id harness.EffortID) bool {
	for _, m := range catalog.Models {
		if model != "" && m.ID != model {
			continue
		}
		if slices.ContainsFunc(m.Efforts, func(e harness.EffortOption) bool { return e.ID == id }) {
			return true
		}
	}
	return false
}

func catalogHasPermissionMode(catalog harness.Catalog, id harness.PermissionModeID) bool {
	return slices.ContainsFunc(catalog.PermissionModes, func(m harness.PermissionModeOption) bool { return m.ID == id })
}

func catalogHasServiceTier(catalog harness.Catalog, id harness.ServiceTierID) bool {
	return slices.ContainsFunc(catalog.ServiceTiers, func(t harness.ServiceTierOption) bool { return t.ID == id })
}

func catalogHasContextWindow(catalog harness.Catalog, id harness.ContextWindowID) bool {
	return slices.ContainsFunc(catalog.ContextWindows, func(w harness.ContextWindowOption) bool { return w.ID == id })
}

func validDecision(decision harness.ApprovalDecision) bool {
	switch decision {
	case harness.ApprovalAllowOnce, harness.ApprovalAllowAlways, harness.ApprovalDeny:
		return true
	default:
		return false
	}
}

func cloneTurnRequest(req harness.TurnRequest) harness.TurnRequest {
	req.Attachments = slices.Clone(req.Attachments)
	req.AddDirs = slices.Clone(req.AddDirs)
	req.MCPServers = slices.Clone(req.MCPServers)
	if req.Handoff != nil {
		copied := *req.Handoff
		copied.Turns = slices.Clone(copied.Turns)
		req.Handoff = &copied
	}
	return req
}

type fakeRun struct {
	emit          func(harness.Event)
	done          chan harness.Completion
	emitMu        sync.Mutex
	mu            sync.Mutex
	ended         bool
	steers        []steerCall
	stopped       []string
	steerAccepted bool
	stopAccepted  bool
	tasks         map[string]bool
	// resolveCompletion is the completion used when a scripted interaction
	// resolution ends a held turn.
	resolveCompletion harness.Completion
}

type steerCall struct {
	prompt      string
	attachments []harness.Attachment
}

func newFakeRun(emit func(harness.Event)) *fakeRun {
	return &fakeRun{
		emit: emit,
		done: make(chan harness.Completion, 1),
	}
}

func (r *fakeRun) emitEvent(event harness.Event) {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return
	}
	emit := r.emit
	r.mu.Unlock()
	if emit != nil {
		emit(event)
	}
}

func (r *fakeRun) complete(completion harness.Completion) bool {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return false
	}
	r.ended = true
	done := r.done
	r.mu.Unlock()
	done <- completion
	close(done)
	return true
}

func (r *fakeRun) Cancel() {
	r.complete(harness.Completion{Outcome: harness.OutcomeCancelled})
}

func (r *fakeRun) Steer(prompt string, attachments []harness.Attachment) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return false
	}
	r.steers = append(r.steers, steerCall{prompt: prompt, attachments: slices.Clone(attachments)})
	return r.steerAccepted
}

func (r *fakeRun) StopTask(taskID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended || taskID == "" || !r.tasks[taskID] {
		return false
	}
	r.stopped = append(r.stopped, taskID)
	return r.stopAccepted
}

func (r *fakeRun) Done() <-chan harness.Completion { return r.done }
