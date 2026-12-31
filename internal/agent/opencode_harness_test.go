package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"cove/internal/harness"
)

func TestOpenCodeHarnessCatalogWorkspaceModesAndLegacyMapping(t *testing.T) {
	workspace := t.TempDir()
	var mu sync.Mutex
	var captured []RunRequest
	rt := &adapterRuntime{resolveCLI: func(bin string) (string, error) { return "/synthetic/bin/" + bin, nil }}
	adapter := newOpenCodeHarnessAdapter(opencodeAdapterOptions{
		runtime: rt,
		start: func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			mu.Lock()
			captured = append(captured, req)
			mu.Unlock()
			if req.Prompt == "emit" {
				onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{
					{Name: "deploy", Description: "Deploy"},
					{Name: "goal", Description: "Goal"},
					{Name: "skill-one", Trigger: "@"},
				}})
				onEvent(Event{Kind: EventSessionConfig, SessionID: "oc-session", SessionConfig: &SessionConfig{
					Mode: ModeOpenCodeBuild,
					Modes: []PermissionOption{
						{ID: "custom", Label: "Custom Mode"},
						{ID: "plan", Label: "Plan", LabelKey: "perm.opencode.plan"},
					},
				}})
			}
			return NewRunHandle(func() {}, closedDone()), nil
		},
		probeWorkspaceModes: func(_ context.Context, _ string, _ string) ([]PermissionOption, error) {
			return []PermissionOption{{ID: "review", Label: "Review Mode"}, {ID: "plan", Label: "Plan"}}, nil
		},
	})
	catalog, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	modes := map[harness.PermissionModeID]harness.PermissionModeOption{}
	for _, mode := range catalog.PermissionModes {
		modes[mode.ID] = mode
	}
	if !modes["build"].Default || !modes["plan"].ReadOnly || !modes["allow-all"].Danger || !modes["allow-all"].AutoApprovesTools {
		t.Fatalf("static mode traits = %+v", catalog.PermissionModes)
	}
	if modes["opencode:review"].Label != "Review Mode" || !modes["plan"].ReadOnly {
		t.Fatalf("workspace modes = %+v", catalog.PermissionModes)
	}
	if _, ok := modes["review"]; ok {
		t.Fatalf("raw workspace mode leaked into catalog: %+v", catalog.PermissionModes)
	}
	if len(catalog.Goal.Controls) != 4 || catalog.Goal.Command != "goal" {
		t.Fatalf("goal support = %+v", catalog.Goal)
	}
	if adapter.Capabilities().Inputs.ExtraDirs {
		t.Fatal("OpenCode should not advertise extra dirs")
	}

	// Emit commands and session config through the legacy bridge.
	run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID: "oc-thread", WorkspaceDir: workspace, Prompt: "emit",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("emit turn: %v", err)
	}
	<-run.Done()
	after, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog after event: %v", err)
	}
	foundCustom := false
	for _, mode := range after.PermissionModes {
		if mode.ID == "opencode:custom" && mode.Label == "Custom Mode" {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatalf("observed OpenCode mode not namespaced in catalog: %+v", after.PermissionModes)
	}
	commands, err := adapter.DiscoverCommands(t.Context(), harness.CommandScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("DiscoverCommands: %v", err)
	}
	if !hasHarnessCommand(commands, "/", "goal", "goal") || !hasHarnessCommand(commands, "/", "review", "review") ||
		!hasHarnessCommand(commands, "@", "skill-one", "") || !hasHarnessCommand(commands, "/", "deploy", "") {
		t.Fatalf("augmented commands = %+v", commands)
	}

	// Namespaced/allow-all modes preserve the legacy mode and allow-all env.
	for _, tc := range []struct {
		mode        harness.PermissionModeID
		wantMode    PermissionMode
		wantEnv     string
		wantInvalid bool
	}{
		{mode: "opencode:custom", wantMode: "opencode:custom"},
		{mode: "opencode-auto:custom", wantMode: "opencode-auto:custom", wantEnv: `OPENCODE_PERMISSION={"*":"allow"}`},
		{mode: "allow-all", wantMode: ModeOpenCodeAllowAll, wantEnv: `OPENCODE_PERMISSION={"*":"allow"}`},
		{mode: "plan", wantMode: ModeOpenCodePlan},
		{mode: "synthetic-invalid-mode", wantInvalid: true},
	} {
		run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
			ThreadID: "oc-thread", WorkspaceDir: workspace, Prompt: "turn",
			Session:        harness.SessionIntent{Mode: harness.SessionNew},
			PermissionMode: tc.mode,
		}, func(harness.Event) {})
		if tc.wantInvalid {
			if !errors.Is(err, harness.ErrInvalidOption) {
				t.Fatalf("mode %q error = %v", tc.mode, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("mode %q BeginTurn: %v", tc.mode, err)
		}
		<-run.Done()
		mu.Lock()
		req := captured[len(captured)-1]
		mu.Unlock()
		if req.Mode != tc.wantMode {
			t.Fatalf("mode %q legacy = %q", tc.mode, req.Mode)
		}
		env := buildOpenCodeACPEnv(req)
		if tc.wantEnv == "" && len(env) != 0 {
			t.Fatalf("mode %q env = %v", tc.mode, env)
		}
		if tc.wantEnv != "" && (len(env) != 1 || env[0] != tc.wantEnv) {
			t.Fatalf("mode %q env = %v", tc.mode, env)
		}
	}

	// A concrete #variant model ID normalizes to family + effort.
	synthetic := newScriptedHarnessDriver()
	adapter2 := newOpenCodeHarnessAdapter(opencodeAdapterOptions{runtime: rt, synthetic: synthetic})
	req := harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "variant",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
		Model:   "openai/gpt-5#high",
	}
	run, err = adapter2.BeginTurn(t.Context(), req, func(harness.Event) {})
	if err != nil {
		t.Fatalf("variant BeginTurn: %v", err)
	}
	<-run.Done()
	normalized, ok := synthetic.LastTurnRequest()
	if !ok || normalized.Model != "openai/gpt-5" || normalized.Effort != "high" {
		t.Fatalf("normalized variant request = %+v ok=%v", normalized, ok)
	}
	if !strings.EqualFold(string(normalized.PermissionMode), "") {
		t.Fatalf("unexpected permission mode: %q", normalized.PermissionMode)
	}
}

func TestGeneralACPNormalizeOptionsAllowsEmptyServiceTier(t *testing.T) {
	rt := &adapterRuntime{resolveCLI: func(bin string) (string, error) { return "/synthetic/bin/" + bin, nil }}
	adapter := newOpenCodeHarnessAdapter(opencodeAdapterOptions{
		runtime:             rt,
		probeWorkspaceModes: func(context.Context, string, string) ([]PermissionOption, error) { return nil, nil },
	})
	got, err := adapter.NormalizeOptions(t.Context(), harness.CatalogScope{WorkspaceDir: t.TempDir()}, harness.OptionSelection{
		PermissionMode: "opencode:yolo",
	})
	if err != nil {
		t.Fatalf("NormalizeOptions: %v", err)
	}
	if got.PermissionMode != "opencode:yolo" || got.ServiceTier != "" {
		t.Fatalf("NormalizeOptions = %+v", got)
	}
}

func TestGeneralACPReviewFallbackHonorsNativeCommand(t *testing.T) {
	workspace := t.TempDir()
	var mu sync.Mutex
	var captured []string
	adapter := newLegacyGeneralAdapter(t, ProviderAntigravity, func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req.Prompt)
		mu.Unlock()
		if req.Prompt == "advertise" {
			onEvent(Event{Kind: EventCommands, Commands: []SlashCommand{{Name: "review", Description: "Native review"}}})
		}
		return NewRunHandle(func() {}, closedDone()), nil
	})
	run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
		WorkspaceDir: workspace, Prompt: "advertise",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("advertise: %v", err)
	}
	<-run.Done()
	for _, prompt := range []string{"/review focus on tests", "plain prompt"} {
		run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
			WorkspaceDir: workspace, Prompt: prompt,
			Session: harness.SessionIntent{Mode: harness.SessionNew},
		}, func(harness.Event) {})
		if err != nil {
			t.Fatalf("turn %q: %v", prompt, err)
		}
		<-run.Done()
	}
	mu.Lock()
	got := append([]string(nil), captured...)
	mu.Unlock()
	if len(got) != 3 || got[0] != "advertise" || got[1] != "/review focus on tests" || got[2] != "plain prompt" {
		t.Fatalf("captured prompts = %q", got)
	}
}
