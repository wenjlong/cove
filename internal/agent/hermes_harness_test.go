package agent

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"cove/internal/harness"
)

func TestHermesHarnessCatalogAndRunRequest(t *testing.T) {
	workspace := t.TempDir()
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)
	configYAML := "model:\n  default: sample/primary-model\n"
	if err := os.WriteFile(filepath.Join(hermesHome, "config.yaml"), []byte(configYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var captured []RunRequest
	adapter := newLegacyGeneralAdapter(t, ProviderHermes, func(_ context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
		mu.Lock()
		captured = append(captured, req)
		mu.Unlock()
		if req.Prompt == "emit" {
			onEvent(Event{Kind: EventSession, SessionID: "hermes-session"})
			onEvent(Event{Kind: EventSessionConfig, SessionID: "hermes-session", SessionConfig: &SessionConfig{
				Mode:         ModeHermesAcceptEdits,
				ServiceTiers: []ServiceTier{{ID: "priority", Name: "Priority"}, {ID: "normal", Name: "Normal"}},
				CurrentTier:  "normal",
			}})
		}
		return NewRunHandle(func() {}, closedDone()), nil
	})
	catalog, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	modes := map[harness.PermissionModeID]harness.PermissionModeOption{}
	for _, mode := range catalog.PermissionModes {
		modes[mode.ID] = mode
	}
	if !modes["accept_edits"].Default || modes["accept_edits"].ReadOnly ||
		!modes["yolo"].Danger || !modes["yolo"].AutoApprovesTools || modes["default"].ReadOnly {
		t.Fatalf("Hermes mode traits = %+v", catalog.PermissionModes)
	}
	if len(catalog.Models) < 2 || catalog.Models[1].ID != "sample/primary-model" {
		t.Fatalf("Hermes models = %+v", catalog.Models)
	}
	tiers := map[harness.ServiceTierID]bool{}
	for _, tier := range catalog.ServiceTiers {
		tiers[tier.ID] = true
	}
	if !tiers["normal"] || !tiers["fast"] || !tiers["ultrafast"] || !tiers["auto"] || !tiers["cold"] {
		t.Fatalf("Hermes tiers = %+v", catalog.ServiceTiers)
	}
	if catalog.Goal.Command != "goal" || len(catalog.Goal.Controls) != 4 {
		t.Fatalf("Hermes goal support = %+v", catalog.Goal)
	}

	run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID: "hermes-thread", WorkspaceDir: workspace, Prompt: "run",
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		PermissionMode: "yolo",
		ServiceTier:    "standard",
		Model:          "sample/primary-model",
		Effort:         "high",
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	<-run.Done()
	mu.Lock()
	req := captured[len(captured)-1]
	mu.Unlock()
	if req.Mode != ModeHermesYolo || req.ServiceTier != "normal" || req.Model != "sample/primary-model" || req.Effort != "high" {
		t.Fatalf("legacy Hermes request = %+v", req)
	}
	if got := hermesACPModeID(req); got != "dont_ask" {
		t.Fatalf("hermes mode id = %q", got)
	}
	if env := buildHermesACPEnv(req); len(env) != 1 || env[0] != hermesYoloEnv {
		t.Fatalf("hermes env = %v", env)
	}
	if args := buildHermesACPArgs(req); len(args) != 2 || args[0] != "acp" || args[1] != "--accept-hooks" {
		t.Fatalf("hermes args = %v", args)
	}

	// Emitting a session config updates the dynamic tier catalog.
	run, err = adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID: "hermes-thread", WorkspaceDir: workspace, Prompt: "emit",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("emit turn: %v", err)
	}
	<-run.Done()
	updated, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog after emit: %v", err)
	}
	if len(updated.ServiceTiers) != 2 || updated.ServiceTiers[0].ID != "priority" || updated.ServiceTiers[1].ID != "normal" {
		t.Fatalf("updated tiers = %+v", updated.ServiceTiers)
	}
	run, err = adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID: "hermes-thread", WorkspaceDir: workspace, Prompt: "priority",
		Session: harness.SessionIntent{Mode: harness.SessionNew}, ServiceTier: "priority",
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("priority tier rejected: %v", err)
	}
	<-run.Done()
}
