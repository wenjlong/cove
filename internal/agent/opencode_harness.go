package agent

import (
	"context"
	"strings"

	"cove/internal/harness"
)

func init() {
	registerHarnessAdapter(harness.ID(ProviderOpenCode), func(rt *adapterRuntime) harness.Adapter {
		return newOpenCodeHarnessAdapter(opencodeAdapterOptions{runtime: rt})
	})
}

type opencodeAdapterOptions struct {
	runtime             *adapterRuntime
	synthetic           SyntheticTurn
	start               func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	startWithPool       func(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	fetchModels         func(ctx context.Context, workspaceDir string) []ModelChoice
	probeWorkspaceModes func(ctx context.Context, bin, cwd string) ([]PermissionOption, error)
	listNativeSessions  func(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error)
	exportNativeSession func(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error)
	sessionExists       func(ctx context.Context, sessionID, workspaceDir string) bool
}

func newOpenCodeHarnessAdapter(opts opencodeAdapterOptions) *acpGeneralAdapter {
	return newACPGeneralAdapter(acpGeneralOptions{
		runtime:             opts.runtime,
		provider:            ProviderOpenCode,
		synthetic:           opts.synthetic,
		start:               opts.start,
		startWithPool:       opts.startWithPool,
		fetchModels:         opts.fetchModels,
		probeWorkspaceModes: opts.probeWorkspaceModes,
		listNativeSessions:  opts.listNativeSessions,
		exportNativeSession: opts.exportNativeSession,
		sessionExists:       opts.sessionExists,
	})
}

func openCodeStaticPermissionModes() []harness.PermissionModeOption {
	choices := PermissionChoices(ProviderOpenCode)
	defaultMode := DefaultPermissionMode(ProviderOpenCode)
	out := make([]harness.PermissionModeOption, 0, len(choices))
	for _, choice := range choices {
		out = append(out, permissionOptionToHarness(choice, ProviderOpenCode, defaultMode))
	}
	return out
}

func (a *acpGeneralAdapter) openCodePermissionModeOptions(ctx context.Context, scope harness.CatalogScope) []harness.PermissionModeOption {
	base := openCodeStaticPermissionModes()
	out := make([]harness.PermissionModeOption, 0, len(base)+4)
	seen := map[string]bool{}
	add := func(option harness.PermissionModeOption) {
		if option.ID == "" {
			return
		}
		key := strings.ToLower(string(option.ID))
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, option)
	}
	for _, option := range base {
		add(option)
	}

	key := commandCacheKey(scope.WorkspaceDir)
	a.mu.Lock()
	observed := append([]harness.PermissionModeOption(nil), a.observedModes[key]...)
	if len(observed) == 0 && key == "" {
		observed = append(observed, a.lastModes...)
	}
	probed, hasProbed := a.probedModes[key]
	probed = append([]harness.PermissionModeOption(nil), probed...)
	a.mu.Unlock()

	if len(observed) > 0 {
		for _, option := range observed {
			add(withModeTraits(a, ensureOpenCodeModeOption(option)))
		}
	}
	if !hasProbed && strings.TrimSpace(scope.WorkspaceDir) != "" {
		probed = a.probeOpenCodeWorkspaceModes(ctx, scope.WorkspaceDir)
		a.mu.Lock()
		a.probedModes[key] = probed
		a.mu.Unlock()
	}
	for _, option := range probed {
		add(withModeTraits(a, ensureOpenCodeModeOption(option)))
	}
	return out
}

func ensureOpenCodeModeOption(option harness.PermissionModeOption) harness.PermissionModeOption {
	if option.Label == "" {
		option.Label = string(option.ID)
	}
	return option
}

func (a *acpGeneralAdapter) probeOpenCodeWorkspaceModes(ctx context.Context, workspaceDir string) []harness.PermissionModeOption {
	probe := a.probeWorkspaceModes
	if probe == nil {
		bin := a.binPathIfExists()
		if bin == "" {
			return nil
		}
		probe = func(ctx context.Context, bin, cwd string) ([]PermissionOption, error) {
			return FetchOpenCodeModes(ctx, bin, cwd)
		}
		raw, err := probe(ctx, bin, workspaceDir)
		if err != nil || len(raw) == 0 {
			return nil
		}
		return openCodeWorkspaceModeOptions(raw)
	}
	bin := a.binPathIfExists()
	raw, err := probe(ctx, bin, workspaceDir)
	if err != nil || len(raw) == 0 {
		return nil
	}
	return openCodeWorkspaceModeOptions(raw)
}

func openCodeWorkspaceModeOptions(raw []PermissionOption) []harness.PermissionModeOption {
	encoded := WorkspacePermissions(ProviderOpenCode, raw)
	out := make([]harness.PermissionModeOption, 0, len(encoded))
	for _, option := range encoded {
		if option.ID == "" {
			continue
		}
		out = append(out, permissionOptionToHarness(option, ProviderOpenCode, DefaultPermissionMode(ProviderOpenCode)))
	}
	return out
}

func normalizeOpenCodePermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", nil
	}
	low := strings.ToLower(value)
	if strings.HasPrefix(low, openCodeAgentPrefix) || strings.HasPrefix(low, openCodeAutoPrefix) {
		return harness.PermissionModeID(value), nil
	}
	aliases := map[string]string{
		"build":              string(ModeOpenCodeBuild),
		"plan":               string(ModeOpenCodePlan),
		"allow-all":          string(ModeOpenCodeAllowAll),
		"allow_all":          string(ModeOpenCodeAllowAll),
		"allowall":           string(ModeOpenCodeAllowAll),
		"bypass":             string(ModeOpenCodeAllowAll),
		"bypasspermissions":  string(ModeOpenCodeAllowAll),
		"bypass-permissions": string(ModeOpenCodeAllowAll),
		"yolo":               string(ModeOpenCodeAllowAll),
		"read-only":          string(ModeOpenCodePlan),
		"readonly":           string(ModeOpenCodePlan),
		"plan-only":          string(ModeOpenCodePlan),
		"plan_only":          string(ModeOpenCodePlan),
		"ask":                string(ModeOpenCodeBuild),
		"manual":             string(ModeOpenCodeBuild),
		"default":            string(ModeOpenCodeBuild),
		"guarded":            string(ModeOpenCodeBuild),
		"auto":               string(ModeOpenCodeBuild),
	}
	return normalizePermissionModeAgainstCatalog(raw, catalog, aliases)
}

func (a *acpGeneralAdapter) defaultOpenCodeModels(ctx context.Context, workspaceDir string) []ModelChoice {
	if bin := a.binPathIfExists(); bin != "" {
		if models, err := fetchCLIModels(ctx, ProviderOpenCode, bin, workspaceDir, standardEfforts(false)); err == nil && len(models) > 0 {
			return models
		}
	}
	return DefaultModels(ProviderOpenCode)
}

func normalizeOpenCodeModel(ctx context.Context, a *acpGeneralAdapter, raw harness.ModelID, workspaceDir string, catalog harness.Catalog) (harness.ModelID, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", nil
	}
	if id, err := normalizeModelOption(harness.ModelID(value), catalog); err == nil {
		return id, nil
	}
	// Old persisted values may carry the concrete "#variant" model ID.
	if base, _, ok := strings.Cut(value, "#"); ok {
		if baseID, err := normalizeModelOption(harness.ModelID(base), catalog); err == nil {
			return baseID, nil
		}
	}
	for _, choice := range a.modelChoices(ctx, workspaceDir) {
		id := strings.TrimSpace(choice.ID)
		if id == "" {
			id = "default"
		}
		for _, effort := range choice.Efforts {
			if effort.ModelID != "" && strings.EqualFold(effort.ModelID, value) {
				if normalized, err := normalizeModelOption(harness.ModelID(id), catalog); err == nil {
					return normalized, nil
				}
			}
		}
	}
	return "", harness.ErrInvalidOption
}

func splitOpenCodeModelVariant(raw harness.ModelID) (harness.ModelID, harness.EffortID, bool) {
	value := strings.TrimSpace(string(raw))
	base, variant, ok := strings.Cut(value, "#")
	if !ok || strings.TrimSpace(base) == "" || strings.TrimSpace(variant) == "" {
		return "", "", false
	}
	return harness.ModelID(strings.TrimSpace(base)), harness.EffortID(strings.TrimSpace(variant)), true
}
