package agent

import (
	"context"
	"strings"

	"cove/internal/harness"
)

func init() {
	registerHarnessAdapter(harness.ID(ProviderHermes), func(rt *adapterRuntime) harness.Adapter {
		return newHermesHarnessAdapter(hermesAdapterOptions{runtime: rt})
	})
}

type hermesAdapterOptions struct {
	runtime             *adapterRuntime
	synthetic           SyntheticTurn
	start               func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	startWithPool       func(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	fetchModels         func(ctx context.Context, workspaceDir string) []ModelChoice
	listNativeSessions  func(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error)
	exportNativeSession func(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error)
	sessionExists       func(ctx context.Context, sessionID, workspaceDir string) bool
}

func newHermesHarnessAdapter(opts hermesAdapterOptions) *acpGeneralAdapter {
	return newACPGeneralAdapter(acpGeneralOptions{
		runtime:             opts.runtime,
		provider:            ProviderHermes,
		synthetic:           opts.synthetic,
		start:               opts.start,
		startWithPool:       opts.startWithPool,
		fetchModels:         opts.fetchModels,
		listNativeSessions:  opts.listNativeSessions,
		exportNativeSession: opts.exportNativeSession,
		sessionExists:       opts.sessionExists,
	})
}

func hermesPermissionModeOptions() []harness.PermissionModeOption {
	choices := PermissionChoices(ProviderHermes)
	defaultMode := DefaultPermissionMode(ProviderHermes)
	out := make([]harness.PermissionModeOption, 0, len(choices))
	for _, choice := range choices {
		option := permissionOptionToHarness(choice, ProviderHermes, defaultMode)
		// Hermes "Ask (Default)" prompts for approval before edits; it is not a
		// read-only planning mode.
		option.ReadOnly = false
		out = append(out, option)
	}
	return out
}

func normalizeHermesPermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	aliases := map[string]string{
		"accept-edits":       string(ModeHermesAcceptEdits),
		"accept_edits":       string(ModeHermesAcceptEdits),
		"acceptedits":        string(ModeHermesAcceptEdits),
		"workspace-write":    string(ModeHermesAcceptEdits),
		"edit":               string(ModeHermesAcceptEdits),
		"auto":               string(ModeHermesAcceptEdits),
		"default":            string(ModeHermesDefault),
		"ask":                string(ModeHermesDefault),
		"manual":             string(ModeHermesDefault),
		"guarded":            string(ModeHermesDefault),
		"plan":               string(ModeHermesDefault),
		"plan-only":          string(ModeHermesDefault),
		"read-only":          string(ModeHermesDefault),
		"readonly":           string(ModeHermesDefault),
		"dontask":            string(ModeHermesDontAsk),
		"dont-ask":           string(ModeHermesDontAsk),
		"dont_ask":           string(ModeHermesDontAsk),
		"yolo":               string(ModeHermesYolo),
		"bypass":             string(ModeHermesYolo),
		"bypasspermissions":  string(ModeHermesYolo),
		"bypass-permissions": string(ModeHermesYolo),
		"allow-all":          string(ModeHermesYolo),
		"allowall":           string(ModeHermesYolo),
	}
	return normalizePermissionModeAgainstCatalog(raw, catalog, aliases)
}

func defaultHermesModels() []ModelChoice {
	if models, err := FetchHermesModels(); err == nil && len(models) > 0 {
		return models
	}
	return DefaultModels(ProviderHermes)
}

func normalizeHermesModel(ctx context.Context, _ *acpGeneralAdapter, raw harness.ModelID, _ string, catalog harness.Catalog) (harness.ModelID, error) {
	return normalizeModelOption(raw, catalog)
}

func hermesDefaultServiceTiers() []harness.ServiceTierOption {
	return []harness.ServiceTierOption{
		{ID: "normal", Label: localizedEnglish("speed.standard")},
		{ID: "fast", Label: localizedEnglish("speed.fast")},
		{ID: "ultrafast", Label: localizedEnglish("speed.ultrafast")},
		{ID: "auto", Label: localizedEnglish("speed.auto")},
		{ID: "cold", Label: localizedEnglish("speed.cold")},
	}
}

func normalizeHermesServiceTier(raw harness.ServiceTierID, catalog harness.Catalog) (harness.ServiceTierID, error) {
	value := strings.ToLower(strings.TrimSpace(string(raw)))
	if value == "" {
		return "", nil
	}
	canonical := value
	switch value {
	case "standard", "normal-mode", "normal_mode":
		canonical = "normal"
	case "fast-mode", "fastmode":
		canonical = "fast"
	}
	for _, tier := range catalog.ServiceTiers {
		if strings.EqualFold(string(tier.ID), canonical) {
			return tier.ID, nil
		}
	}
	return "", harness.ErrInvalidOption
}
