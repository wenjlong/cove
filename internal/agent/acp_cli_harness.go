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

const acpCLICatalogCacheTTL = 2 * time.Minute

type acpCLIModelsCacheEntry struct {
	choices   []ModelChoice
	expiresAt time.Time
}

type acpCLIModesCacheEntry struct {
	modes     []PermissionOption
	expiresAt time.Time
}

// acpCLIAdapterSpec describes one CLI-configured ACP Harness. The seven
// providers in this family share the ACP transport and pooling implementation
// but register as distinct Harness Adapters with their own identity, catalogs,
// capabilities, and launch modes.
type acpCLIAdapterSpec struct {
	provider Provider
	aliases  []string
	display  harness.Display
}

var acpCLIAdapterSpecs = []acpCLIAdapterSpec{
	{provider: ProviderKiro, aliases: []string{"kiro-cli", "kiro cli"}, display: harness.Display{Name: "Kiro", Label: "Kiro"}},
	{provider: ProviderCline, aliases: []string{"cline-cli", "cline cli"}, display: harness.Display{Name: "Cline", Label: "Cline"}},
	{provider: ProviderOhMyPi, aliases: []string{"oh-my-pi", "oh my pi", "omp"}, display: harness.Display{Name: "Oh My Pi", Label: "Oh My Pi"}},
	{provider: ProviderQwen, aliases: []string{"qwen code", "qwen-code", "qwencode"}, display: harness.Display{Name: "Qwen Code", Label: "Qwen Code"}},
	{provider: ProviderCodeBuddy, aliases: []string{"codebuddy-code", "cbc"}, display: harness.Display{Name: "CodeBuddy", Label: "CodeBuddy"}},
	{provider: ProviderCursor, aliases: []string{"cursor-agent", "cursor agent"}, display: harness.Display{Name: "Cursor Agent", Label: "Cursor Agent"}},
	{provider: ProviderCopilot, aliases: []string{"github copilot", "github copilot cli", "github-copilot"}, display: harness.Display{Name: "GitHub Copilot CLI", Label: "GitHub Copilot CLI"}},
}

func init() {
	for _, spec := range acpCLIAdapterSpecs {
		spec := spec
		registerHarnessAdapter(harness.ID(spec.provider), func(rt *adapterRuntime) harness.Adapter {
			return newACPLIAdapter(spec, acpCLIAdapterOptions{runtime: rt})
		})
	}
}

func acpCLIAdapterSpecFor(provider Provider) acpCLIAdapterSpec {
	for _, spec := range acpCLIAdapterSpecs {
		if spec.provider == provider {
			return spec
		}
	}
	panic(fmt.Sprintf("agent: unknown ACP CLI adapter provider %q", provider))
}

func newACPCLIAdapterFor(provider Provider, opts acpCLIAdapterOptions) *acpCLIAdapter {
	return newACPLIAdapter(acpCLIAdapterSpecFor(provider), opts)
}

// acpCLIStartFunc is injectable for focused tests. Production adapters resolve
// the CLI, apply WSL path/environment rewrites, and call startACPWithPool.
type acpCLIStartFunc func(ctx context.Context, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error)

type acpCLIAdapterOptions struct {
	runtime   *adapterRuntime
	synthetic SyntheticTurn
	start     acpCLIStartFunc
	// fetchModels overrides workspace model discovery when set. The synthetic
	// conformance fixture sets it so catalog/legacy normalization stays
	// deterministic without spawning a CLI.
	fetchModels func(ctx context.Context, workspaceDir string) ([]ModelChoice, error)
	// fetchModes overrides workspace-mode discovery for providers that use
	// server-supplied workspace modes.
	fetchModes func(ctx context.Context, workspaceDir string) ([]PermissionOption, error)
	// loadTranscript overrides read-only ACP session/load replay for tests.
	loadTranscript func(ctx context.Context, req SessionHistoryRequest) (SessionTranscript, error)
}

var _ harness.Adapter = (*acpCLIAdapter)(nil)

type acpCLIAdapter struct {
	runtime  *adapterRuntime
	spec     acpCLIAdapterSpec
	id       harness.ID
	provider Provider
	caps     harness.Capabilities
	hub      *interactionHub

	synthetic      SyntheticTurn
	start          acpCLIStartFunc
	fetchModels    func(ctx context.Context, workspaceDir string) ([]ModelChoice, error)
	fetchModes     func(ctx context.Context, workspaceDir string) ([]PermissionOption, error)
	loadTranscript func(ctx context.Context, req SessionHistoryRequest) (SessionTranscript, error)

	mu                 sync.Mutex
	commandsByWorktree map[string][]harness.Command
	knownSessions      map[string]struct{}
	sessionWorkspaces  map[string]string
	goals              map[string]harness.Goal

	catalogMu  sync.Mutex
	modelCache map[string]acpCLIModelsCacheEntry
	modeCache  map[string]acpCLIModesCacheEntry
}

func newACPLIAdapter(spec acpCLIAdapterSpec, opts acpCLIAdapterOptions) *acpCLIAdapter {
	rt := opts.runtime
	if rt == nil {
		rt = &adapterRuntime{resolveCLI: ResolveCLI}
	}
	id := harness.ID(spec.provider)
	caps := acpCLICapabilities(spec.provider)
	a := &acpCLIAdapter{
		runtime:            rt,
		spec:               spec,
		id:                 id,
		provider:           spec.provider,
		caps:               caps,
		hub:                newInteractionHub(id, caps),
		synthetic:          opts.synthetic,
		start:              opts.start,
		fetchModels:        opts.fetchModels,
		fetchModes:         opts.fetchModes,
		loadTranscript:     opts.loadTranscript,
		commandsByWorktree: make(map[string][]harness.Command),
		knownSessions:      make(map[string]struct{}),
		sessionWorkspaces:  make(map[string]string),
		goals:              make(map[string]harness.Goal),
		modelCache:         make(map[string]acpCLIModelsCacheEntry),
		modeCache:          make(map[string]acpCLIModesCacheEntry),
	}
	if a.start == nil {
		a.start = a.defaultStart
	}
	if a.fetchModels == nil && a.synthetic == nil {
		a.fetchModels = a.cachedProbeWorkspaceModels
	}
	if a.fetchModes == nil && a.synthetic == nil && UsesWorkspaceModes(a.provider) {
		a.fetchModes = a.cachedProbeWorkspaceModes
	}
	if a.loadTranscript == nil {
		a.loadTranscript = LoadSessionTranscript
	}
	attachSyntheticRuntime(a.synthetic, a.id, a.hub)
	return a
}

func acpCLICapabilities(provider Provider) harness.Capabilities {
	return harness.Capabilities{
		Sessions: harness.SessionCapabilities{
			Resume:                true,
			Fork:                  true,
			RequireExistingResume: true,
		},
		Controls: harness.RunControls{
			// Only Oh My Pi advertises _session/steering support.
			Steer:    provider == ProviderOhMyPi,
			StopTask: false,
		},
		Commands: harness.CommandCapabilities{Discovery: true},
		Interactions: harness.InteractionCapabilities{
			Approvals: true,
			Questions: true,
			OutOfBand: false,
		},
		NativeSessions: harness.NativeSessionCapabilities{
			List:   false,
			Export: true, // read-only ACP session/load replay
		},
		Inputs: harness.InputCapabilities{
			Images:        true,
			Files:         true,
			ExtraDirs:     false,
			MCPServers:    true,
			Handoff:       true,
			Usage:         true,
			ContextWindow: provider == ProviderCodeBuddy,
		},
	}
}

func (a *acpCLIAdapter) defaultStart(ctx context.Context, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	if cli.InWSL() {
		var err error
		req, err = cli.wsl.linuxRequest(ctx, req)
		if err != nil {
			return nil, err
		}
	}
	cfg := acpCLIConfigWithEvents(req, onEvent)
	var pool *acpSessionPool
	if a.runtime != nil && a.runtime.runner != nil {
		pool = a.runtime.runner.acpPool
	}
	return startACPWithPool(ctx, pool, cli.Path, cfg, req, onEvent)
}

func (a *acpCLIAdapter) ID() harness.ID { return a.id }
func (a *acpCLIAdapter) Aliases() []string {
	return append([]string(nil), a.spec.aliases...)
}
func (a *acpCLIAdapter) Display() harness.Display { return a.spec.display }
func (a *acpCLIAdapter) Capabilities() harness.Capabilities {
	return a.caps
}

func (a *acpCLIAdapter) resolveBin() (string, error) {
	bin := BinaryName(a.provider)
	resolve := ResolveCLI
	if a.runtime != nil && a.runtime.resolveCLI != nil {
		resolve = a.runtime.resolveCLI
	}
	path, err := resolve(bin)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("%s: empty executable path", bin)
	}
	return path, nil
}

func (a *acpCLIAdapter) resolveStatus(ctx context.Context) (CLIStatus, error) {
	bin := BinaryName(a.provider)
	path, err := a.resolveBin()
	if err == nil {
		return CLIStatus{Provider: a.provider, Binary: bin, Installed: true, Path: path}, nil
	}
	if a.runtime != nil && a.runtime.probeWSL != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if status, ok := a.runtime.probeWSL(ctx)[a.provider]; ok && status.Installed {
			return status, nil
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return CLIStatus{}, ctx.Err()
	}
	return CLIStatus{}, err
}

func (a *acpCLIAdapter) Status(ctx context.Context) harness.Status {
	if ctx != nil && ctx.Err() != nil {
		return harness.Status{}
	}
	status, err := a.resolveStatus(ctx)
	if err != nil || !status.Installed {
		return harness.Status{}
	}
	return harness.Status{Installed: true, Path: status.Path, InWSL: status.InWSL()}
}

func (a *acpCLIAdapter) Close(ctx context.Context) error {
	if a.runtime != nil {
		return a.runtime.close()
	}
	return nil
}

func (a *acpCLIAdapter) ReleaseThread(ctx context.Context, threadID string) {
	if recorder, ok := a.synthetic.(syntheticReleaseRecorder); ok {
		recorder.RecordSyntheticRelease(threadID)
	}
	if a.runtime != nil && a.runtime.runner != nil {
		a.runtime.runner.CloseThread(threadID)
	}
}

func (a *acpCLIAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	return a.hub.resolve(ctx, ref, response)
}

func (a *acpCLIAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return a.hub.subscribe(observer)
}

func (a *acpCLIAdapter) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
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
	return a.builtinCommands(), nil
}

func (a *acpCLIAdapter) builtinCommands() []harness.Command {
	return []harness.Command{{Name: "review", Trigger: "/", Builtin: "review"}}
}

func (a *acpCLIAdapter) augmentCommands(commands []harness.Command) []harness.Command {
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
		command.Name = strings.TrimSpace(command.Name)
		if command.Builtin == "" && IsGoalCommand(a.provider, "/"+strings.TrimPrefix(command.Name, command.Trigger)) {
			command.Builtin = "goal"
		}
		add(command)
	}
	add(harness.Command{Name: "review", Trigger: "/", Builtin: "review"})
	return out
}

func (a *acpCLIAdapter) Catalog(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return harness.Catalog{}, err
		}
	}
	return a.catalog(ctx, scope.WorkspaceDir), nil
}

func (a *acpCLIAdapter) catalog(ctx context.Context, workspaceDir string) harness.Catalog {
	return harness.Catalog{
		PermissionModes: a.permissionModes(ctx, workspaceDir),
		Models:          a.modelOptions(ctx, workspaceDir),
		ContextWindows:  acpCLIContextWindowOptions(a.provider),
		Goal:            a.goalSupport(workspaceDir),
	}
}

func acpCLIContextWindowOptions(provider Provider) []harness.ContextWindowOption {
	if provider != ProviderCodeBuddy {
		return nil
	}
	return []harness.ContextWindowOption{
		{ID: "200000", Label: "200K"},
		{ID: "1000000", Label: "1M"},
	}
}

func (a *acpCLIAdapter) goalSupport(workspaceDir string) harness.GoalSupport {
	controls := GoalControls(a.provider)
	if len(controls) == 0 {
		return harness.GoalSupport{}
	}
	support := harness.GoalSupport{}
	for _, control := range controls {
		support.Controls = append(support.Controls, harness.GoalControl{
			Action:   goalActionForCommand(control.Prompt),
			LabelKey: control.LabelKey,
			Command:  control.Prompt,
		})
	}
	support.Command = a.goalCommand(workspaceDir)
	return support
}

func (a *acpCLIAdapter) goalCommand(workspaceDir string) string {
	a.mu.Lock()
	cached := cloneCommands(a.commandsByWorktree[commandCacheKey(workspaceDir)])
	a.mu.Unlock()
	if len(cached) > 0 {
		legacy := make([]SlashCommand, 0, len(cached))
		for _, command := range cached {
			legacy = append(legacy, SlashCommand{Name: command.Name})
		}
		if command := GoalCommand(a.provider, legacy); command != "" {
			return command
		}
	}
	if a.provider == ProviderCopilot {
		return "autopilot"
	}
	return "goal"
}

func (a *acpCLIAdapter) probeWorkspaceModels(ctx context.Context, workspaceDir string) ([]ModelChoice, error) {
	if !UsesWorkspaceModels(a.provider) || strings.TrimSpace(workspaceDir) == "" {
		return nil, nil
	}
	binPath, err := a.resolveBin()
	if err != nil {
		return nil, err
	}
	return FetchWorkspaceModels(ctx, a.provider, binPath, workspaceDir)
}

func (a *acpCLIAdapter) probeWorkspaceModes(ctx context.Context, workspaceDir string) ([]PermissionOption, error) {
	if !UsesWorkspaceModes(a.provider) || strings.TrimSpace(workspaceDir) == "" {
		return nil, nil
	}
	binPath, err := a.resolveBin()
	if err != nil {
		return nil, err
	}
	return FetchWorkspaceModes(ctx, a.provider, binPath, workspaceDir)
}

func (a *acpCLIAdapter) cachedProbeWorkspaceModels(ctx context.Context, workspaceDir string) ([]ModelChoice, error) {
	key := strings.TrimSpace(workspaceDir)
	now := time.Now()
	a.catalogMu.Lock()
	if entry, ok := a.modelCache[key]; ok && now.Before(entry.expiresAt) {
		choices := append([]ModelChoice(nil), entry.choices...)
		a.catalogMu.Unlock()
		return choices, nil
	}
	a.catalogMu.Unlock()
	choices, err := a.probeWorkspaceModels(ctx, workspaceDir)
	if err == nil && len(choices) > 0 {
		a.catalogMu.Lock()
		a.modelCache[key] = acpCLIModelsCacheEntry{
			choices:   append([]ModelChoice(nil), choices...),
			expiresAt: time.Now().Add(acpCLICatalogCacheTTL),
		}
		a.catalogMu.Unlock()
	}
	return choices, err
}

func (a *acpCLIAdapter) cachedProbeWorkspaceModes(ctx context.Context, workspaceDir string) ([]PermissionOption, error) {
	key := strings.TrimSpace(workspaceDir)
	now := time.Now()
	a.catalogMu.Lock()
	if entry, ok := a.modeCache[key]; ok && now.Before(entry.expiresAt) {
		modes := append([]PermissionOption(nil), entry.modes...)
		a.catalogMu.Unlock()
		return modes, nil
	}
	a.catalogMu.Unlock()
	modes, err := a.probeWorkspaceModes(ctx, workspaceDir)
	if err == nil && len(modes) > 0 {
		a.catalogMu.Lock()
		a.modeCache[key] = acpCLIModesCacheEntry{
			modes:     append([]PermissionOption(nil), modes...),
			expiresAt: time.Now().Add(acpCLICatalogCacheTTL),
		}
		a.catalogMu.Unlock()
	}
	return modes, err
}

func (a *acpCLIAdapter) permissionModes(ctx context.Context, workspaceDir string) []harness.PermissionModeOption {
	var out []harness.PermissionModeOption
	seen := map[string]bool{}
	defaultMode := DefaultPermissionMode(a.provider)

	addOption := func(canonical PermissionMode, label, labelKey, description, descKey string, danger bool, workspaceRaw string) {
		id := string(canonical)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if label == "" {
			label = id
		}
		readOnly := id == string(ModePlan) ||
			(a.provider == ProviderCursor && id == string(ModeAsk)) ||
			strings.EqualFold(workspaceRaw, string(ModePlan))
		out = append(out, harness.PermissionModeOption{
			ID:                harness.PermissionModeID(id),
			LabelKey:          labelKey,
			Label:             label,
			DescriptionKey:    descKey,
			Description:       description,
			Danger:            danger,
			Default:           id == string(defaultMode),
			AutoApprovesTools: IsAutoApproveMode(a.provider, PermissionMode(id)),
			ReadOnly:          readOnly,
		})
	}

	for _, choice := range PermissionChoices(a.provider) {
		canonical := choice.ID
		if UsesWorkspaceModes(a.provider) && canonical != ModeAsk {
			canonical = WorkspaceMode(a.provider, string(canonical), false)
		}
		label, description := acpCLIPermissionCopy(a.provider, choice)
		addOption(canonical, label, choice.LabelKey, description, choice.DescKey, choice.Danger, string(choice.ID))
	}
	if UsesWorkspaceModes(a.provider) {
		addOption(WorkspaceMode(a.provider, string(ModePlan), false), "Plan", "perm.cli.plan", "Read-only planning & analysis without modifying files.", "perm.cli.planDesc", false, string(ModePlan))
		if a.provider == ProviderCline {
			addOption(WorkspaceMode(a.provider, "act", false), "Act", "perm.cli.act", "Apply changes directly.", "perm.cli.actDesc", false, "act")
		}
		if a.fetchModes != nil {
			if probed, err := a.fetchModes(ctx, workspaceDir); err == nil {
				for _, mode := range probed {
					raw := string(mode.ID)
					canonical := WorkspaceMode(a.provider, raw, false)
					label := firstNonEmpty(mode.Label, raw, string(canonical))
					description := firstNonEmpty(mode.Description, "Use this workspace mode.")
					descKey := mode.DescKey
					if descKey == "" && strings.TrimSpace(mode.Description) == "" {
						descKey = "perm.cli.workspaceModeDesc"
					}
					addOption(canonical, label, mode.LabelKey, description, descKey, mode.Danger, raw)
				}
			}
		}
	}
	return out
}

func acpCLIPermissionCopy(provider Provider, choice PermissionOption) (label, description string) {
	label = strings.TrimSpace(choice.Label)
	description = strings.TrimSpace(choice.Description)
	if label == "" {
		switch {
		case choice.ID == ModeAsk && provider == ProviderCursor:
			label = "Ask"
		case choice.ID == ModeAsk:
			label = "Default (CLI)"
		case choice.ID == ModePlan:
			label = "Plan"
		case choice.ID == ModeCursorAgent:
			label = "Agent"
		case choice.ID == ModeOhMyPiStandard:
			label = "Standard"
		case choice.ID == ModeCodeBuddyManual:
			label = "Manual"
		case choice.ID == ModeCodeBuddyAcceptEdits:
			label = "Accept Edits"
		default:
			label = string(choice.ID)
		}
	}
	if description == "" {
		description = acpCLIPermissionDescription(provider, choice.ID)
	}
	return label, description
}

func acpCLIPermissionDescription(provider Provider, id PermissionMode) string {
	switch id {
	case ModeAsk:
		if provider == ProviderCursor {
			return "Answer questions without editing files or running commands."
		}
		return "Use the tool permission rules configured in the agent's CLI."
	case ModePlan:
		switch provider {
		case ProviderCursor:
			return "Explore the project and propose a plan without making edits."
		case ProviderOhMyPi:
			return "Draft a plan and ask for approval before applying changes."
		case ProviderCodeBuddy:
			return "Draft a plan using the tool permissions that were active before planning."
		default:
			return "Read-only planning & analysis without modifying files."
		}
	case ModeCursorAgent:
		return "Standard agent mode with tool approvals."
	case ModeOhMyPiStandard:
		if provider == ProviderOhMyPi {
			return "Exit plan mode and use the tool approvals configured in Oh My Pi."
		}
	case ModeCodeBuddyAcceptEdits:
		return "Approve file edits automatically and ask before running shell commands."
	}
	if id == ModeCodeBuddyManual && provider == ProviderCodeBuddy {
		return "Ask before editing files or running shell commands."
	}
	return ""
}

func (a *acpCLIAdapter) modelOptions(ctx context.Context, workspaceDir string) []harness.ModelOption {
	var choices []ModelChoice
	if a.fetchModels != nil {
		if fetched, err := a.fetchModels(ctx, workspaceDir); err == nil {
			choices = fetched
		}
	}
	if len(choices) == 0 {
		choices = DefaultModels(a.provider)
		for i := range choices {
			if len(choices[i].Efforts) == 0 {
				choices[i].Efforts = standardEfforts(true)
			}
		}
	}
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
		seenEffort := map[harness.EffortID]bool{}
		for _, effort := range choice.Efforts {
			level := strings.ToLower(strings.TrimSpace(effort.Level))
			if level == "" {
				continue
			}
			effortID := harness.EffortID(level)
			if seenEffort[effortID] {
				continue
			}
			seenEffort[effortID] = true
			effortLabel := strings.TrimSpace(effort.Label)
			if effortLabel == "" {
				effortLabel = EffortDisplayLabel(level)
			}
			efforts = append(efforts, harness.EffortOption{ID: effortID, Label: effortLabel})
		}
		defaultEffort := harness.EffortID(strings.ToLower(strings.TrimSpace(choice.DefaultEffort)))
		if defaultEffort != "" && !seenEffort[defaultEffort] {
			defaultEffort = ""
		}
		out = append(out, harness.ModelOption{
			ID:            modelID,
			Label:         label,
			DefaultEffort: defaultEffort,
			Efforts:       efforts,
		})
	}
	if len(out) == 0 {
		out = append(out, harness.ModelOption{ID: "default", Label: "Default (CLI)"})
	}
	return out
}

func (a *acpCLIAdapter) normalizeTurnRequest(ctx context.Context, req harness.TurnRequest) (harness.TurnRequest, error) {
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
			if !a.sessionExists(normalized.Session.Ref.ID) {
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
			if !a.sessionExists(normalized.Session.Ref.ID) {
				return harness.TurnRequest{}, harness.ErrSessionNotFound
			}
		}
	default:
		return harness.TurnRequest{}, harness.ErrInvalidSession
	}

	catalog := a.catalog(ctx, normalized.WorkspaceDir)
	if normalized.Model != "" {
		model, err := normalizeACPCLIModel(normalized.Model, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.Model = model
	}
	if normalized.Effort != "" {
		effort, err := normalizeACPCLIEffort(normalized.Effort, normalized.Model, catalog)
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
		tier, err := normalizeACPCLIServiceTier(normalized.ServiceTier, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.ServiceTier = tier
	}
	if normalized.ContextWindow != "" {
		window, err := normalizeACPCLIContextWindow(normalized.ContextWindow, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.ContextWindow = window
	}
	return normalized, nil
}

func (a *acpCLIAdapter) validateSessionRef(ref harness.SessionRef) error {
	if ref.Harness != a.id || strings.TrimSpace(ref.ID) == "" {
		return harness.ErrInvalidSession
	}
	return nil
}

func (a *acpCLIAdapter) sessionExists(sessionID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, known := a.knownSessions[sessionID]
	return known
}

func findPermissionMode(catalog harness.Catalog, raw string) (harness.PermissionModeID, bool) {
	for _, option := range catalog.PermissionModes {
		if strings.EqualFold(string(option.ID), raw) {
			return option.ID, true
		}
	}
	return "", false
}

func (a *acpCLIAdapter) normalizePermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	if id, ok := findPermissionMode(catalog, value); ok {
		return id, nil
	}
	alias := ""
	switch a.provider {
	case ProviderCursor:
		switch value {
		case "cursor-agent", "cursor agent", "auto", "auto-edit", "auto_edit", "accept-edits", "acceptedits", "accept_edits", "manual", "default", "guarded", "bypass", "bypasspermissions", "yolo", "allow-all", "allowall", "full-access", "danger-full-access", "workspace-write", "edit":
			alias = string(ModeCursorAgent)
		case "read-only", "readonly":
			alias = string(ModeAsk)
		case "plan", "plan-only", "plan_only":
			alias = string(ModePlan)
		}
	case ProviderOhMyPi:
		switch value {
		case "read-only", "readonly", "plan-only", "plan_only":
			alias = string(ModePlan)
		case "standard", "oh-my-pi-standard", "ohmypi-standard":
			alias = string(ModeOhMyPiStandard)
		case "cli-default", "model.default", "ask-cli", "auto", "auto-edit", "auto_edit", "accept-edits", "acceptedits", "accept_edits", "manual", "guarded", "workspace-write", "edit", "bypass", "bypasspermissions", "yolo", "allow-all", "allowall":
			alias = string(ModeAsk)
		}
	case ProviderCodeBuddy:
		switch value {
		case "read-only", "readonly", "plan-only", "plan_only":
			alias = string(ModePlan)
		case "manual", "guarded":
			alias = string(ModeCodeBuddyManual)
		case "accept-edits", "acceptedits", "accept_edits", "workspace-write", "edit":
			alias = string(ModeCodeBuddyAcceptEdits)
		case "cli-default", "model.default", "auto", "auto-edit", "auto_edit", "bypass", "bypasspermissions", "yolo", "allow-all", "allowall":
			alias = string(ModeAsk)
		}
	default:
		if UsesWorkspaceModes(a.provider) {
			switch value {
			case "read-only", "readonly", "plan-only", "plan_only":
				alias = string(ModePlan)
			case "cli-default", "model.default", "ask-cli", "auto", "auto-edit", "auto_edit", "accept-edits", "acceptedits", "accept_edits", "manual", "default", "guarded", "bypass", "bypasspermissions", "yolo", "allow-all", "allowall", "workspace-write", "edit":
				alias = string(ModeAsk)
			default:
				if !strings.Contains(value, ":") {
					if id, ok := findPermissionMode(catalog, string(a.provider)+":"+value); ok {
						return id, nil
					}
				}
			}
		}
	}
	if alias == "" {
		return "", harness.ErrInvalidOption
	}
	if id, ok := findPermissionMode(catalog, alias); ok {
		return id, nil
	}
	return "", harness.ErrInvalidOption
}

func normalizeACPCLIModel(raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "default (cli)", "cli-default", "default-cli", "cli default":
		value = "default"
	}
	for _, model := range catalog.Models {
		if strings.EqualFold(string(model.ID), value) ||
			strings.EqualFold(strings.TrimSpace(model.Label), value) {
			return model.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeACPCLIEffort(raw harness.EffortID, modelID harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "extra-high", "extra_high", "extrahigh", "extra high", "x-high":
		value = "xhigh"
	case "ultra":
		value = "max"
	}
	for _, model := range catalog.Models {
		if modelID != "" && model.ID != modelID {
			continue
		}
		for _, effort := range model.Efforts {
			if strings.EqualFold(string(effort.ID), value) ||
				strings.EqualFold(strings.TrimSpace(effort.Label), value) {
				return effort.ID, nil
			}
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeACPCLIServiceTier(raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	for _, tier := range catalog.ServiceTiers {
		if strings.EqualFold(string(tier.ID), value) ||
			strings.EqualFold(strings.TrimSpace(tier.Label), value) {
			return tier.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func normalizeACPCLIContextWindow(raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	switch value {
	case "200k", "200_k", "200k tokens":
		value = "200000"
	case "1m", "1000k", "1m tokens":
		value = "1000000"
	}
	for _, window := range catalog.ContextWindows {
		if strings.EqualFold(string(window.ID), value) ||
			strings.EqualFold(strings.TrimSpace(window.Label), value) {
			return window.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}

func (a *acpCLIAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	normalized, err := a.normalizeTurnRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	if normalized.Session.Ref.ID != "" {
		a.recordSessionWorkspace(normalized.Session.Ref.ID, normalized.WorkspaceDir)
	}
	normalizeEvent := func(ev harness.Event) harness.Event {
		if config, ok := ev.(harness.SessionConfigChanged); ok {
			return a.normalizeSessionConfigEvent(ctx, config)
		}
		return ev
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

	cli, err := a.resolveStatus(ctx)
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
	deliver := func(ev harness.Event) {
		emit(normalizeEvent(ev))
	}
	return beginLegacyHarnessTurn(
		ctx,
		a.id,
		normalized,
		legacyReq,
		deliver,
		observe,
		a.hub,
		a.caps.Controls.Steer,
		a.caps.Controls.StopTask,
		a.augmentCommands,
		func(ctx context.Context, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return a.start(ctx, cli, req, onEvent)
		},
		cleanup,
	)
}

// normalizeSessionConfigEvent maps raw ACP workspace mode IDs in legacy
// SessionConfigChanged events to the adapter's opaque catalog IDs so neutral
// consumers never persist raw server IDs.
func (a *acpCLIAdapter) normalizeSessionConfigEvent(ctx context.Context, config harness.SessionConfigChanged) harness.SessionConfigChanged {
	if len(config.PermissionModes) > 0 {
		modes := make([]harness.PermissionModeOption, len(config.PermissionModes))
		copy(modes, config.PermissionModes)
		for i := range modes {
			raw := strings.TrimSpace(string(modes[i].ID))
			if raw == "" {
				continue
			}
			canonical := raw
			if UsesWorkspaceModes(a.provider) && !strings.HasPrefix(raw, string(a.provider)+":") {
				canonical = string(WorkspaceMode(a.provider, raw, false))
			}
			modes[i].ID = harness.PermissionModeID(canonical)
			modes[i].Default = strings.EqualFold(canonical, string(DefaultPermissionMode(a.provider)))
			modes[i].AutoApprovesTools = IsAutoApproveMode(a.provider, PermissionMode(canonical))
			if strings.EqualFold(canonical, string(ModePlan)) ||
				(a.provider == ProviderCursor && strings.EqualFold(canonical, string(ModeAsk))) {
				modes[i].ReadOnly = true
			}
			if modes[i].Label == "" {
				modes[i].Label = raw
			}
		}
		config.PermissionModes = modes
	}
	if current := strings.TrimSpace(string(config.CurrentPermissionMode)); current != "" {
		canonical := current
		if UsesWorkspaceModes(a.provider) {
			if strings.HasPrefix(current, string(a.provider)+":") {
				canonical = current
			} else {
				canonical = string(WorkspaceMode(a.provider, current, false))
			}
		} else if id, err := a.normalizePermissionMode(harness.PermissionModeID(current), a.catalog(ctx, "")); err == nil {
			canonical = string(id)
		}
		// Unknown server-reported modes preserve the raw ID rather than dropping
		// the session configuration event; catalog normalization only maps known
		// aliases to canonical catalog IDs.
		config.CurrentPermissionMode = harness.PermissionModeID(canonical)
	}
	return config
}

func (a *acpCLIAdapter) observeHarnessEvent(workspaceDir string, ev harness.Event) {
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
	}
}

func (a *acpCLIAdapter) recordSessionWorkspace(sessionID, workspaceDir string) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(workspaceDir) == "" {
		return
	}
	a.mu.Lock()
	a.sessionWorkspaces[sessionID] = workspaceDir
	a.mu.Unlock()
}

const acpCLIReviewPrompt = "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files."

func expandACPCLISlashPrompt(prompt string, commands []harness.Command) string {
	name, args := SplitSlashCommand(prompt)
	if name != "review" {
		return prompt
	}
	for _, command := range commands {
		if command.Name == name && command.Builtin != "review" {
			return prompt
		}
	}
	if args != "" {
		return acpCLIReviewPrompt + "\n\n" + args
	}
	return acpCLIReviewPrompt
}

func (a *acpCLIAdapter) buildLegacyRunRequest(ctx context.Context, normalized harness.TurnRequest) (RunRequest, error) {
	commands, err := turnReviewCommands(ctx, a, normalized.WorkspaceDir, normalized.Prompt)
	if err != nil {
		return RunRequest{}, err
	}
	prompt := expandACPCLISlashPrompt(normalized.Prompt, commands)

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

	model := string(normalized.Model)
	if model == "default" {
		model = ""
	}
	req := RunRequest{
		MonitorTasks:  true,
		Provider:      a.provider,
		WorktreePath:  normalized.WorkspaceDir,
		Prompt:        prompt,
		Images:        images,
		Files:         files,
		Model:         model,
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
	if a.runtime != nil && a.runtime.hook != nil {
		req.HookURL = a.runtime.hook.threadURL(normalized.ThreadID)
	}
	return req, nil
}

func (a *acpCLIAdapter) ListNativeSessions(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if !a.caps.NativeSessions.List {
		return nil, harness.ErrUnsupported
	}
	return nil, harness.ErrUnsupported
}

func (a *acpCLIAdapter) ExportSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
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
	runCtx := ctx
	if runCtx == nil {
		runCtx = context.Background()
	}
	a.mu.Lock()
	workspaceDir := a.sessionWorkspaces[ref.ID]
	a.mu.Unlock()
	historyReq := SessionHistoryRequest{
		Provider:     a.provider,
		WorktreePath: workspaceDir,
		SessionID:    ref.ID,
	}
	if cli, err := a.resolveStatus(runCtx); err == nil && cli.Installed {
		historyReq.CLI = cli
	}
	legacy, err := a.loadTranscript(runCtx, historyReq)
	if err != nil {
		if errors.Is(err, harness.ErrSessionNotFound) || os.IsNotExist(err) {
			return harness.SessionTranscript{}, harness.ErrSessionNotFound
		}
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "session not found") || strings.Contains(low, "unknown session") || strings.Contains(low, "no such session") {
			return harness.SessionTranscript{}, harness.ErrSessionNotFound
		}
		return harness.SessionTranscript{}, err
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
	turns := make([]harness.SessionTurn, 0, len(legacy.Turns))
	for _, turn := range legacy.Turns {
		converted := harness.SessionTurn{
			IsUser:    turn.IsUser,
			Text:      turn.Text,
			Reasoning: append([]string(nil), turn.Reasoning...),
			Tools:     append([]harness.SessionToolCall(nil), turn.Tools...),
		}
		if turn.Usage != nil {
			usage := *turn.Usage
			converted.Usage = &usage
		}
		turns = append(turns, converted)
	}
	a.recordSessionWorkspace(ref.ID, historyReq.WorktreePath)
	a.mu.Lock()
	a.knownSessions[ref.ID] = struct{}{}
	a.mu.Unlock()
	return harness.SessionTranscript{
		Ref:   ref,
		Title: title,
		Turns: turns,
	}, nil
}
