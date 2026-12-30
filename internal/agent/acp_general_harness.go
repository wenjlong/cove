package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"cove/internal/harness"
)

// acpGeneralOptions configures one ACP-family harness adapter. The per-provider
// files construct it with the identity, start hook, and test seams for their
// provider.
type acpGeneralOptions struct {
	runtime   *adapterRuntime
	provider  Provider
	synthetic SyntheticTurn
	// start matches the legacy Claude adapter seam for tests that inject a
	// process-free backend: func(ctx, binPath, req, onEvent).
	start func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	// startWithPool is used by production launches so pooled providers share the
	// runtime's ACP worker pool keyed by ThreadID.
	startWithPool func(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)

	fetchModels         func(ctx context.Context, workspaceDir string) []ModelChoice
	probeWorkspaceModes func(ctx context.Context, bin, cwd string) ([]PermissionOption, error)
	listNativeSessions  func(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error)
	exportNativeSession func(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error)
	sessionExists       func(ctx context.Context, sessionID, workspaceDir string) bool

	install func(a *acpGeneralAdapter)
}

var _ harness.Adapter = (*acpGeneralAdapter)(nil)

type acpGeneralAdapter struct {
	runtime       *adapterRuntime
	id            harness.ID
	provider      Provider
	caps          harness.Capabilities
	hub           *interactionHub
	synthetic     SyntheticTurn
	start         func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	startWithPool func(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)

	fetchModels         func(ctx context.Context, workspaceDir string) []ModelChoice
	probeWorkspaceModes func(ctx context.Context, bin, cwd string) ([]PermissionOption, error)
	listNativeSessions  func(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error)
	exportNativeSession func(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error)
	sessionExists       func(ctx context.Context, sessionID, workspaceDir string) bool

	mu sync.Mutex
	// commandsByWorktree mirrors the Claude adapter cache: keyed by workspace
	// directory, storing the full augmented catalog last emitted by a turn.
	commandsByWorktree map[string][]harness.Command
	knownSessions      map[string]struct{}
	sessionWorkspaces  map[string]string
	goals              map[string]harness.Goal
	// observedModes holds namespaced workspace modes reported by ACP sessions.
	observedModes map[string][]harness.PermissionModeOption
	lastModes     []harness.PermissionModeOption
	// probedModes caches a workspace-mode probe so Catalog does not respawn a CLI.
	probedModes map[string][]harness.PermissionModeOption
	// observedServiceTiers holds provider-advertised tiers (Hermes).
	observedServiceTiers map[string][]harness.ServiceTierOption
	lastServiceTiers     []harness.ServiceTierOption
	// observedContextWindows holds provider-advertised context windows.
	observedContextWindows map[string][]harness.ContextWindowOption
	lastContextWindows     []harness.ContextWindowOption
}

func newACPGeneralAdapter(opts acpGeneralOptions) *acpGeneralAdapter {
	rt := opts.runtime
	if rt == nil {
		rt = &adapterRuntime{resolveCLI: ResolveCLI}
	}
	provider := opts.provider
	caps := acpGeneralCapabilities(provider)
	a := &acpGeneralAdapter{
		runtime:                rt,
		id:                     harness.ID(provider),
		provider:               provider,
		caps:                   caps,
		hub:                    newInteractionHub(harness.ID(provider), caps),
		synthetic:              opts.synthetic,
		start:                  opts.start,
		startWithPool:          opts.startWithPool,
		fetchModels:            opts.fetchModels,
		probeWorkspaceModes:    opts.probeWorkspaceModes,
		listNativeSessions:     opts.listNativeSessions,
		exportNativeSession:    opts.exportNativeSession,
		sessionExists:          opts.sessionExists,
		commandsByWorktree:     make(map[string][]harness.Command),
		knownSessions:          make(map[string]struct{}),
		sessionWorkspaces:      make(map[string]string),
		goals:                  make(map[string]harness.Goal),
		observedModes:          make(map[string][]harness.PermissionModeOption),
		probedModes:            make(map[string][]harness.PermissionModeOption),
		observedServiceTiers:   make(map[string][]harness.ServiceTierOption),
		observedContextWindows: make(map[string][]harness.ContextWindowOption),
	}
	if a.startWithPool == nil {
		a.startWithPool = acpGeneralDefaultStart(provider)
	}
	if opts.install != nil {
		opts.install(a)
	}
	attachSyntheticRuntime(a.synthetic, a.id, a.hub)
	return a
}

func acpGeneralDefaultStart(provider Provider) func(context.Context, *acpSessionPool, string, RunRequest, func(Event)) (*RunHandle, error) {
	switch provider {
	case ProviderAntigravity:
		return func(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startAntigravityACPWithPool(ctx, pool, binPath, req, onEvent)
		}
	case ProviderOpenCode:
		return func(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startOpenCodeACPWithPool(ctx, pool, binPath, req, onEvent)
		}
	case ProviderHermes:
		return func(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startHermesACPWithPool(ctx, pool, binPath, req, onEvent)
		}
	case ProviderGrok:
		return func(ctx context.Context, _ *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startACP(ctx, binPath, grokACPConfig(req), req, onEvent)
		}
	}
	return nil
}

func acpGeneralCapabilities(provider Provider) harness.Capabilities {
	caps := harness.Capabilities{
		Sessions: harness.SessionCapabilities{
			Resume:                true,
			Fork:                  true,
			RequireExistingResume: true,
		},
		Controls: harness.RunControls{Steer: false, StopTask: false},
		Commands: harness.CommandCapabilities{Discovery: true},
		Interactions: harness.InteractionCapabilities{
			Approvals: true,
			Questions: true,
			OutOfBand: false,
		},
		NativeSessions: harness.NativeSessionCapabilities{List: true, Export: true},
		Inputs: harness.InputCapabilities{
			Images:        true,
			Files:         true,
			ExtraDirs:     provider == ProviderAntigravity,
			MCPServers:    true,
			Handoff:       true,
			Usage:         true,
			ContextWindow: false,
		},
	}
	if provider == ProviderGrok {
		caps.NativeSessions.List = false
	}
	return caps
}

func (a *acpGeneralAdapter) ID() harness.ID { return a.id }

func (a *acpGeneralAdapter) Aliases() []string {
	switch a.provider {
	case ProviderAntigravity:
		return []string{"agy"}
	case ProviderOpenCode:
		return []string{"open-code"}
	case ProviderHermes:
		return []string{"hermes-agent"}
	case ProviderGrok:
		return []string{"grok build"}
	}
	return nil
}

func (a *acpGeneralAdapter) Display() harness.Display {
	switch a.provider {
	case ProviderAntigravity:
		return harness.Display{Name: "Antigravity", Label: "Antigravity"}
	case ProviderOpenCode:
		return harness.Display{Name: "OpenCode", Label: "OpenCode"}
	case ProviderHermes:
		return harness.Display{Name: "Hermes", Label: "Hermes"}
	case ProviderGrok:
		return harness.Display{Name: "Grok Build", Label: "Grok Build"}
	}
	return harness.Display{Name: string(a.provider), Label: string(a.provider)}
}

func (a *acpGeneralAdapter) Capabilities() harness.Capabilities { return a.caps }

func (a *acpGeneralAdapter) Status(ctx context.Context) harness.Status {
	if ctx != nil && ctx.Err() != nil {
		return harness.Status{}
	}
	bin := BinaryName(a.provider)
	resolve := ResolveCLI
	if a.runtime != nil && a.runtime.resolveCLI != nil {
		resolve = a.runtime.resolveCLI
	}
	if path, err := resolve(bin); err == nil && path != "" {
		return harness.Status{Installed: true, Path: path}
	}
	if a.runtime != nil && a.runtime.probeWSL != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if status, ok := a.runtime.probeWSL(ctx)[a.provider]; ok && status.Installed {
			return harness.Status{Installed: true, Path: status.Path, InWSL: status.InWSL()}
		}
	}
	return harness.Status{}
}

// Close releases adapter-owned runtime resources when the registry shuts down.
func (a *acpGeneralAdapter) Close(ctx context.Context) error {
	if a.runtime != nil {
		return a.runtime.close()
	}
	return nil
}

func (a *acpGeneralAdapter) ReleaseThread(ctx context.Context, threadID string) {
	if recorder, ok := a.synthetic.(syntheticReleaseRecorder); ok {
		recorder.RecordSyntheticRelease(threadID)
	}
	if a.runtime != nil && a.runtime.runner != nil {
		a.runtime.runner.CloseThread(threadID)
	}
}

func (a *acpGeneralAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	return a.hub.resolve(ctx, ref, response)
}

func (a *acpGeneralAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return a.hub.subscribe(observer)
}

func (a *acpGeneralAdapter) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if !a.caps.Commands.Discovery {
		return nil, harness.ErrUnsupported
	}
	key := commandCacheKey(scope.WorkspaceDir)
	a.mu.Lock()
	defer a.mu.Unlock()
	if commands, ok := a.commandsByWorktree[key]; ok {
		return cloneCommands(commands), nil
	}
	return acpBuiltinCommands(a.provider), nil
}

func (a *acpGeneralAdapter) Catalog(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.Catalog{}, err
		}
	}
	catalog := harness.Catalog{
		PermissionModes: a.permissionModes(ctx, scope),
		Models:          a.modelOptions(ctx, scope.WorkspaceDir),
		ServiceTiers:    a.serviceTierOptions(ctx, scope.WorkspaceDir),
		ContextWindows:  a.contextWindowOptions(ctx, scope.WorkspaceDir),
		Goal:            a.goalSupport(scope),
	}
	return catalog, nil
}

func (a *acpGeneralAdapter) permissionModes(ctx context.Context, scope harness.CatalogScope) []harness.PermissionModeOption {
	switch a.provider {
	case ProviderAntigravity:
		return antigravityPermissionModeOptions()
	case ProviderOpenCode:
		return a.openCodePermissionModeOptions(ctx, scope)
	case ProviderHermes:
		return hermesPermissionModeOptions()
	case ProviderGrok:
		return grokPermissionModeOptions()
	}
	return nil
}

func (a *acpGeneralAdapter) modelOptions(ctx context.Context, workspaceDir string) []harness.ModelOption {
	return acpModelOptions(a.modelChoices(ctx, workspaceDir))
}

func (a *acpGeneralAdapter) modelChoices(ctx context.Context, workspaceDir string) []ModelChoice {
	if a.fetchModels != nil {
		return a.fetchModels(ctx, workspaceDir)
	}
	switch a.provider {
	case ProviderAntigravity:
		return a.defaultAntigravityModels(ctx)
	case ProviderOpenCode:
		return a.defaultOpenCodeModels(ctx, workspaceDir)
	case ProviderHermes:
		return defaultHermesModels()
	case ProviderGrok:
		return a.defaultGrokModels(ctx, workspaceDir)
	}
	return DefaultModels(a.provider)
}

func (a *acpGeneralAdapter) serviceTierOptions(ctx context.Context, workspaceDir string) []harness.ServiceTierOption {
	switch a.provider {
	case ProviderHermes:
		key := commandCacheKey(workspaceDir)
		a.mu.Lock()
		defer a.mu.Unlock()
		if tiers, ok := a.observedServiceTiers[key]; ok && len(tiers) > 0 {
			return cloneServiceTierOptions(tiers)
		}
		if key == "" && len(a.lastServiceTiers) > 0 {
			return cloneServiceTierOptions(a.lastServiceTiers)
		}
		return hermesDefaultServiceTiers()
	}
	return nil
}

func (a *acpGeneralAdapter) contextWindowOptions(ctx context.Context, workspaceDir string) []harness.ContextWindowOption {
	key := commandCacheKey(workspaceDir)
	a.mu.Lock()
	defer a.mu.Unlock()
	if windows, ok := a.observedContextWindows[key]; ok && len(windows) > 0 {
		return cloneContextWindowOptions(windows)
	}
	if key == "" && len(a.lastContextWindows) > 0 {
		return cloneContextWindowOptions(a.lastContextWindows)
	}
	return nil
}

func (a *acpGeneralAdapter) goalSupport(scope harness.CatalogScope) harness.GoalSupport {
	switch a.provider {
	case ProviderAntigravity:
		// Antigravity exposes no goal controls; it only advertises a goal command
		// when its session command catalog actually includes one.
		commands := a.commandsForWorkspace(scope.WorkspaceDir)
		for _, command := range commands {
			if command.Name == "goal" && normalizeCommandTrigger(command.Trigger) == "/" {
				return harness.GoalSupport{Command: "goal"}
			}
		}
		return harness.GoalSupport{}
	case ProviderOpenCode, ProviderHermes:
		return acpGoalSupportForControls(GoalControls(a.provider))
	case ProviderGrok:
		controls := GoalControls(ProviderGrok)
		support := acpGoalSupportForControls(controls)
		if scope.Session != nil && scope.Session.ID != "" {
			a.mu.Lock()
			_, hasGoal := a.goals[scope.Session.ID]
			a.mu.Unlock()
			if hasGoal {
				support.Controls = append(support.Controls, harness.GoalControl{
					Action:   "clear",
					LabelKey: "goal.clear",
					Command:  "/goal clear",
				})
			}
		}
		return support
	}
	return harness.GoalSupport{}
}

func acpGoalSupportForControls(controls []GoalControl) harness.GoalSupport {
	support := harness.GoalSupport{Command: "goal"}
	for _, control := range controls {
		support.Controls = append(support.Controls, harness.GoalControl{
			Action:   goalActionForCommand(control.Prompt),
			LabelKey: control.LabelKey,
			Command:  control.Prompt,
		})
	}
	return support
}

func (a *acpGeneralAdapter) commandsForWorkspace(workspaceDir string) []harness.Command {
	key := commandCacheKey(workspaceDir)
	a.mu.Lock()
	defer a.mu.Unlock()
	return cloneCommands(a.commandsByWorktree[key])
}

func (a *acpGeneralAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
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

	bin := BinaryName(a.provider)
	resolve := ResolveCLI
	if a.runtime != nil && a.runtime.resolveCLI != nil {
		resolve = a.runtime.resolveCLI
	}
	binPath, err := resolve(bin)
	var wslStatus *CLIStatus
	if err != nil && a.runtime != nil && a.runtime.probeWSL != nil {
		if status, ok := a.runtime.probeWSL(ctx)[a.provider]; ok && status.Installed {
			binPath = status.Path
			wslStatus = &status
			err = nil
		}
	}
	if err != nil {
		return nil, err
	}
	legacyReq := a.buildLegacyRunRequest(ctx, normalized)
	if wslStatus != nil && wslStatus.wsl != nil {
		legacyReq, err = wslStatus.wsl.linuxRequest(ctx, legacyReq)
		if err != nil {
			return nil, err
		}
	}
	var cleanup func()
	if strings.TrimSpace(legacyReq.HandoffSnapshot) != "" {
		cleanup, err = legacyReq.attachHandoffSnapshot()
		if err != nil {
			return nil, err
		}
	}
	var pool *acpSessionPool
	if a.runtime != nil && a.runtime.runner != nil {
		pool = a.runtime.runner.acpPool
	}
	start := func(ctx context.Context, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		wrapped := func(ev Event) {
			onEvent(a.adaptLegacyEvent(normalized, ev))
		}
		if a.start != nil {
			return a.start(ctx, binPath, req, wrapped)
		}
		if a.startWithPool == nil {
			return nil, errors.New("agent: ACP adapter has no start function")
		}
		return a.startWithPool(ctx, pool, binPath, req, wrapped)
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
		a.augmentCommands(),
		start,
		cleanup,
	)
}

func (a *acpGeneralAdapter) normalizeTurnRequest(ctx context.Context, req harness.TurnRequest) (harness.TurnRequest, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.TurnRequest{}, err
		}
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
		if err := a.validateSessionRef(normalized.Session.Ref); err != nil {
			return harness.TurnRequest{}, err
		}
		if normalized.Session.RequireExisting {
			if !a.caps.Sessions.RequireExistingResume {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
			if !a.sessionExistsFn(ctx, normalized.Session.Ref.ID, normalized.WorkspaceDir) {
				return harness.TurnRequest{}, harness.ErrSessionNotFound
			}
		}
	case harness.SessionFork:
		if !a.caps.Sessions.Fork {
			return harness.TurnRequest{}, harness.ErrUnsupported
		}
		if err := a.validateSessionRef(normalized.Session.Ref); err != nil {
			return harness.TurnRequest{}, err
		}
		if normalized.Session.RequireExisting {
			if !a.caps.Sessions.RequireExistingResume {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
			if !a.sessionExistsFn(ctx, normalized.Session.Ref.ID, normalized.WorkspaceDir) {
				return harness.TurnRequest{}, harness.ErrSessionNotFound
			}
		}
	default:
		return harness.TurnRequest{}, harness.ErrInvalidSession
	}

	if a.provider == ProviderOpenCode {
		if base, effort, ok := splitOpenCodeModelVariant(normalized.Model); ok {
			normalized.Model = base
			if normalized.Effort == "" {
				normalized.Effort = effort
			}
		}
	}
	needsCatalog := normalized.Model != "" || normalized.Effort != "" || normalized.PermissionMode != "" ||
		normalized.ServiceTier != "" || normalized.ContextWindow != ""
	if needsCatalog {
		scope := harness.CatalogScope{WorkspaceDir: normalized.WorkspaceDir}
		var catalog harness.Catalog
		var err error
		if normalized.Model != "" || normalized.Effort != "" {
			catalog, err = a.Catalog(ctx, scope)
		} else {
			catalog = harness.Catalog{
				PermissionModes: a.permissionModes(ctx, scope),
				ServiceTiers:    a.serviceTierOptions(ctx, normalized.WorkspaceDir),
				ContextWindows:  a.contextWindowOptions(ctx, normalized.WorkspaceDir),
			}
		}
		if err != nil {
			return harness.TurnRequest{}, err
		}
		if normalized.Model != "" {
			model, err := a.normalizeModel(ctx, normalized.Model, normalized.WorkspaceDir, catalog)
			if err != nil {
				return harness.TurnRequest{}, err
			}
			normalized.Model = model
		}
		if normalized.Effort != "" {
			effort, err := a.normalizeEffort(normalized.Effort, normalized.Model, catalog)
			if err != nil {
				return harness.TurnRequest{}, err
			}
			normalized.Effort = effort
		}
		if normalized.PermissionMode != "" {
			mode, err := a.normalizePermissionMode(normalized.PermissionMode, catalog)
			if err != nil {
				return harness.TurnRequest{}, err
			}
			normalized.PermissionMode = mode
		}
		if normalized.ServiceTier != "" {
			tier, err := a.normalizeServiceTier(ctx, normalized.ServiceTier, normalized.WorkspaceDir, catalog)
			if err != nil {
				return harness.TurnRequest{}, err
			}
			normalized.ServiceTier = tier
		}
		if normalized.ContextWindow != "" {
			window, err := normalizeContextWindowOption(normalized.ContextWindow, catalog)
			if err != nil {
				return harness.TurnRequest{}, err
			}
			normalized.ContextWindow = window
		}
	}
	return normalized, nil
}

func (a *acpGeneralAdapter) validateSessionRef(ref harness.SessionRef) error {
	if ref.Harness != a.id || strings.TrimSpace(ref.ID) == "" {
		return harness.ErrInvalidSession
	}
	return nil
}

func (a *acpGeneralAdapter) sessionExistsFn(ctx context.Context, sessionID, workspaceDir string) bool {
	if a.sessionExists != nil {
		return a.sessionExists(ctx, sessionID, workspaceDir)
	}
	return a.defaultSessionExists(ctx, sessionID, workspaceDir)
}

func (a *acpGeneralAdapter) normalizeModel(ctx context.Context, raw harness.ModelID, workspaceDir string, catalog harness.Catalog) (harness.ModelID, error) {
	switch a.provider {
	case ProviderAntigravity:
		return normalizeAntigravityModel(ctx, a, raw, workspaceDir, catalog)
	case ProviderOpenCode:
		return normalizeOpenCodeModel(ctx, a, raw, workspaceDir, catalog)
	case ProviderHermes:
		return normalizeHermesModel(ctx, a, raw, workspaceDir, catalog)
	case ProviderGrok:
		return normalizeGrokModel(ctx, a, raw, workspaceDir, catalog)
	}
	return normalizeModelOption(raw, catalog)
}

func (a *acpGeneralAdapter) normalizeEffort(raw harness.EffortID, model harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
	return normalizeEffortOption(raw, model, catalog)
}

func (a *acpGeneralAdapter) normalizePermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	switch a.provider {
	case ProviderAntigravity:
		return normalizeAntigravityPermissionMode(raw, catalog)
	case ProviderOpenCode:
		return normalizeOpenCodePermissionMode(raw, catalog)
	case ProviderHermes:
		return normalizeHermesPermissionMode(raw, catalog)
	case ProviderGrok:
		return normalizeGrokPermissionMode(raw, catalog)
	}
	return "", harness.ErrInvalidOption
}

func (a *acpGeneralAdapter) normalizeServiceTier(ctx context.Context, raw harness.ServiceTierID, workspaceDir string, catalog harness.Catalog) (harness.ServiceTierID, error) {
	switch a.provider {
	case ProviderHermes:
		return normalizeHermesServiceTier(raw, catalog)
	}
	return "", harness.ErrInvalidOption
}

func (a *acpGeneralAdapter) buildLegacyRunRequest(ctx context.Context, normalized harness.TurnRequest) RunRequest {
	commands, _ := a.DiscoverCommands(ctx, harness.CommandScope{WorkspaceDir: normalized.WorkspaceDir})
	prompt := expandClaudeSlashPrompt(normalized.Prompt, commands)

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
	legacyModel, legacyEffort := a.legacyModelEffort(ctx, normalized)

	req := RunRequest{
		MonitorTasks:  true,
		Provider:      a.provider,
		WorktreePath:  normalized.WorkspaceDir,
		Prompt:        prompt,
		Images:        images,
		Files:         files,
		Model:         legacyModel,
		Effort:        legacyEffort,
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
	if len(normalized.MCPServers) > 0 {
		req.MCPServers = make([]map[string]any, 0, len(normalized.MCPServers))
		for _, server := range normalized.MCPServers {
			req.MCPServers = append(req.MCPServers, map[string]any(server))
		}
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
	return req
}

func (a *acpGeneralAdapter) legacyModelEffort(ctx context.Context, normalized harness.TurnRequest) (string, string) {
	model := string(normalized.Model)
	effort := string(normalized.Effort)
	if model == "" {
		return "", effort
	}
	if model == "default" {
		return "", effort
	}
	if effort == "" {
		return model, ""
	}
	if a.provider != ProviderAntigravity && a.provider != ProviderOpenCode {
		return model, effort
	}
	for _, choice := range a.modelChoices(ctx, normalized.WorkspaceDir) {
		id := strings.TrimSpace(choice.ID)
		if id == "" {
			id = "default"
		}
		if !strings.EqualFold(id, model) {
			continue
		}
		if effort != "" {
			for _, ef := range choice.Efforts {
				if strings.EqualFold(strings.TrimSpace(ef.Level), effort) && strings.TrimSpace(ef.ModelID) != "" {
					return strings.TrimSpace(ef.ModelID), effort
				}
			}
		}
		break
	}
	return model, effort
}

func (a *acpGeneralAdapter) adaptLegacyEvent(normalized harness.TurnRequest, ev Event) Event {
	if ev.Kind == EventSessionConfig && ev.SessionConfig != nil {
		cfg := *ev.SessionConfig
		if a.provider == ProviderOpenCode {
			if cfg.Mode != "" {
				cfg.Mode = PermissionMode(encodeOpenCodePermissionID(string(cfg.Mode)))
			}
			if len(cfg.Modes) > 0 {
				cfg.Modes = WorkspacePermissions(ProviderOpenCode, cfg.Modes)
				a.recordObservedModes(normalized.WorkspaceDir, cfg.Modes)
			}
		}
		if a.provider == ProviderHermes && len(cfg.ServiceTiers) > 0 {
			tiers := make([]harness.ServiceTierOption, 0, len(cfg.ServiceTiers))
			for _, tier := range cfg.ServiceTiers {
				if strings.TrimSpace(tier.ID) == "" {
					continue
				}
				label := firstNonEmpty(tier.Name, tier.ID)
				tiers = append(tiers, harness.ServiceTierOption{
					ID:    harness.ServiceTierID(tier.ID),
					Label: label,
				})
			}
			a.recordObservedServiceTiers(normalized.WorkspaceDir, tiers)
		}
		ev.SessionConfig = &cfg
	}
	return ev
}

func (a *acpGeneralAdapter) observeHarnessEvent(workspaceDir string, ev harness.Event) {
	switch event := ev.(type) {
	case harness.SessionBound:
		if event.Session.ID == "" {
			return
		}
		a.mu.Lock()
		a.knownSessions[event.Session.ID] = struct{}{}
		if strings.TrimSpace(workspaceDir) != "" {
			a.sessionWorkspaces[event.Session.ID] = workspaceDir
		}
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
	case harness.SessionConfigChanged:
		if a.provider == ProviderOpenCode && len(event.PermissionModes) > 0 {
			a.recordHarnessObservedModes(workspaceDir, event.PermissionModes)
		}
	}
}

func (a *acpGeneralAdapter) recordObservedModes(workspaceDir string, modes []PermissionOption) {
	options := make([]harness.PermissionModeOption, 0, len(modes))
	for _, mode := range modes {
		if strings.TrimSpace(string(mode.ID)) == "" {
			continue
		}
		options = append(options, harness.PermissionModeOption{
			ID:                harness.PermissionModeID(mode.ID),
			LabelKey:          mode.LabelKey,
			Label:             firstNonEmpty(mode.Label, string(mode.ID)),
			DescriptionKey:    mode.DescKey,
			Description:       mode.Description,
			Danger:            mode.Danger,
			AutoApprovesTools: IsAutoApproveMode(a.provider, mode.ID),
			ReadOnly:          acpModeIsReadOnly(a.provider, harness.PermissionModeID(mode.ID)),
		})
	}
	a.recordHarnessObservedModes(workspaceDir, options)
}

func (a *acpGeneralAdapter) recordHarnessObservedModes(workspaceDir string, modes []harness.PermissionModeOption) {
	if len(modes) == 0 {
		return
	}
	stored := make([]harness.PermissionModeOption, 0, len(modes))
	for _, mode := range modes {
		if mode.ID == "" {
			continue
		}
		if a.provider == ProviderOpenCode {
			mode = encodeOpenCodeHarnessMode(a, mode)
		}
		stored = append(stored, mode)
	}
	if len(stored) == 0 {
		return
	}
	key := commandCacheKey(workspaceDir)
	a.mu.Lock()
	a.observedModes[key] = stored
	a.lastModes = stored
	a.mu.Unlock()
}

func encodeOpenCodeHarnessMode(a *acpGeneralAdapter, mode harness.PermissionModeOption) harness.PermissionModeOption {
	mode.ID = harness.PermissionModeID(encodeOpenCodePermissionID(string(mode.ID)))
	return withModeTraits(a, mode)
}

func encodeOpenCodePermissionID(id string) string {
	id = strings.TrimSpace(id)
	switch id {
	case string(ModeOpenCodeBuild), string(ModeOpenCodePlan), string(ModeOpenCodeAllowAll):
		return id
	}
	if strings.HasPrefix(id, openCodeAgentPrefix) || strings.HasPrefix(id, openCodeAutoPrefix) ||
		strings.HasPrefix(id, "opencode:") || strings.HasPrefix(id, "opencode-auto:") {
		return id
	}
	if id == "build" || id == "plan" {
		return id
	}
	return openCodeAgentPrefix + id
}

func withModeTraits(a *acpGeneralAdapter, mode harness.PermissionModeOption) harness.PermissionModeOption {
	mode.AutoApprovesTools = IsAutoApproveMode(a.provider, PermissionMode(mode.ID))
	mode.ReadOnly = acpModeIsReadOnly(a.provider, mode.ID)
	if mode.Label == "" {
		mode.Label = string(mode.ID)
	}
	return mode
}

func acpModeIsReadOnly(provider Provider, id harness.PermissionModeID) bool {
	switch provider {
	case ProviderAntigravity:
		return id == harness.PermissionModeID(ModeAgyPlan)
	case ProviderOpenCode:
		_, allow := OpenCodeSelection(PermissionMode(id))
		return !allow && strings.EqualFold(string(id), string(ModeOpenCodePlan))
	case ProviderHermes:
		return false
	case ProviderGrok:
		return false
	}
	return false
}

func (a *acpGeneralAdapter) recordObservedServiceTiers(workspaceDir string, tiers []harness.ServiceTierOption) {
	stored := make([]harness.ServiceTierOption, 0, len(tiers))
	for _, tier := range tiers {
		if tier.ID == "" {
			continue
		}
		if tier.Label == "" {
			tier.Label = string(tier.ID)
		}
		stored = append(stored, tier)
	}
	if len(stored) == 0 {
		return
	}
	key := commandCacheKey(workspaceDir)
	a.mu.Lock()
	a.observedServiceTiers[key] = stored
	a.lastServiceTiers = stored
	a.mu.Unlock()
}

func (a *acpGeneralAdapter) recordObservedContextWindows(workspaceDir string, windows []harness.ContextWindowOption) {
	stored := make([]harness.ContextWindowOption, 0, len(windows))
	for _, window := range windows {
		if window.ID == "" {
			continue
		}
		if window.Label == "" {
			window.Label = string(window.ID)
		}
		stored = append(stored, window)
	}
	if len(stored) == 0 {
		return
	}
	key := commandCacheKey(workspaceDir)
	a.mu.Lock()
	a.observedContextWindows[key] = stored
	a.lastContextWindows = stored
	a.mu.Unlock()
}

func (a *acpGeneralAdapter) augmentCommands() func([]harness.Command) []harness.Command {
	provider := a.provider
	return func(commands []harness.Command) []harness.Command {
		return acpAugmentCommands(provider, commands)
	}
}

func acpBuiltinCommands(provider Provider) []harness.Command {
	return acpAugmentCommands(provider, nil)
}

func acpAugmentCommands(provider Provider, commands []harness.Command) []harness.Command {
	seen := map[string]bool{}
	out := make([]harness.Command, 0, len(commands)+1)
	add := func(command harness.Command) {
		command.Trigger = normalizeCommandTrigger(command.Trigger)
		command.Name = strings.TrimSpace(command.Name)
		command.Name = strings.TrimPrefix(command.Name, command.Trigger)
		if command.Name == "" {
			return
		}
		key := strings.ToLower(command.Trigger) + "\x00" + strings.ToLower(command.Name)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, command)
	}
	for _, command := range commands {
		command.Trigger = normalizeCommandTrigger(command.Trigger)
		if command.Builtin == "" && command.Trigger == "/" && IsGoalCommand(provider, "/"+command.Name) {
			command.Builtin = "goal"
		}
		add(command)
	}
	add(harness.Command{Name: "review", Trigger: "/", Builtin: "review"})
	return out
}

func (a *acpGeneralAdapter) ListNativeSessions(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if !a.caps.NativeSessions.List {
		return nil, harness.ErrUnsupported
	}
	if a.listNativeSessions != nil {
		return a.listNativeSessions(ctx, q)
	}
	return a.defaultListNativeSessions(ctx, q)
}

func (a *acpGeneralAdapter) ExportSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.SessionTranscript{}, err
		}
	}
	if !a.caps.NativeSessions.Export {
		return harness.SessionTranscript{}, harness.ErrUnsupported
	}
	if ref.Harness != a.id || strings.TrimSpace(ref.ID) == "" || strings.ContainsAny(ref.ID, `/\`) {
		return harness.SessionTranscript{}, harness.ErrInvalidSession
	}
	if a.exportNativeSession != nil {
		transcript, err := a.exportNativeSession(ctx, ref)
		if err == nil {
			a.rememberSession(ref.ID, a.sessionWorkspace(ref.ID))
		}
		return transcript, err
	}
	return a.defaultExportNativeSession(ctx, ref)
}

func acpModelOptions(choices []ModelChoice) []harness.ModelOption {
	out := make([]harness.ModelOption, 0, len(choices))
	seen := map[harness.ModelID]bool{}
	for _, choice := range choices {
		id := strings.TrimSpace(choice.ID)
		if id == "" {
			id = "default"
		}
		modelID := harness.ModelID(id)
		if seen[modelID] {
			continue
		}
		seen[modelID] = true
		label := strings.TrimSpace(choice.Label)
		if label == "" {
			label = id
		}
		efforts := make([]harness.EffortOption, 0, len(choice.Efforts))
		seenEfforts := map[harness.EffortID]bool{}
		for _, effort := range choice.Efforts {
			level := strings.TrimSpace(effort.Level)
			if level == "" {
				continue
			}
			effortID := harness.EffortID(level)
			if seenEfforts[effortID] {
				continue
			}
			seenEfforts[effortID] = true
			effortLabel := strings.TrimSpace(effort.Label)
			if effortLabel == "" {
				effortLabel = EffortDisplayLabel(level)
			}
			efforts = append(efforts, harness.EffortOption{ID: effortID, Label: effortLabel})
		}
		defaultEffort := harness.EffortID(strings.TrimSpace(choice.DefaultEffort))
		if defaultEffort != "" {
			found := false
			for _, effort := range efforts {
				if effort.ID == defaultEffort {
					found = true
					break
				}
			}
			if !found {
				defaultEffort = ""
			}
		}
		out = append(out, harness.ModelOption{
			ID:            modelID,
			Label:         label,
			DefaultEffort: defaultEffort,
			Efforts:       efforts,
		})
	}
	return out
}

func normalizeModelOption(raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", nil
	}
	for _, model := range catalog.Models {
		if strings.EqualFold(string(model.ID), value) {
			return model.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeEffortOption(raw harness.EffortID, modelID harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "extra-high", "extra_high", "extrahigh", "x-high":
		value = "xhigh"
	case "ultra":
		value = "max"
	}
	for _, model := range catalog.Models {
		if modelID != "" && !strings.EqualFold(string(model.ID), string(modelID)) {
			continue
		}
		for _, effort := range model.Efforts {
			if strings.EqualFold(string(effort.ID), value) {
				return effort.ID, nil
			}
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeContextWindowOption(raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	for _, window := range catalog.ContextWindows {
		if strings.ToLower(string(window.ID)) == value {
			return window.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizePermissionModeAgainstCatalog(raw harness.PermissionModeID, catalog harness.Catalog, aliases map[string]string) (harness.PermissionModeID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	// Exact catalog match (case-insensitive) always wins.
	for _, option := range catalog.PermissionModes {
		if strings.EqualFold(string(option.ID), value) {
			return option.ID, nil
		}
	}
	if aliases != nil {
		if mapped, ok := aliases[value]; ok {
			for _, option := range catalog.PermissionModes {
				if strings.EqualFold(string(option.ID), mapped) {
					return option.ID, nil
				}
			}
		}
	}
	return "", harness.ErrInvalidOption
}

func cloneServiceTierOptions(tiers []harness.ServiceTierOption) []harness.ServiceTierOption {
	return append([]harness.ServiceTierOption(nil), tiers...)
}

func cloneContextWindowOptions(windows []harness.ContextWindowOption) []harness.ContextWindowOption {
	return append([]harness.ContextWindowOption(nil), windows...)
}

func permissionOptionToHarness(choice PermissionOption, provider Provider, defaultMode PermissionMode) harness.PermissionModeOption {
	label := strings.TrimSpace(choice.Label)
	if label == "" && choice.LabelKey != "" {
		label = localizedEnglish(choice.LabelKey)
	}
	if label == "" {
		label = string(choice.ID)
	}
	description := strings.TrimSpace(choice.Description)
	if description == "" && choice.DescKey != "" {
		description = localizedEnglish(choice.DescKey)
	}
	return harness.PermissionModeOption{
		ID:                harness.PermissionModeID(choice.ID),
		LabelKey:          choice.LabelKey,
		Label:             label,
		DescriptionKey:    choice.DescKey,
		Description:       description,
		Danger:            choice.Danger,
		Default:           choice.ID == defaultMode,
		AutoApprovesTools: IsAutoApproveMode(provider, choice.ID),
		ReadOnly:          acpModeIsReadOnly(provider, harness.PermissionModeID(choice.ID)),
	}
}

func localizedEnglish(key string) string {
	switch key {
	case "perm.agy.auto":
		return "Auto"
	case "perm.agy.autoDesc":
		return "Autonomous execution across edits and commands."
	case "perm.agy.acceptEdits":
		return "Accept Edits"
	case "perm.agy.acceptEditsDesc":
		return "Auto-accept file edits while guarding sensitive actions."
	case "perm.agy.plan":
		return "Plan"
	case "perm.agy.planDesc":
		return "Read-only planning mode without editing the repository."
	case "perm.agy.bypass":
		return "Skip Permissions"
	case "perm.agy.bypassDesc":
		return "Auto-approve all tool permission requests without prompting."
	case "perm.opencode.build":
		return "Build"
	case "perm.opencode.buildDesc":
		return "Standard coding agent with edits and shell commands per your OpenCode rules."
	case "perm.opencode.plan":
		return "Plan"
	case "perm.opencode.planDesc":
		return "Read-only planning mode without editing files in the repository."
	case "perm.opencode.allowAll":
		return "Allow All"
	case "perm.opencode.allowAllDesc":
		return "Auto-approve all tool permissions via OPENCODE_PERMISSION without prompting."
	case "perm.hermes.acceptEdits":
		return "Accept Edits"
	case "perm.hermes.acceptEditsDesc":
		return "Auto-approve workspace file edits while prompting for sensitive paths and risky commands."
	case "perm.hermes.default":
		return "Ask (Default)"
	case "perm.hermes.defaultDesc":
		return "Prompt for approval before file edits and dangerous terminal commands."
	case "perm.hermes.dontAsk":
		return "Don't Ask"
	case "perm.hermes.dontAskDesc":
		return "Auto-approve non-sensitive edits and commands for the duration of the session."
	case "perm.hermes.yolo":
		return "YOLO (Bypass)"
	case "perm.hermes.yoloDesc":
		return "Bypass command approval prompts via HERMES_YOLO_MODE=1 for trusted worktrees."
	case "perm.grok.default":
		return "Default (CLI)"
	case "perm.grok.defaultDesc":
		return "Use the permission rules configured in Grok Build."
	case "speed.standard":
		return "Standard"
	case "speed.fast":
		return "Fast"
	case "speed.ultrafast":
		return "Ultrafast"
	case "speed.auto":
		return "Auto"
	case "speed.cold":
		return "Cold"
	}
	return key
}

// resolveAdapterBinary returns the resolved path for a provider binary through
// the adapter runtime.
func (a *acpGeneralAdapter) resolveAdapterBinary() (string, error) {
	bin := BinaryName(a.provider)
	resolve := ResolveCLI
	if a.runtime != nil && a.runtime.resolveCLI != nil {
		resolve = a.runtime.resolveCLI
	}
	return resolve(bin)
}

func (a *acpGeneralAdapter) binPathIfExists() string {
	path, err := a.resolveAdapterBinary()
	if err != nil || strings.TrimSpace(path) == "" {
		return ""
	}
	if st, err := os.Stat(path); err != nil || st.IsDir() {
		return ""
	}
	return path
}

func (a *acpGeneralAdapter) sessionWorkspace(sessionID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessionWorkspaces[sessionID]
}

func (a *acpGeneralAdapter) rememberSession(sessionID, workspaceDir string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	a.mu.Lock()
	a.knownSessions[sessionID] = struct{}{}
	if strings.TrimSpace(workspaceDir) != "" {
		a.sessionWorkspaces[sessionID] = workspaceDir
	}
	a.mu.Unlock()
}

// defaultSessionExists checks adapter-observed sessions, native local storage,
// and an injected probe. Strict resume must never silently start fresh.
func (a *acpGeneralAdapter) defaultSessionExists(ctx context.Context, sessionID, workspaceDir string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	a.mu.Lock()
	_, known := a.knownSessions[sessionID]
	a.mu.Unlock()
	if known {
		return true
	}
	if SupportsLocalSessions(a.provider) {
		if ctx == nil {
			ctx = context.Background()
		}
		if sessions, err := ListLocalSessions(ctx, a.provider); err == nil {
			for _, session := range sessions {
				if session.ID != sessionID {
					continue
				}
				if strings.TrimSpace(workspaceDir) == "" || strings.TrimSpace(session.Dir) == "" || sameWorkspaceDir(session.Dir, workspaceDir) {
					return true
				}
			}
		}
	}
	return false
}

func (a *acpGeneralAdapter) defaultListNativeSessions(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error) {
	if !SupportsLocalSessions(a.provider) {
		return nil, harness.ErrUnsupported
	}
	runCtx := ctx
	if runCtx == nil {
		runCtx = context.Background()
	}
	sessions, err := ListLocalSessions(runCtx, a.provider)
	if err != nil {
		return nil, err
	}
	out := make([]harness.NativeSessionSummary, 0, len(sessions))
	queryDir := strings.TrimSpace(q.WorkspaceDir)
	for _, session := range sessions {
		if session.ID == "" {
			continue
		}
		if queryDir != "" {
			if strings.TrimSpace(session.Dir) != "" && !sameWorkspaceDir(session.Dir, queryDir) {
				continue
			}
			if strings.TrimSpace(session.Dir) == "" && !sameWorkspaceDir(a.sessionWorkspace(session.ID), queryDir) {
				continue
			}
		}
		if !q.Since.IsZero() && session.Updated.Before(q.Since) {
			continue
		}
		workspace := session.Dir
		if queryDir != "" {
			workspace = queryDir
		}
		out = append(out, harness.NativeSessionSummary{
			Ref:          harness.SessionRef{Harness: a.id, ID: session.ID},
			Title:        session.Title,
			WorkspaceDir: workspace,
			UpdatedAt:    session.Updated,
		})
	}
	return out, nil
}

func (a *acpGeneralAdapter) defaultExportNativeSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
	runCtx := ctx
	if runCtx == nil {
		runCtx = context.Background()
	}
	if SupportsLocalSessions(a.provider) {
		sessions, err := ListLocalSessions(runCtx, a.provider)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			// Continue to fallbacks below if listing was unavailable.
		}
		for _, session := range sessions {
			if session.ID != ref.ID {
				continue
			}
			legacy, loadErr := session.Load(runCtx)
			if loadErr != nil {
				if os.IsNotExist(loadErr) {
					return harness.SessionTranscript{}, harness.ErrSessionNotFound
				}
				return harness.SessionTranscript{}, loadErr
			}
			if len(legacy.Turns) == 0 && strings.TrimSpace(legacy.Title) == "" {
				return harness.SessionTranscript{}, harness.ErrSessionNotFound
			}
			tr := legacyTranscriptToHarness(ref, legacy)
			a.rememberSession(ref.ID, session.Dir)
			return tr, nil
		}
	}
	// Antigravity falls back to its transcript lookup; ACP replay providers
	// (Grok) load through session/load. Both use the current binary/workspace.
	workspace := a.sessionWorkspace(ref.ID)
	if a.provider == ProviderAntigravity && workspace == "" {
		workspace = ""
	}
	legacy, err := LoadSessionTranscript(runCtx, SessionHistoryRequest{
		Provider:     a.provider,
		WorktreePath: workspace,
		SessionID:    ref.ID,
		CLI:          a.currentCLIStatus(),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return harness.SessionTranscript{}, err
		}
		return harness.SessionTranscript{}, harness.ErrSessionNotFound
	}
	if len(legacy.Turns) == 0 {
		return harness.SessionTranscript{}, harness.ErrSessionNotFound
	}
	title := legacy.Title
	if strings.TrimSpace(title) == "" {
		for _, turn := range legacy.Turns {
			if turn.IsUser && strings.TrimSpace(turn.Text) != "" {
				title = sessionPreviewTitle(turn.Text)
				break
			}
		}
	}
	legacy.Title = title
	a.rememberSession(ref.ID, workspace)
	return legacyTranscriptToHarness(ref, legacy), nil
}

func (a *acpGeneralAdapter) currentCLIStatus() CLIStatus {
	path, err := a.resolveAdapterBinary()
	if err != nil || path == "" {
		return CLIStatus{}
	}
	return CLIStatus{Provider: a.provider, Binary: BinaryName(a.provider), Installed: true, Path: path}
}

func legacyTranscriptToHarness(ref harness.SessionRef, legacy SessionTranscript) harness.SessionTranscript {
	title := legacy.Title
	if strings.TrimSpace(title) == "" {
		for _, turn := range legacy.Turns {
			if turn.IsUser && strings.TrimSpace(turn.Text) != "" {
				title = sessionPreviewTitle(turn.Text)
				break
			}
		}
	}
	turns := make([]harness.SessionTurn, 0, len(legacy.Turns))
	for _, turn := range legacy.Turns {
		converted := harness.SessionTurn{
			IsUser:    turn.IsUser,
			Text:      turn.Text,
			Reasoning: append([]string(nil), turn.Thinking...),
			Tools:     append([]harness.SessionToolCall(nil), turn.Tools...),
		}
		if turn.Usage != nil {
			usage := *turn.Usage
			converted.Usage = &usage
		}
		turns = append(turns, converted)
	}
	return harness.SessionTranscript{Ref: ref, Title: title, Turns: turns}
}

// timeoutContext helpers for provider probes.
func withProbeTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, 10*time.Second)
}
