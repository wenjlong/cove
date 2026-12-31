// Package agenttest provides deterministic test fixtures for Harness adapters.
// It is test support only: production code never imports it. Fixtures are built
// on harnesstest.Fake using production adapter metadata and catalog helpers so
// tests need no duplicated provider table or real CLIs.
package agenttest

import (
	"context"
	"strings"
	"sync"

	"cove/internal/agent"
	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
	"cove/internal/i18n"
)

type providerSpec struct {
	id      string
	name    string
	label   string
	aliases []string
}

var (
	specsOnce sync.Once
	specs     []providerSpec
)

func fixtureProviderSpecs() []providerSpec {
	specsOnce.Do(func() {
		registry := agent.NewHarnessRegistry(agent.RegistryOptions{DisableWSLProbe: true})
		for _, adapter := range registry.All() {
			display := adapter.Display()
			specs = append(specs, providerSpec{
				id:      string(adapter.ID()),
				name:    display.Name,
				label:   display.Label,
				aliases: append([]string(nil), adapter.Aliases()...),
			})
		}
		_ = registry.Close(context.Background())
	})
	return specs
}

var extraModelIDs = []string{
	"gpt-5", "gpt-5.2", "gpt-5.2-codex", "gpt-5.4", "gpt-5.5", "gpt-5.6", "gpt-5-codex",
	"mock-model", "mock-id", "model-1", "model-2", "model-3", "model-x", "observed-model",
	"claude-synthetic", "claude-sonnet", "claude-opus-4", "claude-opus-4-6",
	"gemini-4-neon", "gemini-4-neon-high", "gemini-4-neon-xhigh",
	"sample", "sample-other", "sample/acp", "synthetic-model", "example-model",
}

// NewRegistry returns a deterministic registry with one fake adapter per
// production Harness ID, mirroring production display metadata and catalogs so
// host tests keep exercising canonical identity and options.
func NewRegistry() harness.Registry {
	specs := fixtureProviderSpecs()
	adapters := make([]harness.Adapter, 0, len(specs))
	for _, spec := range specs {
		adapters = append(adapters, newProviderFake(spec))
	}
	return harnesstest.NewRegistry(adapters...)
}

// NewFakeFor returns a standalone fake adapter configured with the production
// fixture metadata and catalogs for one canonical Harness ID.
func NewFakeFor(id string) *harnesstest.Fake {
	for _, spec := range fixtureProviderSpecs() {
		if spec.id == id {
			return newProviderFake(spec)
		}
	}
	return nil
}

// NewRegistryWithFake returns the scripted fake adapter for id together with a
// deterministic fixture registry so tests can script sealed Harness events and
// inspect neutral TurnRequests directly.
func NewRegistryWithFake(id string) (*harnesstest.Fake, harness.Registry) {
	var target *harnesstest.Fake
	specs := fixtureProviderSpecs()
	adapters := make([]harness.Adapter, 0, len(specs))
	for _, spec := range specs {
		fake := newProviderFake(spec)
		if spec.id == id {
			target = fake
		}
		adapters = append(adapters, fake)
	}
	return target, harnesstest.NewRegistry(adapters...)
}

// NewScriptedRegistry returns the fixture registry with every adapter's turns
// driven by script and observed through record (test-only remote/UI fixtures).
func NewScriptedRegistry(script harnesstest.TurnScript, record func(harness.TurnRequest)) harness.Registry {
	specs := fixtureProviderSpecs()
	adapters := make([]harness.Adapter, 0, len(specs))
	for _, spec := range specs {
		adapters = append(adapters, &scriptedAdapter{Fake: newProviderFake(spec), script: script, record: record})
	}
	return harnesstest.NewRegistry(adapters...)
}

type scriptedAdapter struct {
	*harnesstest.Fake
	script harnesstest.TurnScript
	record func(harness.TurnRequest)
}

func (a *scriptedAdapter) BeginTurn(ctx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
	if a.record != nil {
		a.record(req)
	}
	a.Fake.QueueTurn(a.script)
	return a.Fake.BeginTurn(ctx, req, emit)
}

func newProviderFake(spec providerSpec) *harnesstest.Fake {
	provider := agent.Provider(spec.id)
	fake := harnesstest.NewFake()
	fake.HarnessID = harness.ID(spec.id)
	fake.AliasList = append([]string(nil), spec.aliases...)
	fake.DisplayInfo = harness.Display{Name: spec.name, Label: spec.label}
	fake.InstallStatus = harness.Status{}

	permissions := fixturePermissionModes(provider)
	models := fixtureModelOptions(provider)
	tiers := fixtureServiceTiers()
	windows := fixtureContextWindows()
	fake.CatalogData = harness.Catalog{
		PermissionModes: permissions,
		Models:          models,
		ServiceTiers:    tiers,
		ContextWindows:  windows,
		Goal:            fixtureGoalSupport(provider),
	}
	fake.CommandList = fixtureCommands(provider)
	fake.LegacyPermissionModes = fixtureLegacyPermissions(provider, permissions)
	fake.LegacyModels = fixtureLegacyModels(models)
	fake.LegacyEfforts = fixtureLegacyEfforts(models)
	fake.LegacyServiceTiers = map[string]harness.ServiceTierID{
		"standard-mode": "default",
		"fast-mode":     "fast",
		"fastmode":      "fast",
		"priority-mode": "priority",
		"standard":      "default",
	}
	fake.LegacyContextWindows = map[string]harness.ContextWindowID{
		"128k": "128k",
	}
	return fake
}

// fixtureCommands mirrors each production adapter's builtin slash commands so
// UI/remote fixtures see the same per-provider menu defaults.
func fixtureCommands(provider agent.Provider) []harness.Command {
	out := make([]harness.Command, 0, 3)
	if provider == agent.ProviderCodex {
		out = append(out, harness.Command{Name: "goal", Trigger: "/", Builtin: "goal"})
	}
	switch provider {
	case agent.ProviderClaude, agent.ProviderCodex, agent.ProviderPi:
		out = append(out, harness.Command{Name: "compact", Trigger: "/", Builtin: "compact"})
	}
	out = append(out, harness.Command{Name: "review", Trigger: "/", Builtin: "review"})
	return out
}

func fixturePermissionModes(provider agent.Provider) []harness.PermissionModeOption {
	choices := agent.PermissionChoices(provider)
	defaultMode := agent.DefaultPermissionMode(provider)
	out := make([]harness.PermissionModeOption, 0, len(choices))
	seen := map[harness.PermissionModeID]bool{}
	for _, choice := range choices {
		id := harness.PermissionModeID(choice.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		label := choice.Label
		if label == "" && choice.LabelKey != "" {
			label = i18n.T("en", choice.LabelKey)
			if label == choice.LabelKey {
				label = ""
			}
		}
		if label == "" {
			label = string(choice.ID)
		}
		readOnly := strings.Contains(strings.ToLower(string(choice.ID)), "plan") ||
			strings.Contains(strings.ToLower(string(choice.ID)), "read-only") ||
			strings.EqualFold(string(choice.ID), "spec")
		out = append(out, harness.PermissionModeOption{
			ID:                id,
			LabelKey:          choice.LabelKey,
			Label:             label,
			DescriptionKey:    choice.DescKey,
			Description:       choice.Description,
			Danger:            choice.Danger,
			Default:           choice.ID == defaultMode,
			AutoApprovesTools: agent.IsAutoApproveMode(provider, choice.ID),
			ReadOnly:          readOnly,
		})
	}
	return out
}

func fixtureModelOptions(provider agent.Provider) []harness.ModelOption {
	efforts := fixtureEfforts()
	choices := agent.DefaultModels(provider)
	out := make([]harness.ModelOption, 0, len(choices)+len(extraModelIDs))
	seen := map[harness.ModelID]bool{}
	add := func(id, label string, defaultEffort harness.EffortID, modelChoices []agent.EffortOption) {
		if id == "" {
			id = "default"
		}
		modelID := harness.ModelID(id)
		if seen[modelID] {
			return
		}
		seen[modelID] = true
		if strings.TrimSpace(label) == "" {
			label = id
		}
		effortOptions := []harness.EffortOption{}
		effortSeen := map[harness.EffortID]bool{}
		for _, effort := range modelChoices {
			level := harness.EffortID(strings.TrimSpace(effort.Level))
			if level == "" || effortSeen[level] {
				continue
			}
			effortSeen[level] = true
			effortLabel := strings.TrimSpace(effort.Label)
			if effortLabel == "" {
				effortLabel = agent.EffortDisplayLabel(string(level))
			}
			effortOptions = append(effortOptions, harness.EffortOption{ID: level, Label: effortLabel})
		}
		for _, effort := range efforts {
			if !effortSeen[effort.ID] {
				effortSeen[effort.ID] = true
				effortOptions = append(effortOptions, effort)
			}
		}
		if defaultEffort == "" || !effortSeen[defaultEffort] {
			defaultEffort = "medium"
		}
		out = append(out, harness.ModelOption{ID: modelID, Label: label, DefaultEffort: defaultEffort, Efforts: effortOptions})
	}
	for _, choice := range choices {
		add(choice.ID, choice.Label, harness.EffortID(choice.DefaultEffort), choice.Efforts)
	}
	for _, id := range extraModelIDs {
		add(id, id, "medium", nil)
	}
	return out
}

func fixtureEfforts() []harness.EffortOption {
	return []harness.EffortOption{
		{ID: "low", Label: "Low"},
		{ID: "medium", Label: "Medium"},
		{ID: "high", Label: "High"},
		{ID: "xhigh", Label: "Extra High"},
		{ID: "max", Label: "Max"},
	}
}

func fixtureServiceTiers() []harness.ServiceTierOption {
	return []harness.ServiceTierOption{
		{ID: "default", Label: "Default"},
		{ID: "fast", Label: "Fast"},
		{ID: "priority", Label: "Priority"},
		{ID: "standard", Label: "Standard"},
		{ID: "normal", Label: "Normal"},
		{ID: "ultrafast", Label: "Ultrafast"},
	}
}

func fixtureContextWindows() []harness.ContextWindowOption {
	return []harness.ContextWindowOption{
		{ID: "200k", Label: "200K"},
		{ID: "1m", Label: "1M"},
		{ID: "200000", Label: "200K"},
		{ID: "1000000", Label: "1M"},
		{ID: "auto", Label: "Auto"},
		{ID: "128k", Label: "128K"},
	}
}

func fixtureGoalSupport(provider agent.Provider) harness.GoalSupport {
	command := "goal"
	switch provider {
	case agent.ProviderAntigravity:
		return harness.GoalSupport{}
	case agent.ProviderCopilot:
		command = "autopilot"
	case agent.ProviderDroid:
		command = "missions"
	}
	controls := agent.GoalControls(provider)
	out := harness.GoalSupport{Command: command}
	for _, control := range controls {
		action := "status"
		if _, args := agent.SplitSlashCommand(control.Prompt); args != "" {
			fields := strings.Fields(args)
			if len(fields) > 0 {
				action = strings.ToLower(fields[0])
			}
		}
		out.Controls = append(out.Controls, harness.GoalControl{Action: action, LabelKey: control.LabelKey, Command: control.Prompt})
	}
	return out
}

func fixtureLegacyPermissions(provider agent.Provider, catalog []harness.PermissionModeOption) map[string]harness.PermissionModeID {
	aliases := map[string]string{
		"plan": "plan", "plan_only": "plan", "plan-only": "plan", "auto": "auto",
		"read_only": "read-only", "readonly": "read-only", "read-only": "read-only",
		"auto_edit": "auto", "auto-edit": "auto", "autoedit": "auto",
		"accept-edits": "accept-edits", "accept_edits": "accept-edits", "acceptedits": "accept-edits",
		"ask": "ask", "manual": "manual", "default": "default", "guarded": "guarded",
		"bypass": "bypass", "bypasspermissions": "bypass", "bypass-permissions": "bypass",
		"yolo": "yolo", "allow-all": "allow-all", "allowall": "allow-all",
		"dontask": "dontask", "dont_ask": "dont_ask", "dont-ask": "dontask",
		"full-access": "full-access", "danger-full-access": "danger-full-access",
		"workspace-write": "workspace-write", "edit": "edit",
		"auto-low": "auto-low", "auto_high": "auto-high", "auto-medium": "auto-medium",
		"normal": "normal", "spec": "spec", "full-auto": "full-auto",
	}
	out := map[string]harness.PermissionModeID{}
	for raw, semantic := range aliases {
		candidate := ""
		for _, option := range catalog {
			if strings.EqualFold(string(option.ID), raw) {
				candidate = string(option.ID)
				break
			}
		}
		if candidate == "" {
			parsed := agent.PermissionMode(strings.ReplaceAll(semantic, "_", "-"))
			switch strings.ToLower(raw) {
			case "plan", "plan_only", "plan-only":
				parsed = agent.ModePlan
			case "auto", "auto_edit", "auto-edit", "autoedit":
				parsed = agent.ModeAuto
			case "ask":
				parsed = agent.ModeAsk
			}
			canonical := string(agent.NormalizePermissionMode(provider, parsed))
			for _, option := range catalog {
				if string(option.ID) == canonical {
					candidate = canonical
					break
				}
			}
		}
		if candidate != "" {
			out[raw] = harness.PermissionModeID(candidate)
		}
	}
	out["legacy-plan"] = permissionIDIfPresent(catalog, "plan", "read-only", "spec")
	return out
}

func permissionIDIfPresent(catalog []harness.PermissionModeOption, ids ...string) harness.PermissionModeID {
	for _, want := range ids {
		for _, option := range catalog {
			if string(option.ID) == want {
				return option.ID
			}
		}
	}
	if len(catalog) > 0 {
		return catalog[0].ID
	}
	return ""
}

func fixtureLegacyModels(models []harness.ModelOption) map[string]harness.ModelID {
	out := map[string]harness.ModelID{
		"legacy-model": "default",
	}
	if len(models) > 0 {
		for _, model := range models {
			if string(model.ID) == "default" {
				out["legacy-model"] = model.ID
				break
			}
		}
		out["default (cli)"] = models[0].ID
	}
	return out
}

func fixtureLegacyEfforts(models []harness.ModelOption) map[string]harness.EffortID {
	out := map[string]harness.EffortID{
		"legacy-medium": "medium",
		"extra-high":    "xhigh",
		"extra_high":    "xhigh",
		"extrahigh":     "xhigh",
		"ultra":         "max",
	}
	return out
}
