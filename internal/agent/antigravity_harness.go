package agent

import (
	"context"
	"os/exec"
	"strings"

	"cove/internal/harness"
	"cove/internal/process"
)

func init() {
	registerHarnessAdapter(harness.ID(ProviderAntigravity), func(rt *adapterRuntime) harness.Adapter {
		return newAntigravityHarnessAdapter(antigravityAdapterOptions{runtime: rt})
	})
}

type antigravityAdapterOptions struct {
	runtime             *adapterRuntime
	synthetic           SyntheticTurn
	start               func(ctx context.Context, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	startWithPool       func(ctx context.Context, pool *acpSessionPool, binPath string, req RunRequest, onEvent func(Event)) (*RunHandle, error)
	fetchModels         func(ctx context.Context, workspaceDir string) []ModelChoice
	listNativeSessions  func(ctx context.Context, q harness.NativeSessionQuery) ([]harness.NativeSessionSummary, error)
	exportNativeSession func(ctx context.Context, ref harness.SessionRef) (harness.SessionTranscript, error)
	sessionExists       func(ctx context.Context, sessionID, workspaceDir string) bool
}

func newAntigravityHarnessAdapter(opts antigravityAdapterOptions) *acpGeneralAdapter {
	return newACPGeneralAdapter(acpGeneralOptions{
		runtime:             opts.runtime,
		provider:            ProviderAntigravity,
		synthetic:           opts.synthetic,
		start:               opts.start,
		startWithPool:       opts.startWithPool,
		fetchModels:         opts.fetchModels,
		listNativeSessions:  opts.listNativeSessions,
		exportNativeSession: opts.exportNativeSession,
		sessionExists:       opts.sessionExists,
	})
}

func antigravityPermissionModeOptions() []harness.PermissionModeOption {
	choices := PermissionChoices(ProviderAntigravity)
	defaultMode := DefaultPermissionMode(ProviderAntigravity)
	out := make([]harness.PermissionModeOption, 0, len(choices))
	for _, choice := range choices {
		out = append(out, permissionOptionToHarness(choice, ProviderAntigravity, defaultMode))
	}
	return out
}

func normalizeAntigravityPermissionMode(raw harness.PermissionModeID, catalog harness.Catalog) (harness.PermissionModeID, error) {
	aliases := map[string]string{
		"auto":               string(ModeAgyAuto),
		"accept-edits":       string(ModeAgyAcceptEdits),
		"accept_edits":       string(ModeAgyAcceptEdits),
		"acceptedits":        string(ModeAgyAcceptEdits),
		"workspace-write":    string(ModeAgyAcceptEdits),
		"edit":               string(ModeAgyAcceptEdits),
		"manual":             string(ModeAgyAcceptEdits),
		"ask":                string(ModeAgyAcceptEdits),
		"plan":               string(ModeAgyPlan),
		"plan-only":          string(ModeAgyPlan),
		"plan_only":          string(ModeAgyPlan),
		"read-only":          string(ModeAgyPlan),
		"readonly":           string(ModeAgyPlan),
		"bypass":             string(ModeAgyBypass),
		"bypasspermissions":  string(ModeAgyBypass),
		"bypass-permissions": string(ModeAgyBypass),
		"yolo":               string(ModeAgyBypass),
		"allow-all":          string(ModeAgyBypass),
		"allowall":           string(ModeAgyBypass),
		"default":            string(ModeAgyAuto),
		"guarded":            string(ModeAgyAuto),
	}
	return normalizePermissionModeAgainstCatalog(raw, catalog, aliases)
}

func (a *acpGeneralAdapter) defaultAntigravityModels(ctx context.Context) []ModelChoice {
	if bin := a.binPathIfExists(); bin != "" {
		if models, err := fetchAntigravityModelsWithBin(ctx, bin); err == nil && len(models) > 0 {
			return models
		}
	}
	return DefaultModels(ProviderAntigravity)
}

func fetchAntigravityModelsWithBin(ctx context.Context, bin string) ([]ModelChoice, error) {
	runCtx, cancel := withProbeTimeout(ctx)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "models")
	process.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	parsed := ParseTabModels(string(out))
	if len(parsed) == 0 {
		return nil, nil
	}
	return append([]ModelChoice{{ID: "", Label: "Default (CLI)", IconKind: "antigravity"}}, parsed...), nil
}

func normalizeAntigravityModel(ctx context.Context, a *acpGeneralAdapter, raw harness.ModelID, workspaceDir string, catalog harness.Catalog) (harness.ModelID, error) {
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", nil
	}
	if id, err := normalizeModelOption(raw, catalog); err == nil {
		return id, nil
	}
	choiceID := ""
	baseIndexed := map[string]string{}
	for _, choice := range a.modelChoices(ctx, workspaceDir) {
		id := strings.TrimSpace(choice.ID)
		if id == "" {
			id = "default"
		}
		base, _ := splitEffortSuffix(id)
		if base != id {
			if _, ok := baseIndexed[base]; !ok {
				baseIndexed[base] = id
			}
		}
		for _, effort := range choice.Efforts {
			if effort.ModelID != "" && strings.EqualFold(effort.ModelID, value) {
				choiceID = id
				break
			}
		}
		if choiceID != "" {
			break
		}
	}
	if choiceID == "" {
		if id, ok := baseIndexed[strings.ToLower(value)]; ok {
			choiceID = id
		} else {
			for base, id := range baseIndexed {
				if strings.EqualFold(base, value) {
					choiceID = id
					break
				}
			}
		}
	}
	if choiceID != "" {
		if normalized, err := normalizeModelOption(harness.ModelID(choiceID), catalog); err == nil {
			return normalized, nil
		}
	}
	return "", harness.ErrInvalidOption
}
