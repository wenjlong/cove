package agent

import (
	"context"

	"cove/internal/harness"
)

func init() {
	registerHarnessAdapter(harness.ID(ProviderGrok), func(rt *adapterRuntime) harness.Adapter {
		return newGrokHarnessAdapter(grokAdapterOptions{runtime: rt})
	})
}

type grokAdapterOptions struct {
	runtime             *adapterRuntime
	synthetic           SyntheticTurn
	start               func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	fetchModels         func(ctx context.Context, workspaceDir string) []ModelChoice
	listNativeSessions  func(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error)
	exportNativeSession func(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error)
	sessionExists       func(ctx context.Context, sessionID, workspaceDir string) bool
}

func newGrokHarnessAdapter(opts grokAdapterOptions) *acpGeneralAdapter {
	return newACPGeneralAdapter(acpGeneralOptions{
		runtime:             opts.runtime,
		provider:            ProviderGrok,
		synthetic:           opts.synthetic,
		start:               opts.start,
		fetchModels:         opts.fetchModels,
		listNativeSessions:  opts.listNativeSessions,
		exportNativeSession: opts.exportNativeSession,
		sessionExists:       opts.sessionExists,
	})
}

func grokPermissionModeOptions() []harness.PermissionModeOption {
	choices := PermissionChoices(ProviderGrok)
	defaultMode := DefaultPermissionMode(ProviderGrok)
	out := make([]harness.PermissionModeOption, 0, len(choices))
	for _, choice := range choices {
		out = append(out, permissionOptionToHarness(choice, ProviderGrok, defaultMode))
	}
	return out
}

func normalizeGrokPermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	aliases := map[string]string{
		"ask":                string(ModeAsk),
		"default":            string(ModeAsk),
		"auto":               string(ModeAsk),
		"manual":             string(ModeAsk),
		"guarded":            string(ModeAsk),
		"plan":               string(ModeAsk),
		"plan-only":          string(ModeAsk),
		"read-only":          string(ModeAsk),
		"readonly":           string(ModeAsk),
		"build":              string(ModeAsk),
		"accept-edits":       string(ModeAsk),
		"acceptedits":        string(ModeAsk),
		"accept_edits":       string(ModeAsk),
		"workspace-write":    string(ModeAsk),
		"edit":               string(ModeAsk),
		"dontask":            string(ModeAsk),
		"dont-ask":           string(ModeAsk),
		"dont_ask":           string(ModeAsk),
		"bypass":             string(ModeAsk),
		"bypasspermissions":  string(ModeAsk),
		"bypass-permissions": string(ModeAsk),
		"yolo":               string(ModeAsk),
		"allow-all":          string(ModeAsk),
		"allowall":           string(ModeAsk),
	}
	return normalizePermissionModeAgainstCatalog(raw, catalog, aliases)
}

func (a *acpGeneralAdapter) defaultGrokModels(ctx context.Context, workspaceDir string) []ModelChoice {
	if bin := a.binPathIfExists(); bin != "" {
		if models, err := fetchACPCLIModels(ctx, ProviderGrok, bin, workspaceDir); err == nil && len(models) > 0 {
			return models
		}
	}
	return DefaultModels(ProviderGrok)
}

func normalizeGrokModel(ctx context.Context, _ *acpGeneralAdapter, raw harness.ModelID, _ string, catalog harness.Catalog) (harness.ModelID, error) {
	return normalizeModelOption(raw, catalog)
}
