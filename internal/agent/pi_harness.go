package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"cove/internal/harness"
)

func init() {
	registerHarnessAdapter(harness.ID(ProviderPi), func(rt *adapterRuntime) harness.Adapter {
		return newPiHarnessAdapter(piAdapterOptions{runtime: rt})
	})
}

type piAdapterOptions struct {
	runtime     *adapterRuntime
	synthetic   SyntheticTurn
	start       func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	discover    func(ctx context.Context, binPath string, req RunRequest) ([]SlashCommand, error)
	fetchModels func(ctx context.Context, binPath string) ([]ModelChoice, error)
}

var _ harness.Adapter = (*piAdapter)(nil)

type piAdapter struct {
	runtime     *adapterRuntime
	id          harness.ID
	caps        harness.Capabilities
	hub         *interactionHub
	synthetic   SyntheticTurn
	start       func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	discover    func(ctx context.Context, binPath string, req RunRequest) ([]SlashCommand, error)
	fetchModels func(ctx context.Context, binPath string) ([]ModelChoice, error)

	mu                 sync.Mutex
	commandsByWorktree map[string][]harness.Command
	knownSessions      map[string]struct{}
	goals              map[string]harness.Goal
	modelsKey          string
	models             []harness.ModelOption
}

func newPiHarnessAdapter(opts piAdapterOptions) *piAdapter {
	rt := opts.runtime
	if rt == nil {
		rt = &adapterRuntime{resolveCLI: ResolveCLI}
	}
	caps := piCapabilities()
	a := &piAdapter{
		runtime:            rt,
		id:                 harness.ID(ProviderPi),
		caps:               caps,
		hub:                newInteractionHub(harness.ID(ProviderPi), caps),
		synthetic:          opts.synthetic,
		start:              opts.start,
		discover:           opts.discover,
		fetchModels:        opts.fetchModels,
		commandsByWorktree: make(map[string][]harness.Command),
		knownSessions:      make(map[string]struct{}),
		goals:              make(map[string]harness.Goal),
	}
	if a.start == nil {
		a.start = startPi
	}
	if a.discover == nil {
		a.discover = piCommands
	}
	attachSyntheticRuntime(a.synthetic, a.id, a.hub)
	return a
}

func piCapabilities() harness.Capabilities {
	return harness.Capabilities{
		Sessions: harness.SessionCapabilities{
			Resume:                true,
			Fork:                  false,
			RequireExistingResume: true,
		},
		Controls: harness.RunControls{Steer: false, StopTask: false},
		Commands: harness.CommandCapabilities{Discovery: true},
		Interactions: harness.InteractionCapabilities{
			Approvals: false,
			Questions: true,
			OutOfBand: false,
		},
		NativeSessions: harness.NativeSessionCapabilities{List: true, Export: true},
		Inputs: harness.InputCapabilities{
			Images:        true,
			Files:         true,
			ExtraDirs:     false,
			MCPServers:    false,
			Handoff:       true,
			Usage:         true,
			ContextWindow: false,
		},
	}
}

func (a *piAdapter) ID() harness.ID    { return a.id }
func (a *piAdapter) Aliases() []string { return []string{"pi-coding-agent", "pi coding agent"} }
func (a *piAdapter) Display() harness.Display {
	return harness.Display{Name: "Pi", Label: "Pi"}
}
func (a *piAdapter) Capabilities() harness.Capabilities { return a.caps }

func (a *piAdapter) Status(ctx context.Context) harness.Status {
	return adapterCLIStatus(ctx, a.runtime, ProviderPi)
}

func (a *piAdapter) resolveBinPath() (string, error) {
	resolve := ResolveCLI
	if a.runtime != nil && a.runtime.resolveCLI != nil {
		resolve = a.runtime.resolveCLI
	}
	return resolve(BinaryName(ProviderPi))
}

func (a *piAdapter) Catalog(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return harness.Catalog{}, err
	}
	return a.catalog(ctx, scope.WorkspaceDir), nil
}

func (a *piAdapter) catalog(ctx context.Context, _ string) harness.Catalog {
	binPath, _ := a.resolveBinPath()
	return harness.Catalog{
		PermissionModes: piPermissionModeOptions(),
		Models:          a.modelOptions(ctx, binPath),
		Goal:            providerGoalSupport(ProviderPi),
	}
}

func (a *piAdapter) modelOptions(ctx context.Context, binPath string) []harness.ModelOption {
	a.mu.Lock()
	if a.models != nil && a.modelsKey == binPath {
		cached := cloneModelOptions(a.models)
		a.mu.Unlock()
		return cached
	}
	a.mu.Unlock()

	var (
		choices []ModelChoice
		err     error
	)
	if a.fetchModels != nil {
		choices, err = a.fetchModels(ctx, binPath)
	} else {
		choices, err = FetchPiModels(ctx, binPath)
	}
	fetched := err == nil && len(choices) > 0
	if !fetched {
		choices = DefaultModels(ProviderPi)
	}
	options := adapterModelOptions(choices)
	if fetched {
		a.mu.Lock()
		a.modelsKey = binPath
		a.models = cloneModelOptions(options)
		a.mu.Unlock()
	}
	return options
}

func cloneModelOptions(options []harness.ModelOption) []harness.ModelOption {
	if options == nil {
		return nil
	}
	out := make([]harness.ModelOption, len(options))
	for i, option := range options {
		out[i] = option
		out[i].Efforts = append([]harness.EffortOption(nil), option.Efforts...)
	}
	return out
}

func (a *piAdapter) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !a.caps.Commands.Discovery {
		return nil, harness.ErrUnsupported
	}
	key := commandCacheKey(scope.WorkspaceDir)
	a.mu.Lock()
	if commands, ok := a.commandsByWorktree[key]; ok {
		a.mu.Unlock()
		return cloneCommands(commands), nil
	}
	a.mu.Unlock()

	legacyReq := RunRequest{Provider: ProviderPi, WorktreePath: scope.WorkspaceDir}
	if scope.Session != nil {
		if scope.Session.Harness != "" && scope.Session.Harness != a.id {
			return nil, harness.ErrInvalidSession
		}
		legacyReq.SessionID = strings.TrimSpace(scope.Session.ID)
	}
	binPath, err := a.resolveBinPath()
	if err != nil {
		return nil, err
	}
	discovered, err := a.discover(ctx, binPath, legacyReq)
	if err != nil {
		return nil, err
	}
	commands := piAugmentCommands(legacySlashCommandsToHarness(discovered))
	a.mu.Lock()
	if existing, ok := a.commandsByWorktree[key]; ok {
		commands = existing
	} else {
		a.commandsByWorktree[key] = cloneCommands(commands)
	}
	a.mu.Unlock()
	return cloneCommands(commands), nil
}

func piAugmentCommands(commands []harness.Command) []harness.Command {
	return augmentProviderCommands(ProviderPi, commands, true)
}

func (a *piAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	normalized, err := a.normalizeTurnRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	observe := func(ev harness.Event) {
		a.observeHarnessEvent(normalized.WorkspaceDir, ev)
	}
	if a.synthetic != nil {
		sink := newEventSink(emit, observe)
		host := &syntheticTurnHost{
			sink:     sink,
			hub:      a.hub,
			runToken: fmt.Sprintf("synth-%d", legacyRunSeq.Add(1)),
		}
		run, err := a.synthetic.BeginSyntheticTurn(ctx, a.id, normalized, host)
		if err != nil {
			return nil, err
		}
		if run == nil {
			return nil, errors.New("agent: synthetic turn returned nil Run")
		}
		return gateSyntheticRun(run, a.caps), nil
	}

	binPath, err := a.resolveBinPath()
	if err != nil {
		return nil, err
	}
	legacyReq, err := a.buildLegacyRunRequest(ctx, normalized)
	if err != nil {
		return nil, err
	}
	var cleanup func()
	if strings.TrimSpace(legacyReq.HandoffSnapshot) != "" {
		cleanup, err = legacyReq.attachHandoffSnapshot()
		if err != nil {
			return nil, err
		}
	}
	return beginLegacyHarnessTurn(
		ctx,
		a.id,
		normalized,
		legacyReq,
		emit,
		observe,
		a.hub,
		a.caps.Controls.Steer,
		a.caps.Controls.StopTask,
		piAugmentCommands,
		func(ctx context.Context, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return a.start(ctx, binPath, req, onEvent)
		},
		cleanup,
	)
}

func (a *piAdapter) observeHarnessEvent(workspaceDir string, ev harness.Event) {
	switch event := ev.(type) {
	case harness.SessionBound:
		if event.Session.ID == "" {
			return
		}
		a.mu.Lock()
		a.knownSessions[event.Session.ID] = struct{}{}
		a.mu.Unlock()
	case harness.CommandsChanged:
		key := commandCacheKey(workspaceDir)
		a.mu.Lock()
		a.commandsByWorktree[key] = cloneCommands(event.Commands)
		a.mu.Unlock()
	case harness.GoalChanged:
		if event.Session == nil || event.Session.ID == "" {
			return
		}
		a.mu.Lock()
		if event.Goal == nil {
			delete(a.goals, event.Session.ID)
		} else {
			a.goals[event.Session.ID] = *event.Goal
		}
		a.mu.Unlock()
	}
}

func (a *piAdapter) Close(ctx context.Context) error {
	if a.runtime != nil {
		return a.runtime.close()
	}
	return nil
}

func (a *piAdapter) ReleaseThread(ctx context.Context, threadID string) {
	if recorder, ok := a.synthetic.(syntheticReleaseRecorder); ok {
		recorder.RecordSyntheticRelease(threadID)
	}
	if a.runtime != nil && a.runtime.runner != nil {
		a.runtime.runner.CloseThread(threadID)
	}
}

func (a *piAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	return a.hub.resolve(ctx, ref, response)
}

func (a *piAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return a.hub.subscribe(observer)
}

func (a *piAdapter) ListNativeSessions(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if !a.caps.NativeSessions.List {
		return nil, harness.ErrUnsupported
	}
	return listProviderNativeSessions(ctx, a.id, ProviderPi, q)
}

func (a *piAdapter) ExportSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.SessionTranscript{}, err
		}
	}
	if !a.caps.NativeSessions.Export {
		return harness.SessionTranscript{}, harness.ErrUnsupported
	}
	return exportProviderNativeSession(ctx, a.id, ProviderPi, ref)
}

func (a *piAdapter) normalizeTurnRequest(ctx context.Context, req harness.TurnRequest) (harness.TurnRequest, error) {
	if err := ctx.Err(); err != nil {
		return harness.TurnRequest{}, err
	}
	normalized := cloneHarnessTurnRequest(req)
	for _, attachment := range normalized.Attachments {
		switch attachment.Kind {
		case harness.AttachmentImage:
			if !a.caps.Inputs.Images {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
		case harness.AttachmentFile:
			if !a.caps.Inputs.Files {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
		default:
			return harness.TurnRequest{}, harness.ErrInvalidOption
		}
	}
	if len(normalized.AddDirs) > 0 && !a.caps.Inputs.ExtraDirs {
		return harness.TurnRequest{}, harness.ErrUnsupported
	}
	if len(normalized.MCPServers) > 0 && !a.caps.Inputs.MCPServers {
		return harness.TurnRequest{}, harness.ErrUnsupported
	}
	if normalized.Handoff != nil && !a.caps.Inputs.Handoff {
		return harness.TurnRequest{}, harness.ErrUnsupported
	}
	if normalized.ContextWindow != "" && !a.caps.Inputs.ContextWindow {
		return harness.TurnRequest{}, harness.ErrUnsupported
	}

	switch normalized.Session.Mode {
	case harness.SessionNew:
	case harness.SessionResume:
		if !a.caps.Sessions.Resume {
			return harness.TurnRequest{}, harness.ErrUnsupported
		}
		if err := validateAdapterSessionRef(a.id, normalized.Session.Ref); err != nil {
			return harness.TurnRequest{}, err
		}
		if normalized.Session.RequireExisting {
			if !a.caps.Sessions.RequireExistingResume {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
			if !a.sessionExists(ctx, normalized.Session.Ref.ID) {
				return harness.TurnRequest{}, harness.ErrSessionNotFound
			}
		}
	case harness.SessionFork:
		if !a.caps.Sessions.Fork {
			return harness.TurnRequest{}, harness.ErrUnsupported
		}
		if err := validateAdapterSessionRef(a.id, normalized.Session.Ref); err != nil {
			return harness.TurnRequest{}, err
		}
	default:
		return harness.TurnRequest{}, harness.ErrInvalidSession
	}

	catalog := a.catalog(ctx, normalized.WorkspaceDir)
	var err error
	if normalized.Model, err = normalizeProviderModel(normalized.Model, catalog); err != nil {
		return harness.TurnRequest{}, err
	}
	if normalized.Effort, err = normalizeProviderEffort(normalized.Effort, normalized.Model, catalog); err != nil {
		return harness.TurnRequest{}, err
	}
	if normalized.PermissionMode, err = normalizePiPermissionMode(normalized.PermissionMode, catalog); err != nil {
		return harness.TurnRequest{}, err
	}
	if normalized.ServiceTier, err = normalizeProviderServiceTier(normalized.ServiceTier, catalog); err != nil {
		return harness.TurnRequest{}, err
	}
	if normalized.ContextWindow, err = normalizeProviderContextWindow(normalized.ContextWindow, catalog); err != nil {
		return harness.TurnRequest{}, err
	}
	return normalized, nil
}

func (a *piAdapter) sessionExists(ctx context.Context, sessionID string) bool {
	a.mu.Lock()
	_, known := a.knownSessions[sessionID]
	a.mu.Unlock()
	if known {
		return true
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sessions, err := ListLocalSessions(ctx, ProviderPi)
	if err != nil {
		return false
	}
	for _, session := range sessions {
		if session.ID == sessionID {
			return true
		}
	}
	return false
}

func (a *piAdapter) buildLegacyRunRequest(ctx context.Context, normalized harness.TurnRequest) (RunRequest, error) {
	commands, err := turnReviewCommands(ctx, a, normalized.WorkspaceDir, normalized.Prompt)
	if err != nil {
		return RunRequest{}, err
	}
	prompt := expandProviderReviewPrompt(normalized.Prompt, commands)

	var images, files, lines []string
	for _, attachment := range normalized.Attachments {
		switch attachment.Kind {
		case harness.AttachmentImage:
			images = append(images, attachment.Path)
			lines = append(lines, fmt.Sprintf("[Attached image: %s]", attachment.Path))
		case harness.AttachmentFile:
			files = append(files, attachment.Path)
			lines = append(lines, fmt.Sprintf("[Attached file: %s]", attachment.Path))
		}
	}
	prompt = formatAttachmentPrompt(prompt, lines)

	req := RunRequest{
		MonitorTasks:  true,
		Provider:      ProviderPi,
		WorktreePath:  normalized.WorkspaceDir,
		Prompt:        prompt,
		Images:        images,
		Files:         files,
		Model:         legacyProviderModel(normalized.Model),
		Effort:        string(normalized.Effort),
		ServiceTier:   string(normalized.ServiceTier),
		Mode:          PermissionMode(normalized.PermissionMode),
		AddDirs:       append([]string(nil), normalized.AddDirs...),
		ThreadID:      normalized.ThreadID,
		ContextWindow: string(normalized.ContextWindow),
	}
	switch normalized.Session.Mode {
	case harness.SessionResume:
		req.SessionID = normalized.Session.Ref.ID
		req.RequireResume = normalized.Session.RequireExisting
	case harness.SessionFork:
		req.SessionID = normalized.Session.Ref.ID
		req.ForkSession = true
		req.RequireResume = normalized.Session.RequireExisting
	}
	if normalized.Handoff != nil {
		req.HandoffSnapshot = formatHandoffTurns(*normalized.Handoff)
	}
	if req.SessionID != "" && !req.ForkSession && req.SessionGoal == nil {
		a.mu.Lock()
		if goal, ok := a.goals[req.SessionID]; ok {
			copied := goal
			req.SessionGoal = &copied
		}
		a.mu.Unlock()
	}
	return req, nil
}

func piPermissionModeOptions() []harness.PermissionModeOption {
	return providerPermissionModeOptions(ProviderPi, map[PermissionMode]string{
		ModePiDefault: "Default",
	}, "")
}

func normalizePiPermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "pi-default", "default", "ask", "manual", "guarded", "auto", "build",
		"plan", "plan-only", "plan_only", "read-only", "readonly",
		"edit", "accept-edits", "acceptedits", "accept_edits", "workspace-write",
		"dontask", "dont-ask", "dont_ask",
		"bypass", "bypasspermissions", "bypass-permissions", "yolo", "allow-all", "allowall":
		value = string(ModePiDefault)
	}
	for _, option := range catalog.PermissionModes {
		if strings.ToLower(string(option.ID)) == value {
			return option.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}
