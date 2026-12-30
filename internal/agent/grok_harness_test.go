package agent

import (
	"context"
	"errors"
	"testing"

	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
)

func TestGrokHarnessCatalogAndDynamicGoalControls(t *testing.T) {
	workspace := t.TempDir()
	t.Setenv("XAI_API_KEY", "")
	driver := newScriptedHarnessDriver()
	rt := &adapterRuntime{resolveCLI: func(bin string) (string, error) { return "/synthetic/bin/" + bin, nil }}
	adapter := newGrokHarnessAdapter(grokAdapterOptions{runtime: rt, synthetic: driver})
	registry := NewHarnessRegistry(RegistryOptions{Adapters: []harness.Adapter{adapter}, DisableWSLProbe: true})
	t.Cleanup(func() { _ = registry.Close(t.Context()) })

	if _, err := registry.Resolve("grok build"); err != nil {
		t.Fatalf("Resolve(grok build): %v", err)
	}
	catalog, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(catalog.PermissionModes) != 1 || catalog.PermissionModes[0].ID != "ask" || !catalog.PermissionModes[0].Default {
		t.Fatalf("Grok permission modes = %+v", catalog.PermissionModes)
	}
	if len(catalog.Models) != 1 || catalog.Models[0].ID != "default" {
		t.Fatalf("Grok models = %+v", catalog.Models)
	}
	if len(catalog.ServiceTiers) != 0 || len(catalog.ContextWindows) != 0 {
		t.Fatalf("Grok tiers/windows = %+v / %+v", catalog.ServiceTiers, catalog.ContextWindows)
	}
	if catalog.Goal.Command != "goal" || len(catalog.Goal.Controls) != 3 {
		t.Fatalf("Grok goal support = %+v", catalog.Goal)
	}
	if catalog.Goal.Controls[0].Action != "status" || catalog.Goal.Controls[1].Action != "pause" || catalog.Goal.Controls[2].Action != "resume" {
		t.Fatalf("Grok goal controls = %+v", catalog.Goal.Controls)
	}
	if adapter.Capabilities().NativeSessions.List || !adapter.Capabilities().NativeSessions.Export {
		t.Fatalf("Grok session capabilities = %+v", adapter.Capabilities().NativeSessions)
	}
	if _, err := adapter.ListNativeSessions(t.Context(), harness.NativeSessionQuery{WorkspaceDir: workspace}); !errors.Is(err, harness.ErrUnsupported) {
		t.Fatalf("ListNativeSessions error = %v, want ErrUnsupported", err)
	}
	if _, err := adapter.ExportSession(t.Context(), harness.SessionRef{Harness: "grok", ID: ""}); !errors.Is(err, harness.ErrInvalidSession) {
		t.Fatalf("ExportSession invalid = %v", err)
	}
	if _, err := adapter.ExportSession(t.Context(), harness.SessionRef{Harness: "grok", ID: "missing-session"}); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("ExportSession missing = %v", err)
	}

	// Emit a goal for a Grok session; only session-scoped catalogs add clear.
	goalSession := harness.SessionRef{Harness: "grok", ID: "grok-goal-session"}
	driver.QueueTurn(harnesstest.TurnScript{
		Events: []harness.Event{
			harness.SessionBound{Session: goalSession},
			harness.GoalChanged{Session: &goalSession, Goal: &harness.Goal{ID: "g-1", Objective: "Finish", Status: "active"}},
		},
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	})
	run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID: "grok-thread", WorkspaceDir: workspace, Prompt: "start goal",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("goal turn: %v", err)
	}
	<-run.Done()

	scoped, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace, Session: &goalSession})
	if err != nil {
		t.Fatalf("scoped Catalog: %v", err)
	}
	if len(scoped.Goal.Controls) != 4 || scoped.Goal.Controls[3].Action != "clear" || scoped.Goal.Controls[3].LabelKey != "goal.clear" || scoped.Goal.Controls[3].Command != "/goal clear" {
		t.Fatalf("scoped Grok goal controls = %+v", scoped.Goal.Controls)
	}
	unscoped, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace})
	if err != nil {
		t.Fatalf("unscoped Catalog: %v", err)
	}
	if len(unscoped.Goal.Controls) != 3 {
		t.Fatalf("unscoped clear should be absent: %+v", unscoped.Goal.Controls)
	}
	otherSession := harness.SessionRef{Harness: "grok", ID: "other-session"}
	other, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace, Session: &otherSession})
	if err != nil {
		t.Fatalf("other Catalog: %v", err)
	}
	if len(other.Goal.Controls) != 3 {
		t.Fatalf("other session clear should be absent: %+v", other.Goal.Controls)
	}

	driver.QueueTurn(harnesstest.TurnScript{
		Events: []harness.Event{
			harness.SessionBound{Session: goalSession},
			harness.GoalChanged{Session: &goalSession, Goal: nil},
		},
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	})
	run, err = adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID: "grok-thread", WorkspaceDir: workspace, Prompt: "clear goal",
		Session: harness.SessionIntent{Mode: harness.SessionResume, Ref: goalSession},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("clear turn: %v", err)
	}
	<-run.Done()
	cleared, err := adapter.Catalog(t.Context(), harness.CatalogScope{WorkspaceDir: workspace, Session: &goalSession})
	if err != nil {
		t.Fatalf("cleared Catalog: %v", err)
	}
	if len(cleared.Goal.Controls) != 3 {
		t.Fatalf("cleared goal still offers clear: %+v", cleared.Goal.Controls)
	}
}

func TestGrokHarnessExportHookLearnsSessionForStrictResume(t *testing.T) {
	workspace := t.TempDir()
	ref := harness.SessionRef{Harness: "grok", ID: "learned-grok"}
	adapter := newGrokHarnessAdapter(grokAdapterOptions{
		runtime: &adapterRuntime{resolveCLI: func(bin string) (string, error) { return "/synthetic/bin/" + bin, nil }},
		exportNativeSession: func(_ context.Context, ref harness.SessionRef) (harness.SessionTranscript, error) {
			return harness.SessionTranscript{
				Ref:   ref,
				Title: "Synthetic Grok",
				Turns: []harness.SessionTurn{
					{IsUser: true, Text: "Hello"},
					{IsUser: false, Text: "Done", Reasoning: []string{"thinking"}},
				},
			}, nil
		},
		synthetic: newScriptedHarnessDriver(),
	})
	if _, err := adapter.ExportSession(t.Context(), ref); err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	run, err := adapter.BeginTurn(t.Context(), harness.TurnRequest{
		ThreadID: "grok-thread", WorkspaceDir: workspace, Prompt: "resume",
		Session: harness.SessionIntent{Mode: harness.SessionResume, Ref: ref, RequireExisting: true},
	}, func(harness.Event) {})
	if err != nil {
		t.Fatalf("strict resume after export: %v", err)
	}
	<-run.Done()
}
