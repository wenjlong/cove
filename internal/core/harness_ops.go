package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/i18n"
)

var (
	// ErrHarnessRegistryRequired is returned when an Engine is constructed
	// without an injected Harness Registry.
	ErrHarnessRegistryRequired = errors.New("core: harness registry is required")
	// ErrHostMaintenanceUnavailable is returned when a host maintenance action
	// is requested without a configured HostMaintenance port.
	ErrHostMaintenanceUnavailable = errors.New("host maintenance is not configured")
)

func resolveHarnessFromRegistry(reg harness.Registry, raw string) (harness.Adapter, error) {
	if reg == nil {
		return nil, ErrHarnessRegistryRequired
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: %q", harness.ErrUnknownHarness, raw)
	}
	adapter, err := reg.Resolve(trimmed)
	if err != nil && strings.ToLower(trimmed) != trimmed {
		if lower, lowerErr := reg.Resolve(strings.ToLower(trimmed)); lowerErr == nil {
			adapter, err = lower, nil
		}
	}
	if err != nil {
		if errors.Is(err, harness.ErrUnknownHarness) {
			return nil, fmt.Errorf("%w: %q", harness.ErrUnknownHarness, trimmed)
		}
		return nil, err
	}
	if adapter == nil {
		return nil, fmt.Errorf("%w: %q", harness.ErrUnknownHarness, trimmed)
	}
	return adapter, nil
}

func (e *Engine) resolveHarness(raw string) (harness.Adapter, error) {
	if e == nil {
		return nil, ErrHarnessRegistryRequired
	}
	return resolveHarnessFromRegistry(e.harnesses, raw)
}

func (e *Engine) harnessCatalog(ctx context.Context, adapter harness.Adapter, scope harness.CatalogScope) (harness.Catalog, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	catalog, err := adapter.Catalog(ctx, scope)
	if err != nil {
		return harness.Catalog{}, fmt.Errorf("harness %s catalog: %w", adapter.ID(), err)
	}
	return catalog, nil
}

func normalizeHarnessSelection(ctx context.Context, adapter harness.Adapter, scope harness.CatalogScope, in harness.OptionSelection) (harness.OptionSelection, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if normalizer, ok := adapter.(harness.OptionNormalizer); ok {
		out, err := normalizer.NormalizeOptions(ctx, scope, in)
		if err != nil {
			return harness.OptionSelection{}, fmt.Errorf("harness %s options: %w", adapter.ID(), err)
		}
		return out, nil
	}
	catalog, err := adapter.Catalog(ctx, scope)
	if err != nil {
		return harness.OptionSelection{}, fmt.Errorf("harness %s catalog: %w", adapter.ID(), err)
	}
	return normalizeSelectionFromCatalog(catalog, in)
}

func (e *Engine) normalizeThreadSelection(ctx context.Context, adapter harness.Adapter, scope harness.CatalogScope, in harness.OptionSelection, fillDefaultPermission bool) (harness.OptionSelection, error) {
	normalized, err := normalizeHarnessSelection(ctx, adapter, scope, in)
	if err != nil {
		return harness.OptionSelection{}, err
	}
	if fillDefaultPermission && strings.TrimSpace(string(normalized.PermissionMode)) == "" {
		catalog, err := e.harnessCatalog(ctx, adapter, scope)
		if err != nil {
			return harness.OptionSelection{}, err
		}
		normalized.PermissionMode = defaultPermissionModeOption(catalog)
	}
	return normalized, nil
}

func normalizeSelectionFromCatalog(catalog harness.Catalog, in harness.OptionSelection) (harness.OptionSelection, error) {
	out := in
	out.LegacyMode = nil
	matchFold := func(raw, candidate string) bool {
		return raw != "" && strings.EqualFold(strings.TrimSpace(raw), strings.TrimSpace(candidate))
	}
	if strings.TrimSpace(string(in.Model)) != "" {
		found := harness.ModelID("")
		for _, model := range catalog.Models {
			if matchFold(string(in.Model), string(model.ID)) || matchFold(string(in.Model), model.Label) {
				found = model.ID
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, fmt.Errorf("%w: model %q", harness.ErrInvalidOption, in.Model)
		}
		out.Model = found
	}
	if strings.TrimSpace(string(in.Effort)) != "" {
		found := harness.EffortID("")
		for _, model := range catalog.Models {
			if out.Model != "" && model.ID != out.Model {
				continue
			}
			for _, effort := range model.Efforts {
				if matchFold(string(in.Effort), string(effort.ID)) || matchFold(string(in.Effort), effort.Label) {
					found = effort.ID
					break
				}
			}
			if found != "" {
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, fmt.Errorf("%w: effort %q", harness.ErrInvalidOption, in.Effort)
		}
		out.Effort = found
	}
	modeRaw := in.PermissionMode
	if strings.TrimSpace(string(modeRaw)) == "" && in.LegacyMode != nil {
		if *in.LegacyMode == 0 {
			out.PermissionMode = defaultPermissionModeOption(catalog)
			modeRaw = ""
		} else {
			return harness.OptionSelection{}, fmt.Errorf("%w: legacy permission mode %d", harness.ErrInvalidOption, *in.LegacyMode)
		}
	}
	if strings.TrimSpace(string(modeRaw)) != "" {
		found := harness.PermissionModeID("")
		for _, option := range catalog.PermissionModes {
			if matchFold(string(modeRaw), string(option.ID)) || matchFold(string(modeRaw), option.Label) {
				found = option.ID
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, fmt.Errorf("%w: permission mode %q", harness.ErrInvalidOption, modeRaw)
		}
		out.PermissionMode = found
	}
	if strings.TrimSpace(string(in.ServiceTier)) != "" {
		found := harness.ServiceTierID("")
		for _, tier := range catalog.ServiceTiers {
			if matchFold(string(in.ServiceTier), string(tier.ID)) || matchFold(string(in.ServiceTier), tier.Label) {
				found = tier.ID
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, fmt.Errorf("%w: service tier %q", harness.ErrInvalidOption, in.ServiceTier)
		}
		out.ServiceTier = found
	}
	if strings.TrimSpace(string(in.ContextWindow)) != "" {
		found := harness.ContextWindowID("")
		for _, window := range catalog.ContextWindows {
			if matchFold(string(in.ContextWindow), string(window.ID)) || matchFold(string(in.ContextWindow), window.Label) {
				found = window.ID
				break
			}
		}
		if found == "" {
			return harness.OptionSelection{}, fmt.Errorf("%w: context window %q", harness.ErrInvalidOption, in.ContextWindow)
		}
		out.ContextWindow = found
	}
	return out, nil
}

func defaultPermissionModeOption(catalog harness.Catalog) harness.PermissionModeID {
	for _, option := range catalog.PermissionModes {
		if option.Default {
			return option.ID
		}
	}
	if len(catalog.PermissionModes) > 0 {
		return catalog.PermissionModes[0].ID
	}
	return ""
}

func (e *Engine) normalizePermissionInput(ctx context.Context, adapter harness.Adapter, scope harness.CatalogScope, raw string) (harness.PermissionModeID, error) {
	in := harness.OptionSelection{}
	if strings.TrimSpace(raw) != "" {
		in.PermissionMode = harness.PermissionModeID(raw)
	}
	normalized, err := normalizeHarnessSelection(ctx, adapter, scope, in)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(normalized.PermissionMode)) != "" {
		return normalized.PermissionMode, nil
	}
	catalog, err := e.harnessCatalog(ctx, adapter, scope)
	if err != nil {
		return "", err
	}
	return defaultPermissionModeOption(catalog), nil
}

// catalogModelOptions converts adapter catalog models to the wire DTO shape.
func catalogModelOptions(models []harness.ModelOption) []ModelOption {
	out := make([]ModelOption, 0, len(models))
	for _, model := range models {
		efforts := make([]string, 0, len(model.Efforts))
		for _, effort := range model.Efforts {
			if id := strings.TrimSpace(string(effort.ID)); id != "" {
				efforts = append(efforts, id)
			}
		}
		out = append(out, ModelOption{
			ID:            string(model.ID),
			Label:         model.Label,
			DefaultEffort: string(model.DefaultEffort),
			Efforts:       efforts,
		})
	}
	return out
}

// catalogPermissionOptions converts adapter catalog permission modes to the
// wire DTO shape, localizing LabelKey when a translation is available.
func catalogPermissionOptions(options []harness.PermissionModeOption, translate func(string) string) []PermissionOption {
	out := make([]PermissionOption, 0, len(options))
	for _, option := range options {
		label := option.Label
		if option.LabelKey != "" && translate != nil {
			if translated := translate(option.LabelKey); translated != "" && translated != option.LabelKey {
				label = translated
			}
		}
		if strings.TrimSpace(label) == "" {
			label = string(option.ID)
		}
		out = append(out, PermissionOption{
			ID:    agent.PermissionMode(option.ID),
			Label: label,
		})
	}
	return out
}

type harnessRuntimeInfo struct {
	adapter harness.Adapter
	status  harness.Status
	caps    harness.Capabilities
	catalog harness.Catalog
}

func (e *Engine) loadHarnessRuntimeInfo(ctx context.Context, scope harness.CatalogScope) []harnessRuntimeInfo {
	if e == nil || e.harnesses == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	adapters := e.harnesses.All()
	out := make([]harnessRuntimeInfo, 0, len(adapters))
	for _, adapter := range adapters {
		if adapter == nil {
			continue
		}
		info := harnessRuntimeInfo{
			adapter: adapter,
			status:  adapter.Status(ctx),
			caps:    adapter.Capabilities(),
		}
		if catalog, err := adapter.Catalog(ctx, scope); err == nil {
			info.catalog = catalog
		}
		out = append(out, info)
	}
	return out
}

func (e *Engine) agentCatalogFromRuntimeLocked(infos []harnessRuntimeInfo) []AgentInfo {
	enabledSet := map[string]bool{}
	for _, raw := range e.prefs.EnabledAgents {
		id := strings.ToLower(strings.TrimSpace(raw))
		if adapter, err := resolveHarnessFromRegistry(e.harnesses, raw); err == nil {
			id = string(adapter.ID())
		}
		if id != "" {
			enabledSet[id] = true
		}
	}
	translate := func(key string) string { return i18n.T(e.prefs.Locale, key) }
	out := make([]AgentInfo, 0, len(infos))
	for _, info := range infos {
		id := string(info.adapter.ID())
		display := info.adapter.Display()
		enabled := len(enabledSet) == 0 || enabledSet[id]
		defaultModel := ""
		if e.prefs.DefaultModels != nil {
			defaultModel = e.prefs.DefaultModels[id]
		}
		out = append(out, AgentInfo{
			ID:                id,
			Name:              display.Name,
			Label:             display.Label,
			Enabled:           enabled,
			Installed:         info.status.Installed,
			DefaultModel:      defaultModel,
			Models:            catalogModelOptions(info.catalog.Models),
			Permissions:       catalogPermissionOptions(info.catalog.PermissionModes, translate),
			AvailableCommands: e.cachedCommandsLocked(id, ""),
		})
	}
	return out
}

func (e *Engine) normalizeSavedThreadOptions(st *config.SavedThread) {
	if e == nil || e.harnesses == nil || st == nil {
		return
	}
	adapter, err := resolveHarnessFromRegistry(e.harnesses, st.Provider)
	if err != nil {
		return
	}
	st.Provider = string(adapter.ID())
	in := harness.OptionSelection{
		Model:          harness.ModelID(strings.TrimSpace(st.ModelID)),
		Effort:         harness.EffortID(strings.TrimSpace(st.Effort)),
		PermissionMode: harness.PermissionModeID(strings.TrimSpace(st.ModeKey)),
		ServiceTier:    harness.ServiceTierID(strings.TrimSpace(st.ServiceTier)),
		ContextWindow:  harness.ContextWindowID(strings.TrimSpace(st.ContextWindowID)),
	}
	if strings.TrimSpace(st.ModeKey) == "" {
		legacy := st.Mode
		in.LegacyMode = &legacy
	}
	normalized, err := normalizeHarnessSelection(context.Background(), adapter, harness.CatalogScope{WorkspaceDir: st.WorktreePath}, in)
	if err != nil {
		return
	}
	st.ModelID = string(normalized.Model)
	st.Effort = string(normalized.Effort)
	if strings.TrimSpace(string(normalized.PermissionMode)) != "" {
		st.ModeKey = string(normalized.PermissionMode)
	}
	st.ServiceTier = string(normalized.ServiceTier)
	st.ContextWindowID = string(normalized.ContextWindow)
}

// normalizeThreadRecordFieldsBestEffort canonicalizes legacy aliases/option
// IDs on desktop-adopted records without rejecting unrecognized persisted
// values; turns and explicit mutations still validate strictly.
func (e *Engine) normalizeThreadRecordFieldsBestEffort(provider *string, worktree string, modelID, effort, permission, serviceTier, contextWindow *string) {
	if e == nil || e.harnesses == nil {
		return
	}
	adapter, err := resolveHarnessFromRegistry(e.harnesses, *provider)
	if err != nil {
		return
	}
	*provider = string(adapter.ID())
	in := harness.OptionSelection{
		Model:          harness.ModelID(strings.TrimSpace(*modelID)),
		Effort:         harness.EffortID(strings.TrimSpace(*effort)),
		PermissionMode: harness.PermissionModeID(strings.TrimSpace(*permission)),
		ServiceTier:    harness.ServiceTierID(strings.TrimSpace(*serviceTier)),
		ContextWindow:  harness.ContextWindowID(strings.TrimSpace(*contextWindow)),
	}
	if in.Model == "" && in.Effort == "" && in.PermissionMode == "" && in.ServiceTier == "" && in.ContextWindow == "" {
		return
	}
	normalized, err := normalizeHarnessSelection(context.Background(), adapter, harness.CatalogScope{WorkspaceDir: worktree}, in)
	if err != nil {
		return
	}
	*modelID = string(normalized.Model)
	*effort = string(normalized.Effort)
	*permission = string(normalized.PermissionMode)
	*serviceTier = string(normalized.ServiceTier)
	*contextWindow = string(normalized.ContextWindow)
}

func normalizePrefsHarnessSettings(prefs *config.Preferences, reg harness.Registry) {
	if prefs == nil || reg == nil {
		return
	}
	if len(prefs.EnabledAgents) > 0 {
		out := make([]string, 0, len(prefs.EnabledAgents))
		for _, raw := range prefs.EnabledAgents {
			id := strings.TrimSpace(raw)
			if adapter, err := resolveHarnessFromRegistry(reg, raw); err == nil {
				id = string(adapter.ID())
			}
			if id != "" {
				out = append(out, id)
			}
		}
		prefs.EnabledAgents = out
	}
	if len(prefs.DefaultModels) > 0 {
		out := make(map[string]string, len(prefs.DefaultModels))
		for rawID, rawModel := range prefs.DefaultModels {
			id := strings.TrimSpace(rawID)
			value := strings.TrimSpace(rawModel)
			if adapter, err := resolveHarnessFromRegistry(reg, rawID); err == nil {
				id = string(adapter.ID())
				if value != "" {
					if normalized, normErr := normalizeHarnessSelection(context.Background(), adapter, harness.CatalogScope{}, harness.OptionSelection{Model: harness.ModelID(value)}); normErr == nil {
						value = string(normalized.Model)
					}
				}
			}
			if strings.TrimSpace(id) != "" {
				out[id] = value
			}
		}
		prefs.DefaultModels = out
	}
}
