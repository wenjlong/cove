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

const specializedCatalogCacheTTL = 2 * time.Minute

func init() {
	registerHarnessAdapter(harness.ID(ProviderMiMoCode), func(rt *adapterRuntime) harness.Adapter {
		return newMiMoCodeHarnessAdapter(specializedAdapterOptions{runtime: rt})
	})
	registerHarnessAdapter(harness.ID(ProviderKimi), func(rt *adapterRuntime) harness.Adapter {
		return newKimiHarnessAdapter(specializedAdapterOptions{runtime: rt})
	})
	registerHarnessAdapter(harness.ID(ProviderDSH), func(rt *adapterRuntime) harness.Adapter {
		return newDSHHarnessAdapter(specializedAdapterOptions{runtime: rt})
	})
	registerHarnessAdapter(harness.ID(ProviderDroid), func(rt *adapterRuntime) harness.Adapter {
		return newDroidHarnessAdapter(specializedAdapterOptions{runtime: rt})
	})
}

// specializedAdapterOptions carries shared wiring for the specialized ACP
// adapters. Production only sets runtime; tests inject synthetic/start seams.
type specializedAdapterOptions struct {
	runtime             *adapterRuntime
	synthetic           SyntheticTurn
	start               func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	fetchModels         func(ctx context.Context, workspaceDir string) ([]ModelChoice, error)
	fetchWorkspaceModes func(ctx context.Context, workspaceDir string) ([]PermissionOption, error)
	loadTranscript      func(ctx context.Context, ref harness.SessionRef) (SessionTranscript, error)
}

type specializedPermissionMeta struct {
	label       string
	description string
	labelKey    string
	descKey     string
}

type specializedACPSpec struct {
	provider     Provider
	aliases      []string
	display      harness.Display
	labels       map[PermissionMode]specializedPermissionMeta
	readOnlyMode PermissionMode
}

type miMoCodeHarnessAdapter struct{ *specializedACPAdapter }
type kimiHarnessAdapter struct{ *specializedACPAdapter }
type dshHarnessAdapter struct{ *specializedACPAdapter }
type droidHarnessAdapter struct{ *specializedACPAdapter }

var (
	_ harness.Adapter = (*miMoCodeHarnessAdapter)(nil)
	_ harness.Adapter = (*kimiHarnessAdapter)(nil)
	_ harness.Adapter = (*dshHarnessAdapter)(nil)
	_ harness.Adapter = (*droidHarnessAdapter)(nil)
)

func newMiMoCodeHarnessAdapter(opts specializedAdapterOptions) *miMoCodeHarnessAdapter {
	return &miMoCodeHarnessAdapter{newSpecializedACPAdapter(ProviderMiMoCode, opts)}
}

func newKimiHarnessAdapter(opts specializedAdapterOptions) *kimiHarnessAdapter {
	return &kimiHarnessAdapter{newSpecializedACPAdapter(ProviderKimi, opts)}
}

func newDSHHarnessAdapter(opts specializedAdapterOptions) *dshHarnessAdapter {
	return &dshHarnessAdapter{newSpecializedACPAdapter(ProviderDSH, opts)}
}

func newDroidHarnessAdapter(opts specializedAdapterOptions) *droidHarnessAdapter {
	return &droidHarnessAdapter{newSpecializedACPAdapter(ProviderDroid, opts)}
}

func specializedACPSpecFor(provider Provider) specializedACPSpec {
	switch provider {
	case ProviderMiMoCode:
		return specializedACPSpec{
			provider: provider,
			aliases:  []string{"mimo", "mimo code", "mimo-code"},
			display:  harness.Display{Name: "MiMo Code", Label: "MiMo Code"},
			labels: map[PermissionMode]specializedPermissionMeta{
				ModeMiMoCodeBuild: {label: "Build", description: "Use MiMo Code's permission rules for file edits and shell commands.", labelKey: "perm.opencode.build", descKey: "perm.mimocode.buildDesc"},
				ModePlan:          {label: "Plan", description: "Read-only planning mode without editing files in the repository.", labelKey: "perm.opencode.plan", descKey: "perm.opencode.planDesc"},
			},
			readOnlyMode: ModePlan,
		}
	case ProviderKimi:
		return specializedACPSpec{
			provider: provider,
			aliases:  []string{"kimi code", "kimi-code", "kimicode"},
			display:  harness.Display{Name: "Kimi", Label: "Kimi Code"},
			labels: map[PermissionMode]specializedPermissionMeta{
				ModeKimiYolo:     {label: "Ask When Needed", description: "Auto-approve routine edits and commands while prompting for sensitive files and risky actions.", labelKey: "perm.kimi.yolo", descKey: "perm.kimi.yoloDesc"},
				ModeKimiDefault:  {label: "Ask (Default)", description: "Prompt for approval before file edits and shell commands.", labelKey: "perm.kimi.default", descKey: "perm.kimi.defaultDesc"},
				ModeKimiPlan:     {label: "Plan", description: "Read-only exploration and planning until you approve executing changes.", labelKey: "perm.kimi.plan", descKey: "perm.kimi.planDesc"},
				ModeKimiNeverAsk: {label: "Auto (Never Ask)", description: "Auto-approve all tool calls and sensitive actions unless explicitly denied.", labelKey: "perm.kimi.auto", descKey: "perm.kimi.autoDesc"},
			},
			readOnlyMode: ModeKimiPlan,
		}
	case ProviderDSH:
		return specializedACPSpec{
			provider: provider,
			aliases:  []string{"deepseek", "deepseek harness", "deepseek-harness"},
			display:  harness.Display{Name: "DSH", Label: "DeepSeek Harness"},
			labels: map[PermissionMode]specializedPermissionMeta{
				ModeAsk: {label: "Default (CLI)", description: "Use the tool permission policies configured in DeepSeek Harness.", labelKey: "perm.dsh.default", descKey: "perm.dsh.defaultDesc"},
			},
		}
	case ProviderDroid:
		return specializedACPSpec{
			provider: provider,
			aliases:  []string{"factory", "factory droid", "factory-droid", "factorydroid"},
			display:  harness.Display{Name: "Droid", Label: "Factory Droid"},
			labels: map[PermissionMode]specializedPermissionMeta{
				ModeDroidAutoMedium: {label: "Auto (Medium)", description: "Allow edits, builds, package installs, and local commits automatically; ask before risky operations.", labelKey: "perm.droid.autoMedium", descKey: "perm.droid.autoMediumDesc"},
				ModeDroidAutoLow:    {label: "Auto (Low)", description: "Allow safe file edits and read-only commands automatically; ask before running other commands.", labelKey: "perm.droid.autoLow", descKey: "perm.droid.autoLowDesc"},
				ModeDroidNormal:     {label: "Ask before edits", description: "Read-only by default; ask for approval before editing files or running commands.", labelKey: "perm.droid.normal", descKey: "perm.droid.normalDesc"},
				ModeDroidSpec:       {label: "Spec mode", description: "Analyze the codebase and draft a specification plan for review before modifying files.", labelKey: "perm.droid.spec", descKey: "perm.droid.specDesc"},
				ModeDroidAutoHigh:   {label: "Auto (High)", description: "Grant broad execution autonomy for commands and changes while retaining built-in safety guards.", labelKey: "perm.droid.autoHigh", descKey: "perm.droid.autoHighDesc"},
			},
			readOnlyMode: ModeDroidSpec,
		}
	}
	return specializedACPSpec{}
}

func specializedACPCapabilities(provider Provider) harness.Capabilities {
	return harness.Capabilities{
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
		NativeSessions: harness.NativeSessionCapabilities{List: false, Export: true},
		Inputs: harness.InputCapabilities{
			Images:        true,
			Files:         true,
			ExtraDirs:     provider == ProviderKimi,
			MCPServers:    true,
			Handoff:       true,
			Usage:         true,
			ContextWindow: false,
		},
	}
}

type specializedModelCacheEntry struct {
	models  []harness.ModelOption
	expires time.Time
}

type specializedModeCacheEntry struct {
	modes   []PermissionOption
	expires time.Time
}

type specializedACPAdapter struct {
	runtime *adapterRuntime
	spec    specializedACPSpec
	id      harness.ID
	caps    harness.Capabilities
	hub     *interactionHub

	synthetic           SyntheticTurn
	start               func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	fetchModels         func(ctx context.Context, workspaceDir string) ([]ModelChoice, error)
	fetchWorkspaceModes func(ctx context.Context, workspaceDir string) ([]PermissionOption, error)
	loadTranscript      func(ctx context.Context, ref harness.SessionRef) (SessionTranscript, error)

	mu                       sync.Mutex
	commandsByWorktree       map[string][]harness.Command
	knownSessions            map[string]struct{}
	sessionWorkspace         map[string]string
	goals                    map[string]harness.Goal
	workspacePermissionModes map[string][]harness.PermissionModeOption
	modelCache               map[string]specializedModelCacheEntry
	modeCache                map[string]specializedModeCacheEntry
}

func newSpecializedACPAdapter(provider Provider, opts specializedAdapterOptions) *specializedACPAdapter {
	rt := opts.runtime
	if rt == nil {
		rt = &adapterRuntime{resolveCLI: ResolveCLI}
	}
	spec := specializedACPSpecFor(provider)
	caps := specializedACPCapabilities(provider)
	a := &specializedACPAdapter{
		runtime:                  rt,
		spec:                     spec,
		id:                       harness.ID(provider),
		caps:                     caps,
		hub:                      newInteractionHub(harness.ID(provider), caps),
		synthetic:                opts.synthetic,
		start:                    opts.start,
		fetchModels:              opts.fetchModels,
		fetchWorkspaceModes:      opts.fetchWorkspaceModes,
		loadTranscript:           opts.loadTranscript,
		commandsByWorktree:       make(map[string][]harness.Command),
		knownSessions:            make(map[string]struct{}),
		sessionWorkspace:         make(map[string]string),
		goals:                    make(map[string]harness.Goal),
		workspacePermissionModes: make(map[string][]harness.PermissionModeOption),
		modelCache:               make(map[string]specializedModelCacheEntry),
		modeCache:                make(map[string]specializedModeCacheEntry),
	}
	attachSyntheticRuntime(a.synthetic, a.id, a.hub)
	return a
}

func (a *specializedACPAdapter) ID() harness.ID    { return a.id }
func (a *specializedACPAdapter) Aliases() []string { return append([]string(nil), a.spec.aliases...) }
func (a *specializedACPAdapter) Display() harness.Display {
	return a.spec.display
}
func (a *specializedACPAdapter) Capabilities() harness.Capabilities { return a.caps }

func (a *specializedACPAdapter) resolveBinary() (string, error) {
	resolve := ResolveCLI
	if a.runtime != nil && a.runtime.resolveCLI != nil {
		resolve = a.runtime.resolveCLI
	}
	return resolve(BinaryName(a.spec.provider))
}

func (a *specializedACPAdapter) Status(ctx context.Context) harness.Status {
	if ctx != nil && ctx.Err() != nil {
		return harness.Status{}
	}
	if path, err := a.resolveBinary(); err == nil && path != "" {
		return harness.Status{Installed: true, Path: path}
	}
	if a.runtime != nil && a.runtime.probeWSL != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if status, ok := a.runtime.probeWSL(ctx)[a.spec.provider]; ok && status.Installed {
			return harness.Status{Installed: true, Path: status.Path, InWSL: status.InWSL()}
		}
	}
	return harness.Status{}
}

func contextError(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

func (a *specializedACPAdapter) Catalog(ctx context.Context, scope harness.CatalogScope) (harness.Catalog, error) {
	if err := contextError(ctx); err != nil {
		return harness.Catalog{}, err
	}
	permissions, err := a.catalogPermissionModes(ctx, scope.WorkspaceDir)
	if err != nil {
		return harness.Catalog{}, err
	}
	models, err := a.catalogModels(ctx, scope.WorkspaceDir)
	if err != nil {
		return harness.Catalog{}, err
	}
	if err := contextError(ctx); err != nil {
		return harness.Catalog{}, err
	}
	return harness.Catalog{
		PermissionModes: permissions,
		Models:          models,
		Goal:            a.goalSupport(scope.WorkspaceDir),
	}, nil
}

func specializedPermissionBaseOptions(provider Provider, labels map[PermissionMode]specializedPermissionMeta, readOnlyMode PermissionMode) []harness.PermissionModeOption {
	choices := PermissionChoices(provider)
	defaultMode := DefaultPermissionMode(provider)
	out := make([]harness.PermissionModeOption, 0, len(choices))
	for _, choice := range choices {
		label := strings.TrimSpace(choice.Label)
		description := strings.TrimSpace(choice.Description)
		if meta, ok := labels[choice.ID]; ok {
			if label == "" {
				label = meta.label
			}
			if description == "" {
				description = meta.description
			}
		}
		if label == "" {
			label = string(choice.ID)
		}
		labelKey := choice.LabelKey
		descKey := choice.DescKey
		if meta, ok := labels[choice.ID]; ok {
			if labelKey == "" {
				labelKey = meta.labelKey
			}
			if descKey == "" {
				descKey = meta.descKey
			}
		}
		out = append(out, harness.PermissionModeOption{
			ID:                harness.PermissionModeID(choice.ID),
			LabelKey:          labelKey,
			Label:             label,
			DescriptionKey:    descKey,
			Description:       description,
			Danger:            choice.Danger,
			Default:           choice.ID == defaultMode,
			AutoApprovesTools: IsAutoApproveMode(provider, choice.ID),
			ReadOnly:          choice.ID == readOnlyMode,
		})
	}
	return out
}

func (a *specializedACPAdapter) basePermissionOptions() []harness.PermissionModeOption {
	return specializedPermissionBaseOptions(a.spec.provider, a.spec.labels, a.spec.readOnlyMode)
}

func (a *specializedACPAdapter) permissionOptionTraitMap() map[harness.PermissionModeID]harness.PermissionModeOption {
	base := a.basePermissionOptions()
	out := make(map[harness.PermissionModeID]harness.PermissionModeOption, len(base))
	for _, opt := range base {
		out[opt.ID] = opt
	}
	return out
}

func (a *specializedACPAdapter) enrichPermissionOption(opt harness.PermissionModeOption, base map[harness.PermissionModeID]harness.PermissionModeOption) harness.PermissionModeOption {
	if matched, ok := base[opt.ID]; ok {
		if opt.Label == "" {
			opt.Label = matched.Label
		}
		if opt.LabelKey == "" {
			opt.LabelKey = matched.LabelKey
		}
		if opt.Description == "" {
			opt.Description = matched.Description
		}
		if opt.DescriptionKey == "" {
			opt.DescriptionKey = matched.DescriptionKey
		}
		opt.Danger = matched.Danger
		opt.Default = matched.Default || opt.Default
		opt.AutoApprovesTools = matched.AutoApprovesTools
		opt.ReadOnly = matched.ReadOnly
		return opt
	}
	if strings.TrimSpace(opt.Label) == "" {
		label := string(opt.ID)
		if a.spec.provider == ProviderMiMoCode {
			if suffix, ok := strings.CutPrefix(label, miMoAgentPrefix); ok && suffix != "" {
				label = suffix
			}
		}
		opt.Label = label
	}
	opt.AutoApprovesTools = IsAutoApproveMode(a.spec.provider, PermissionMode(opt.ID))
	opt.ReadOnly = a.spec.readOnlyMode != "" && strings.EqualFold(string(opt.ID), string(a.spec.readOnlyMode))
	return opt
}

func (a *specializedACPAdapter) catalogPermissionModes(ctx context.Context, workspaceDir string) ([]harness.PermissionModeOption, error) {
	base := a.basePermissionOptions()
	baseMap := make(map[harness.PermissionModeID]harness.PermissionModeOption, len(base))
	seen := make(map[string]bool, len(base))
	out := make([]harness.PermissionModeOption, 0, len(base)+4)
	add := func(opt harness.PermissionModeOption) {
		key := strings.ToLower(string(opt.ID))
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, a.enrichPermissionOption(opt, baseMap))
	}
	for _, opt := range base {
		baseMap[opt.ID] = opt
		add(opt)
	}

	if UsesWorkspaceModes(a.spec.provider) {
		rawModes, err := a.cachedWorkspaceModes(ctx, workspaceDir)
		if err != nil {
			return nil, err
		}
		for _, mode := range WorkspacePermissions(a.spec.provider, rawModes) {
			add(harness.PermissionModeOption{
				ID:          harness.PermissionModeID(mode.ID),
				Label:       mode.Label,
				Description: mode.Description,
			})
		}
	}

	if UsesWorkspaceModes(a.spec.provider) {
		key := strings.TrimSpace(workspaceDir)
		a.mu.Lock()
		observed := append([]harness.PermissionModeOption(nil), a.workspacePermissionModes[key]...)
		a.mu.Unlock()
		for _, opt := range observed {
			add(opt)
		}
	}
	return out, nil
}

func (a *specializedACPAdapter) cachedWorkspaceModes(ctx context.Context, workspaceDir string) ([]PermissionOption, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if !UsesWorkspaceModes(a.spec.provider) || strings.TrimSpace(workspaceDir) == "" {
		return nil, nil
	}
	key := strings.TrimSpace(workspaceDir)
	now := time.Now()
	a.mu.Lock()
	if entry, ok := a.modeCache[key]; ok && now.Before(entry.expires) {
		modes := append([]PermissionOption(nil), entry.modes...)
		a.mu.Unlock()
		return modes, nil
	}
	a.mu.Unlock()

	var (
		modes []PermissionOption
		err   error
	)
	if a.fetchWorkspaceModes != nil {
		modes, err = a.fetchWorkspaceModes(ctx, key)
	} else {
		modes, err = a.defaultFetchWorkspaceModes(ctx, key)
	}
	if ctxErr := contextError(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		modes = nil
	}
	modes = append([]PermissionOption(nil), modes...)
	a.mu.Lock()
	a.modeCache[key] = specializedModeCacheEntry{
		modes:   modes,
		expires: time.Now().Add(specializedCatalogCacheTTL),
	}
	a.mu.Unlock()
	return modes, nil
}

func (a *specializedACPAdapter) defaultFetchWorkspaceModes(ctx context.Context, workspaceDir string) ([]PermissionOption, error) {
	bin, err := a.resolveBinary()
	if err != nil || strings.TrimSpace(bin) == "" {
		return nil, err
	}
	return FetchWorkspaceModes(ctx, a.spec.provider, bin, workspaceDir)
}

func (a *specializedACPAdapter) catalogModels(ctx context.Context, workspaceDir string) ([]harness.ModelOption, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	key := strings.TrimSpace(workspaceDir)
	now := time.Now()
	a.mu.Lock()
	if entry, ok := a.modelCache[key]; ok && now.Before(entry.expires) {
		models := cloneHarnessModelOptions(entry.models)
		a.mu.Unlock()
		return models, nil
	}
	a.mu.Unlock()

	var (
		choices []ModelChoice
		err     error
	)
	if a.fetchModels != nil {
		choices, err = a.fetchModels(ctx, key)
	} else {
		choices, err = a.defaultFetchModels(ctx, key)
	}
	if ctxErr := contextError(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		choices = nil
	}
	if len(choices) == 0 {
		choices = DefaultModels(a.spec.provider)
	}
	modelOptions := modelChoicesToHarnessOptions(choices)
	if len(modelOptions) == 0 {
		modelOptions = []harness.ModelOption{{ID: "default", Label: "Default (CLI)"}}
	}
	a.mu.Lock()
	a.modelCache[key] = specializedModelCacheEntry{
		models:  cloneHarnessModelOptions(modelOptions),
		expires: time.Now().Add(specializedCatalogCacheTTL),
	}
	a.mu.Unlock()
	return modelOptions, nil
}

func (a *specializedACPAdapter) defaultFetchModels(ctx context.Context, workspaceDir string) ([]ModelChoice, error) {
	bin, resolveErr := a.resolveBinary()
	if resolveErr != nil {
		bin = ""
	}
	switch a.spec.provider {
	case ProviderMiMoCode:
		if strings.TrimSpace(bin) == "" {
			return nil, resolveErr
		}
		return fetchCLIModels(ctx, ProviderMiMoCode, bin, workspaceDir, nil)
	case ProviderKimi:
		return fetchKimiModels(ctx, bin, workspaceDir)
	case ProviderDSH:
		return fetchDSHModels(ctx, bin, workspaceDir)
	case ProviderDroid:
		return fetchDroidModels(ctx, bin, workspaceDir)
	}
	return nil, nil
}

func cloneHarnessModelOptions(models []harness.ModelOption) []harness.ModelOption {
	if models == nil {
		return nil
	}
	out := make([]harness.ModelOption, len(models))
	for i, model := range models {
		out[i] = model
		out[i].Efforts = append([]harness.EffortOption(nil), model.Efforts...)
	}
	return out
}

func modelChoicesToHarnessOptions(choices []ModelChoice) []harness.ModelOption {
	out := make([]harness.ModelOption, 0, len(choices))
	seenModels := map[string]bool{}
	for _, choice := range choices {
		id := strings.TrimSpace(choice.ID)
		if id == "" {
			id = "default"
		}
		key := strings.ToLower(id)
		if seenModels[key] {
			continue
		}
		seenModels[key] = true
		label := strings.TrimSpace(choice.Label)
		if label == "" {
			if id == "default" {
				label = "Default (CLI)"
			} else {
				label = id
			}
		}
		efforts := make([]harness.EffortOption, 0, len(choice.Efforts))
		seenEfforts := map[string]bool{}
		for _, effort := range choice.Efforts {
			level := strings.ToLower(strings.TrimSpace(effort.Level))
			if level == "" || seenEfforts[level] {
				continue
			}
			seenEfforts[level] = true
			effortLabel := strings.TrimSpace(effort.Label)
			if effortLabel == "" {
				effortLabel = EffortDisplayLabel(level)
			}
			efforts = append(efforts, harness.EffortOption{
				ID:    harness.EffortID(level),
				Label: effortLabel,
			})
		}
		defaultEffort := harness.EffortID(strings.ToLower(strings.TrimSpace(choice.DefaultEffort)))
		if defaultEffort != "" && !seenEfforts[string(defaultEffort)] {
			defaultEffort = ""
		}
		out = append(out, harness.ModelOption{
			ID:            harness.ModelID(id),
			Label:         label,
			DefaultEffort: defaultEffort,
			Efforts:       efforts,
		})
	}
	return out
}

func (a *specializedACPAdapter) goalSupport(workspaceDir string) harness.GoalSupport {
	support := harness.GoalSupport{}
	for _, control := range GoalControls(a.spec.provider) {
		support.Controls = append(support.Controls, harness.GoalControl{
			Action:   goalActionForCommand(control.Prompt),
			LabelKey: control.LabelKey,
			Command:  control.Prompt,
		})
	}
	key := commandCacheKey(workspaceDir)
	a.mu.Lock()
	commands := append([]harness.Command(nil), a.commandsByWorktree[key]...)
	a.mu.Unlock()
	if len(commands) > 0 {
		legacy := make([]SlashCommand, 0, len(commands))
		for _, command := range commands {
			legacy = append(legacy, SlashCommand{
				Name:        command.Name,
				Description: command.Description,
				InputHint:   command.InputHint,
				Trigger:     command.Trigger,
				Builtin:     command.Builtin,
			})
		}
		support.Command = GoalCommand(a.spec.provider, legacy)
	}
	return support
}

func (a *specializedACPAdapter) DiscoverCommands(ctx context.Context, scope harness.CommandScope) ([]harness.Command, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if !a.caps.Commands.Discovery {
		return nil, harness.ErrUnsupported
	}
	key := commandCacheKey(scope.WorkspaceDir)
	a.mu.Lock()
	commands, ok := a.commandsByWorktree[key]
	var out []harness.Command
	if ok {
		out = cloneCommands(commands)
	}
	a.mu.Unlock()
	if ok {
		return out, nil
	}
	return specializedAugmentCommands(a.spec.provider, nil), nil
}

func specializedAugmentCommands(provider Provider, commands []harness.Command) []harness.Command {
	seen := map[string]bool{}
	out := make([]harness.Command, 0, len(commands)+1)
	add := func(command harness.Command) {
		command.Name = strings.TrimSpace(command.Name)
		command.Trigger = normalizeCommandTrigger(command.Trigger)
		command.Name = strings.TrimSpace(strings.TrimPrefix(command.Name, command.Trigger))
		if command.Name == "" {
			return
		}
		if command.Builtin == "" && IsGoalCommand(provider, "/"+command.Name) {
			command.Builtin = "goal"
		}
		key := strings.ToLower(command.Trigger) + "\x00" + strings.ToLower(command.Name)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, command)
	}
	for _, command := range commands {
		add(command)
	}
	add(harness.Command{Name: "review", Trigger: "/", Builtin: "review"})
	return out
}

func (a *specializedACPAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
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
	if emit == nil {
		emit = func(harness.Event) {}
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

	binPath, err := a.resolveBinary()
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
	legacyEmit := func(ev harness.Event) {
		emit(a.canonicalLegacyEvent(ev))
	}
	startFn := a.start
	if startFn == nil {
		startFn = a.legacyStart
	}
	return beginLegacyHarnessTurn(
		ctx,
		a.id,
		normalized,
		legacyReq,
		legacyEmit,
		observe,
		a.hub,
		a.caps.Controls.Steer,
		a.caps.Controls.StopTask,
		func(commands []harness.Command) []harness.Command {
			return specializedAugmentCommands(a.spec.provider, commands)
		},
		func(ctx context.Context, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startFn(ctx, binPath, req, onEvent)
		},
		cleanup,
	)
}

func (a *specializedACPAdapter) legacyStart(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	var pool *acpSessionPool
	if a.runtime != nil && a.runtime.runner != nil {
		pool = a.runtime.runner.acpPool
	}
	switch a.spec.provider {
	case ProviderMiMoCode:
		return startACPWithPool(ctx, pool, binPath, miMoCodeACPConfig(req, onEvent), req, onEvent)
	case ProviderKimi:
		return startKimiACPWithPool(ctx, pool, binPath, req, onEvent)
	case ProviderDSH:
		return startDSHACPWithPool(ctx, pool, binPath, req, onEvent)
	case ProviderDroid:
		return startDroidACPWithPool(ctx, pool, binPath, req, onEvent)
	}
	return nil, harness.ErrUnknownHarness
}

func (a *specializedACPAdapter) observeHarnessEvent(workspaceDir string, ev harness.Event) {
	switch event := ev.(type) {
	case harness.SessionBound:
		if event.Session.ID == "" {
			return
		}
		a.mu.Lock()
		a.knownSessions[event.Session.ID] = struct{}{}
		if strings.TrimSpace(workspaceDir) != "" {
			a.sessionWorkspace[event.Session.ID] = workspaceDir
		}
		a.mu.Unlock()
	case harness.CommandsChanged:
		key := commandCacheKey(workspaceDir)
		a.mu.Lock()
		a.commandsByWorktree[key] = cloneCommands(event.Commands)
		a.mu.Unlock()
	case harness.SessionConfigChanged:
		if !UsesWorkspaceModes(a.spec.provider) {
			return
		}
		canonical := a.canonicalSessionConfig(event)
		if len(canonical.PermissionModes) > 0 {
			key := commandCacheKey(workspaceDir)
			base := a.permissionOptionTraitMap()
			enriched := make([]harness.PermissionModeOption, 0, len(canonical.PermissionModes))
			for _, opt := range canonical.PermissionModes {
				enriched = append(enriched, a.enrichPermissionOption(opt, base))
			}
			a.mu.Lock()
			a.workspacePermissionModes[key] = enriched
			a.mu.Unlock()
		}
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

func (a *specializedACPAdapter) normalizeTurnRequest(ctx context.Context, req harness.TurnRequest) (harness.TurnRequest, error) {
	if err := contextError(ctx); err != nil {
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
		if err := a.validateSessionRef(normalized.Session.Ref); err != nil {
			return harness.TurnRequest{}, err
		}
		if normalized.Session.RequireExisting {
			if !a.caps.Sessions.RequireExistingResume {
				return harness.TurnRequest{}, harness.ErrUnsupported
			}
			if !a.sessionExists(normalized.Session.Ref.ID) {
				return harness.TurnRequest{}, fmt.Errorf("%w: %s", harness.ErrSessionNotFound, normalized.Session.Ref.ID)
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
				return harness.TurnRequest{}, fmt.Errorf("%w: %s", harness.ErrSessionNotFound, normalized.Session.Ref.ID)
			}
		}
	default:
		return harness.TurnRequest{}, harness.ErrInvalidSession
	}

	catalog, err := a.Catalog(ctx, harness.CatalogScope{WorkspaceDir: normalized.WorkspaceDir})
	if err != nil {
		return harness.TurnRequest{}, err
	}
	if normalized.Model != "" {
		model, err := normalizeSpecializedModel(normalized.Model, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.Model = model
	}
	if normalized.Effort != "" {
		effort, err := normalizeSpecializedEffort(normalized.Effort, normalized.Model, catalog)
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
		tier, err := normalizeSpecializedServiceTier(normalized.ServiceTier, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.ServiceTier = tier
	}
	if normalized.ContextWindow != "" {
		window, err := normalizeSpecializedContextWindow(normalized.ContextWindow, catalog)
		if err != nil {
			return harness.TurnRequest{}, err
		}
		normalized.ContextWindow = window
	}
	return normalized, nil
}

func (a *specializedACPAdapter) validateSessionRef(ref harness.SessionRef) error {
	if ref.Harness != a.id || strings.TrimSpace(ref.ID) == "" {
		return harness.ErrInvalidSession
	}
	return nil
}

func (a *specializedACPAdapter) sessionExists(sessionID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.knownSessions[sessionID]
	return ok
}

func normalizeSpecializedModel(raw harness.ModelID, catalog harness.Catalog) (harness.ModelID, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", nil
	}
	low := strings.ToLower(value)
	for _, model := range catalog.Models {
		if strings.ToLower(string(model.ID)) == low {
			return model.ID, nil
		}
	}
	return "", fmt.Errorf("%w: model %q", harness.ErrInvalidOption, raw)
}

func normalizeSpecializedEffort(raw harness.EffortID, modelID harness.ModelID, catalog harness.Catalog) (harness.EffortID, error) {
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
	return "", fmt.Errorf("%w: effort %q", harness.ErrInvalidOption, raw)
}

func normalizeSpecializedServiceTier(raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	for _, tier := range catalog.ServiceTiers {
		if strings.ToLower(string(tier.ID)) == value {
			return tier.ID, nil
		}
	}
	return "", fmt.Errorf("%w: service tier %q", harness.ErrInvalidOption, raw)
}

func normalizeSpecializedContextWindow(raw harness.ContextWindowID, catalog harness.Catalog) (harness.ContextWindowID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	for _, window := range catalog.ContextWindows {
		if strings.ToLower(string(window.ID)) == value {
			return window.ID, nil
		}
	}
	return "", fmt.Errorf("%w: context window %q", harness.ErrInvalidOption, raw)
}

func (a *specializedACPAdapter) normalizePermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", nil
	}
	low := strings.ToLower(value)
	for _, option := range catalog.PermissionModes {
		if strings.ToLower(string(option.ID)) == low {
			return option.ID, nil
		}
	}
	switch a.spec.provider {
	case ProviderMiMoCode:
		if strings.HasPrefix(low, miMoAgentPrefix) && len(value) > len(miMoAgentPrefix) {
			suffix := strings.TrimSpace(value[len(miMoAgentPrefix):])
			if suffix != "" {
				return harness.PermissionModeID(miMoAgentPrefix + suffix), nil
			}
		}
		switch low {
		case "read-only", "readonly", "plan-only", "plan_only":
			return harness.PermissionModeID(ModePlan), nil
		case "build", "auto", "ask", "manual", "default", "guarded",
			"accept-edits", "acceptedits", "accept_edits", "workspace-write", "edit",
			"bypass", "bypasspermissions", "bypass-permissions", "yolo", "allow-all", "allowall",
			"dontask", "dont-ask", "dont_ask", "full-access", "danger-full-access":
			return harness.PermissionModeID(ModeMiMoCodeBuild), nil
		}
	case ProviderKimi:
		switch low {
		case "plan-only", "plan_only", "read-only", "readonly":
			return harness.PermissionModeID(ModeKimiPlan), nil
		case "ask", "manual", "default", "guarded":
			return harness.PermissionModeID(ModeKimiDefault), nil
		case "bypass", "bypasspermissions", "bypass-permissions", "allow-all", "allowall",
			"dontask", "dont-ask", "dont_ask", "never-ask", "never_ask", "full-auto":
			return harness.PermissionModeID(ModeKimiNeverAsk), nil
		case "auto", "yolo":
			return harness.PermissionModeID(ModeKimiYolo), nil
		}
	case ProviderDSH:
		switch low {
		case "ask", "auto", "default", "manual", "guarded",
			"accept-edits", "acceptedits", "accept_edits", "workspace-write", "edit",
			"plan", "read-only", "readonly",
			"bypass", "bypasspermissions", "bypass-permissions", "yolo", "allow-all", "allowall",
			"dontask", "dont-ask", "dont_ask", "full-access", "danger-full-access":
			return harness.PermissionModeID(ModeAsk), nil
		}
	case ProviderDroid:
		switch low {
		case "spec", "plan", "read-only", "readonly", "use-spec", "use_spec", "plan-only", "plan_only":
			return harness.PermissionModeID(ModeDroidSpec), nil
		case "normal", "default", "ask", "manual", "guarded", "off":
			return harness.PermissionModeID(ModeDroidNormal), nil
		case "auto-low", "auto_low", "low", "accept-edits", "acceptedits", "accept_edits", "workspace-write", "edit":
			return harness.PermissionModeID(ModeDroidAutoLow), nil
		case "auto-high", "auto_high", "high", "bypass", "bypasspermissions", "bypass-permissions",
			"yolo", "allow-all", "allowall", "dontask", "dont-ask", "dont_ask",
			"full-access", "danger-full-access":
			return harness.PermissionModeID(ModeDroidAutoHigh), nil
		case "auto", "auto-medium", "auto_medium", "medium":
			return harness.PermissionModeID(ModeDroidAutoMedium), nil
		}
	}
	return "", fmt.Errorf("%w: permission mode %q", harness.ErrInvalidOption, raw)
}

func (a *specializedACPAdapter) buildLegacyRunRequest(ctx context.Context, normalized harness.TurnRequest) (RunRequest, error) {
	commands, err := turnReviewCommands(ctx, a, normalized.WorkspaceDir, normalized.Prompt)
	if err != nil {
		return RunRequest{}, err
	}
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

	req := RunRequest{
		MonitorTasks:  true,
		Provider:      a.spec.provider,
		WorktreePath:  normalized.WorkspaceDir,
		Prompt:        prompt,
		Images:        images,
		Files:         files,
		Model:         specializedLegacyModel(normalized.Model),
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
	if req.SessionID != "" && !req.ForkSession {
		a.mu.Lock()
		if goal, ok := a.goals[req.SessionID]; ok {
			copied := goal
			req.SessionGoal = &copied
		}
		a.mu.Unlock()
	}
	if a.runtime != nil && a.runtime.hook != nil && normalized.ThreadID != "" {
		req.HookURL = a.runtime.hook.threadURL(normalized.ThreadID)
	}
	return req, nil
}

func specializedLegacyModel(model harness.ModelID) string {
	if model == "default" {
		return ""
	}
	return string(model)
}

func (a *specializedACPAdapter) canonicalLegacyEvent(ev harness.Event) harness.Event {
	cfg, ok := ev.(harness.SessionConfigChanged)
	if !ok {
		return ev
	}
	return a.canonicalSessionConfig(cfg)
}

func (a *specializedACPAdapter) canonicalSessionPermissionID(id harness.PermissionModeID) harness.PermissionModeID {
	if strings.TrimSpace(string(id)) == "" {
		return id
	}
	raw := strings.TrimSpace(string(id))
	low := strings.ToLower(raw)
	switch a.spec.provider {
	case ProviderMiMoCode:
		if strings.HasPrefix(low, miMoAgentPrefix) {
			return harness.PermissionModeID(miMoAgentPrefix + strings.TrimSpace(raw[len(miMoAgentPrefix):]))
		}
		return harness.PermissionModeID(WorkspaceMode(ProviderMiMoCode, raw, false))
	case ProviderKimi:
		switch low {
		case "auto", "full-auto", "never-ask", "never_ask":
			return harness.PermissionModeID(ModeKimiNeverAsk)
		case "yolo":
			return harness.PermissionModeID(ModeKimiYolo)
		case "default", "ask", "manual":
			return harness.PermissionModeID(ModeKimiDefault)
		case "plan":
			return harness.PermissionModeID(ModeKimiPlan)
		}
	case ProviderDSH:
		switch low {
		case "ask", "default", "manual", "guarded":
			return harness.PermissionModeID(ModeAsk)
		}
	case ProviderDroid:
		switch low {
		case "auto-medium", "auto_medium", "medium", "auto":
			return harness.PermissionModeID(ModeDroidAutoMedium)
		case "auto-low", "auto_low", "low":
			return harness.PermissionModeID(ModeDroidAutoLow)
		case "auto-high", "auto_high", "high", "yolo":
			return harness.PermissionModeID(ModeDroidAutoHigh)
		case "normal", "default", "off", "ask", "read-only":
			return harness.PermissionModeID(ModeDroidNormal)
		case "spec", "plan", "use-spec":
			return harness.PermissionModeID(ModeDroidSpec)
		}
	}
	return harness.PermissionModeID(raw)
}

func (a *specializedACPAdapter) canonicalSessionConfig(cfg harness.SessionConfigChanged) harness.SessionConfigChanged {
	cfg.CurrentPermissionMode = a.canonicalSessionPermissionID(cfg.CurrentPermissionMode)
	if len(cfg.PermissionModes) > 0 {
		base := a.permissionOptionTraitMap()
		out := make([]harness.PermissionModeOption, len(cfg.PermissionModes))
		for i, opt := range cfg.PermissionModes {
			opt.ID = a.canonicalSessionPermissionID(opt.ID)
			opt = a.enrichPermissionOption(opt, base)
			out[i] = opt
		}
		cfg.PermissionModes = out
	}
	return cfg
}

func (a *specializedACPAdapter) ReleaseThread(ctx context.Context, threadID string) {
	if recorder, ok := a.synthetic.(syntheticReleaseRecorder); ok {
		recorder.RecordSyntheticRelease(threadID)
	}
	if a.runtime != nil && a.runtime.runner != nil {
		a.runtime.runner.CloseThread(threadID)
	}
}

func (a *specializedACPAdapter) ResolveInteraction(ctx context.Context, ref harness.InteractionRef, response harness.InteractionResponse) (harness.ResolutionStatus, error) {
	return a.hub.resolve(ctx, ref, response)
}

func (a *specializedACPAdapter) SubscribeInteractions(observer func(harness.InteractionRequest)) func() {
	return a.hub.subscribe(observer)
}

func (a *specializedACPAdapter) ListNativeSessions(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if !a.caps.NativeSessions.List {
		return nil, harness.ErrUnsupported
	}
	return nil, harness.ErrUnsupported
}

func (a *specializedACPAdapter) ExportSession(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
	if err := contextError(ctx); err != nil {
		return harness.SessionTranscript{}, err
	}
	if !a.caps.NativeSessions.Export {
		return harness.SessionTranscript{}, harness.ErrUnsupported
	}
	if ref.Harness != a.id || strings.TrimSpace(ref.ID) == "" || strings.ContainsAny(ref.ID, `/\`) {
		return harness.SessionTranscript{}, harness.ErrInvalidSession
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		legacy SessionTranscript
		err    error
	)
	if a.loadTranscript != nil {
		legacy, err = a.loadTranscript(ctx, ref)
	} else {
		legacy, err = a.defaultLoadTranscript(ctx, ref)
	}
	if err != nil {
		if errors.Is(err, harness.ErrSessionNotFound) || errors.Is(err, os.ErrNotExist) || sessionNotFoundText(err) {
			return harness.SessionTranscript{}, harness.ErrSessionNotFound
		}
		return harness.SessionTranscript{}, err
	}
	if len(legacy.Turns) == 0 && strings.TrimSpace(legacy.Title) == "" {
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
	a.mu.Lock()
	a.knownSessions[ref.ID] = struct{}{}
	a.mu.Unlock()
	return harness.SessionTranscript{
		Ref:   ref,
		Title: title,
		Turns: turns,
	}, nil
}

func sessionNotFoundText(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "not found") || strings.Contains(text, "unknown session") || strings.Contains(text, "no such session")
}

func (a *specializedACPAdapter) defaultLoadTranscript(ctx context.Context, ref harness.SessionRef) (SessionTranscript, error) {
	bin, _ := a.resolveBinary()
	if strings.TrimSpace(bin) == "" {
		return SessionTranscript{SessionID: ref.ID}, nil
	}
	a.mu.Lock()
	workspace := a.sessionWorkspace[ref.ID]
	a.mu.Unlock()
	legacy, err := LoadSessionTranscript(ctx, SessionHistoryRequest{
		Provider:     a.spec.provider,
		WorktreePath: workspace,
		SessionID:    ref.ID,
		CLI: CLIStatus{
			Provider:  a.spec.provider,
			Binary:    BinaryName(a.spec.provider),
			Installed: true,
			Path:      bin,
		},
	})
	if err != nil {
		if ctxErr := contextError(ctx); ctxErr != nil {
			return SessionTranscript{}, ctxErr
		}
		return SessionTranscript{}, fmt.Errorf("%w: %v", harness.ErrSessionNotFound, err)
	}
	return legacy, nil
}

func (a *specializedACPAdapter) Close(ctx context.Context) error {
	if a.runtime != nil {
		return a.runtime.close()
	}
	return nil
}
