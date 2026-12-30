package agent

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/harness"
)

type specializedTurnResult struct {
	events     []harness.Event
	completion harness.Completion
}

func runSpecializedLegacyTurn(t *testing.T, adapter harness.Adapter, req harness.TurnRequest) specializedTurnResult {
	t.Helper()
	ch := make(chan harness.Event, 256)
	var (
		mu     sync.Mutex
		events []harness.Event
	)
	run, err := adapter.BeginTurn(context.Background(), req, func(ev harness.Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
		ch <- ev
	})
	if err != nil {
		t.Fatalf("BeginTurn: %v", err)
	}
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	done := run.Done()
	var completion harness.Completion
	for done != nil {
		select {
		case ev := <-ch:
			requested, ok := ev.(harness.InteractionRequested)
			if !ok {
				continue
			}
			var resp harness.InteractionResponse
			switch requested.Request.Kind {
			case harness.InteractionApproval:
				resp.Approval = &harness.ApprovalResponse{Decision: harness.ApprovalAllowOnce}
			case harness.InteractionQuestion:
				answers := make([]harness.QuestionAnswer, len(requested.Request.Question.Items))
				for i, item := range requested.Request.Question.Items {
					if len(item.Options) > 0 {
						answers[i].Selected = []int{0}
					} else {
						answers[i].Other = "synthetic answer"
					}
				}
				resp.Question = &harness.QuestionResponse{Answers: answers}
			}
			status, err := adapter.ResolveInteraction(context.Background(), requested.Request.Ref, resp)
			if err != nil || status != harness.ResolutionAccepted {
				t.Errorf("ResolveInteraction(%s) = %q, %v", requested.Request.Kind, status, err)
			}
		case c := <-done:
			completion = c
			done = nil
		case <-timeout.C:
			run.Cancel()
			t.Fatal("timed out waiting for specialized adapter turn")
		}
	}
	drain := true
	for drain {
		select {
		case <-ch:
		default:
			drain = false
		}
	}
	mu.Lock()
	defer mu.Unlock()
	return specializedTurnResult{events: append([]harness.Event(nil), events...), completion: completion}
}

func specializedEventsText(events []harness.Event) string {
	var b strings.Builder
	for _, ev := range events {
		if text, ok := ev.(harness.TextDelta); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func specializedEventsLog(events []harness.Event) string {
	var b strings.Builder
	for _, ev := range events {
		if entry, ok := ev.(harness.LogEntry); ok {
			b.WriteString(entry.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func specializedEventsSession(events []harness.Event, id string) bool {
	for _, ev := range events {
		if bound, ok := ev.(harness.SessionBound); ok && bound.Session.ID == id {
			return true
		}
	}
	return false
}

func specializedHelperArgs(t *testing.T) []string {
	t.Helper()
	t.Setenv("COVE_TEST_ACP_HELPER", "1")
	return []string{"-test.run=^TestHelperACPServer$"}
}

func TestSpecializedKimiAdapterProtocolPoolingAndEscalationGuard(t *testing.T) {
	seedSpecializedProviderHomes(t)
	helperArgs := specializedHelperArgs(t)
	t.Setenv("COVE_TEST_ACP_SCENARIO", "hermes_env")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/kimi", nil },
		runner:     NewExecRunner(),
	}
	defer rt.runner.Close()
	adapter := newKimiHarnessAdapter(specializedAdapterOptions{
		runtime: rt,
		start: func(ctx context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startKimiACPWithArgsAndPool(ctx, rt.runner.acpPool, exe, helperArgs, req, onEvent)
		},
	})

	// full-auto maps to Kimi's ACP "auto" mode, never the provider-unsafe default.
	first := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "pool-thread", WorkspaceDir: workspace, Prompt: "Inspect workspace",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
		Model:   "kimi-for-coding", PermissionMode: "full-auto",
	})
	if first.completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("first completion = %+v", first.completion)
	}
	if !specializedEventsSession(first.events, "acp-sess-101") {
		t.Fatalf("first turn events missing SessionBound: %#v", first.events)
	}
	if text := specializedEventsText(first.events); !strings.Contains(text, "mode=auto") || !strings.Contains(text, "model=kimi-for-coding") || !strings.Contains(text, "opt=allow") {
		t.Fatalf("first turn text = %q", text)
	}
	if logs := specializedEventsLog(first.events); !strings.Contains(logs, "kimi acp session initialized") {
		t.Fatalf("first turn logs = %q", logs)
	}

	// Bare cross-provider "auto" normalizes to Ask When Needed (yolo), not full-auto.
	second := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "pool-thread", WorkspaceDir: workspace, Prompt: "Inspect workspace again",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
		Model:   "kimi-for-coding", PermissionMode: "auto",
	})
	if second.completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("second completion = %+v", second.completion)
	}
	if text := specializedEventsText(second.events); !strings.Contains(text, "mode=yolo") {
		t.Fatalf("second turn text = %q, want mode=yolo", text)
	}
	if logs := specializedEventsLog(second.events); !strings.Contains(logs, "kimi acp reused warm session") {
		t.Fatalf("second turn logs = %q, want reused warm session", logs)
	}

	adapter.ReleaseThread(context.Background(), "pool-thread")
	third := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "pool-thread", WorkspaceDir: workspace, Prompt: "Inspect after release",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
		Model:   "kimi-for-coding", PermissionMode: "yolo",
	})
	if third.completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("third completion = %+v", third.completion)
	}
	if logs := specializedEventsLog(third.events); !strings.Contains(logs, "kimi acp session initialized") || strings.Contains(logs, "reused warm session") {
		t.Fatalf("third turn logs = %q, want fresh session after ReleaseThread", logs)
	}
}

func TestSpecializedKimiAdapterProtocolAddDirs(t *testing.T) {
	seedSpecializedProviderHomes(t)
	helperArgs := specializedHelperArgs(t)
	t.Setenv("COVE_TEST_ACP_SCENARIO", "kimi_add_dirs")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	extraA := t.TempDir()
	extraB := t.TempDir()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/kimi", nil },
	}
	adapter := newKimiHarnessAdapter(specializedAdapterOptions{
		runtime: rt,
		start: func(ctx context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startKimiACPWithArgs(ctx, exe, helperArgs, req, onEvent)
		},
	})
	result := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "kimi-dirs", WorkspaceDir: t.TempDir(), Prompt: "Inspect extra dirs",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
		AddDirs: []string{extraA, extraB, extraA, " "},
	})
	if result.completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("completion = %+v", result.completion)
	}
	want := "addDirs=" + extraA + "," + extraB
	if got := specializedEventsText(result.events); got != want {
		t.Fatalf("ACP additionalDirectories echoed %q, want %q", got, want)
	}
}

func TestSpecializedMiMoCodeAdapterProtocolWorkspaceModesAndPlanFailClosed(t *testing.T) {
	seedSpecializedProviderHomes(t)
	helperArgs := specializedHelperArgs(t)
	t.Setenv("COVE_TEST_ACP_SCENARIO", "opencode_modes")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/mimo", nil },
		runner:     NewExecRunner(),
	}
	defer rt.runner.Close()
	adapter := newMiMoCodeHarnessAdapter(specializedAdapterOptions{
		runtime: rt,
		start: func(ctx context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			cfg := miMoCodeACPConfig(req, onEvent)
			cfg.Args = helperArgs
			return startACPWithPool(ctx, rt.runner.acpPool, exe, cfg, req, onEvent)
		},
	})

	custom := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "mimo-custom", WorkspaceDir: workspace, Prompt: "Sample",
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		PermissionMode: "mimocode:Sample-X",
	})
	if custom.completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("custom mode completion = %+v", custom.completion)
	}
	if text := specializedEventsText(custom.events); text != "Sample-X" {
		t.Fatalf("custom mode text = %q, want Sample-X", text)
	}
	var sessionConfig *harness.SessionConfigChanged
	for _, ev := range custom.events {
		if cfg, ok := ev.(harness.SessionConfigChanged); ok {
			copied := cfg
			sessionConfig = &copied
		}
	}
	if sessionConfig == nil {
		t.Fatalf("custom mode events missing SessionConfigChanged: %#v", custom.events)
	}
	if sessionConfig.CurrentPermissionMode != "mimocode:Sample-X" {
		t.Fatalf("session config mode = %q, want mimocode:Sample-X", sessionConfig.CurrentPermissionMode)
	}
	wantModes := []harness.PermissionModeID{"mimocode:configured", "mimocode:Sample-X", "mimocode:yolo"}
	if len(sessionConfig.PermissionModes) != len(wantModes) {
		t.Fatalf("session config modes = %+v", sessionConfig.PermissionModes)
	}
	for i, want := range wantModes {
		if sessionConfig.PermissionModes[i].ID != want {
			t.Fatalf("session config mode[%d] = %q, want %q", i, sessionConfig.PermissionModes[i].ID, want)
		}
	}

	// Read-only plan must fail closed when the workspace does not advertise it.
	plan := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "mimo-plan", WorkspaceDir: workspace, Prompt: "Inspect",
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		PermissionMode: "plan",
	})
	if plan.completion.Outcome != harness.OutcomeFailed || !strings.Contains(plan.completion.Err, "plan") {
		t.Fatalf("plan completion = %+v, want failed plan error", plan.completion)
	}
	if got := specializedEventsText(plan.events); got != "" {
		t.Fatalf("plan fail-closed emitted text %q", got)
	}
}

func TestSpecializedDSHAdapterProtocolSkipsSetModeAndStrictResume(t *testing.T) {
	seedSpecializedProviderHomes(t)
	helperArgs := specializedHelperArgs(t)
	t.Setenv("COVE_TEST_ACP_SCENARIO", "reject_session/set_mode")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/dsh", nil },
	}
	adapter := newDSHHarnessAdapter(specializedAdapterOptions{
		runtime: rt,
		start: func(ctx context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startDSHACPWithArgs(ctx, exe, helperArgs, req, onEvent)
		},
	})
	first := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "dsh-thread", WorkspaceDir: workspace, Prompt: "Check repo status",
		Session: harness.SessionIntent{Mode: harness.SessionNew},
		Model:   "deepseek-v4-pro", Effort: "high", PermissionMode: "plan",
	})
	if first.completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("first completion = %+v", first.completion)
	}
	if !specializedEventsSession(first.events, "acp-sess-101") {
		t.Fatalf("first turn events = %#v", first.events)
	}

	resumed := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "dsh-thread", WorkspaceDir: workspace, Prompt: "Resume without set_mode",
		Session: harness.SessionIntent{
			Mode:            harness.SessionResume,
			Ref:             harness.SessionRef{Harness: "dsh", ID: "acp-sess-101"},
			RequireExisting: true,
		},
		Model: "deepseek-v4-pro", PermissionMode: "ask",
	})
	if resumed.completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("resume completion = %+v", resumed.completion)
	}
	if !specializedEventsSession(resumed.events, "acp-sess-101") {
		t.Fatalf("resume events = %#v", resumed.events)
	}
}

func TestSpecializedDroidAdapterProtocolSpecFailClosed(t *testing.T) {
	seedSpecializedProviderHomes(t)
	helperArgs := specializedHelperArgs(t)
	t.Setenv("COVE_TEST_ACP_SCENARIO", "opencode_modes")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	rt := &adapterRuntime{
		resolveCLI: func(string) (string, error) { return "/synthetic/bin/droid", nil },
	}
	adapter := newDroidHarnessAdapter(specializedAdapterOptions{
		runtime: rt,
		start: func(ctx context.Context, _ string, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
			return startDroidACPWithArgs(ctx, exe, helperArgs, req, onEvent)
		},
	})

	spec := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "droid-spec", WorkspaceDir: workspace, Prompt: "Inspect safely",
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		PermissionMode: "plan",
	})
	if spec.completion.Outcome != harness.OutcomeFailed {
		t.Fatalf("spec completion = %+v, want failed", spec.completion)
	}
	lowerErr := strings.ToLower(spec.completion.Err)
	if !strings.Contains(lowerErr, "spec") && !strings.Contains(lowerErr, "plan") {
		t.Fatalf("spec completion error = %q, want spec/plan", spec.completion.Err)
	}
	if got := specializedEventsText(spec.events); got != "" {
		t.Fatalf("spec fail-closed emitted prompt text %q", got)
	}

	normal := runSpecializedLegacyTurn(t, adapter, harness.TurnRequest{
		ThreadID: "droid-normal", WorkspaceDir: workspace, Prompt: "Inspect normally",
		Session:        harness.SessionIntent{Mode: harness.SessionNew},
		PermissionMode: "normal",
	})
	if normal.completion.Outcome != harness.OutcomeCompleted {
		t.Fatalf("normal completion = %+v", normal.completion)
	}
	if got := specializedEventsText(normal.events); got != "configured" {
		t.Fatalf("normal mode text = %q, want configured", got)
	}
}
