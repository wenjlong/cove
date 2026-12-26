package coveui

import (
	"context"
	"net/http"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
)

func TestAppEnsureEngineSharesBusAndPorts(t *testing.T) {
	a, _ := newHeadlessApp(false, "fr")
	a.DisableLiveTerminal()
	a.WorkspaceName = "Desktop Test Host"
	a.AppVersion = "1.2.3"
	a.AgentUpdates = map[Provider]*AgentUpdateEntry{
		ProviderCodex: {
			CurrentVersion: "1.0.0",
			LatestVersion:  "1.5.0",
			Phase:          AgentUpdateAvailable,
		},
	}

	eng := a.ensureEngine()
	if eng == nil {
		t.Fatal("ensureEngine returned nil")
	}
	if eng != a.ensureEngine() {
		t.Fatal("ensureEngine must return the same instance")
	}
	if eng.Bus() != a.ensureRemoteBus() {
		t.Fatal("engine and desktop must share a single EventBus")
	}
	if got := eng.Host(); got.Name != "Desktop Test Host" || got.Version != "1.2.3" {
		t.Fatalf("Host() = %+v", got)
	}
	if got := eng.ResolveBotApproval(t.Context(), "bot-none", "item-none", "", true); got {
		t.Fatal("expected false for unknown bot approval")
	}
	latest, avail := a.cachedAgentUpdate("codex")
	if latest != "1.5.0" || !avail {
		t.Fatalf("cachedAgentUpdate(codex) = (%q, %v), want (1.5.0, true)", latest, avail)
	}

	// Verify ListDirectory delegates through the engine cleanly.
	if _, err := eng.ListDirectory(t.TempDir()); err != nil {
		t.Fatalf("ListDirectory: %v", err)
	}

	a.Close()
	if a.Engine != nil {
		t.Fatal("expected App.Close to clear Engine")
	}
	var _ *core.Engine = eng
}

func TestEnableLiveRuntimeEnsuresEngineOwnsLoopbackHookServer(t *testing.T) {
	mockCLIPath(t)
	app := NewApp()
	app.DisableLiveTerminal()
	app.HookPort = "0"
	t.Cleanup(app.Close)

	eng := app.ensureEngine()
	if eng == nil {
		t.Fatal("ensureEngine returned nil")
	}
	app.EnableLiveRuntime()
	hs := eng.HookServer()
	if hs == nil {
		t.Fatal("EnableLiveRuntime must start the Engine-owned loopback hook server")
	}
	resp, err := http.Get(hs.BaseURL() + "/health")
	if err != nil {
		t.Fatalf("Engine hook server health failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Engine hook server health status = %d", resp.StatusCode)
	}
}

func TestEngineDesktopHooksUpdateUISidecarsOnly(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	a.DisableLiveTerminal()
	defer a.Close()
	th := &Thread{
		ID:         "th-engine-hooks",
		Workspace:  WorkspaceQuick,
		Provider:   ProviderClaude,
		SessionID:  "sess-1",
		ModelLabel: "Mock Model",
		Status:     StatusReady,
	}
	setTestThreads(a, th)
	a.ActiveThreadID = th.ID
	runner := newWBContractRunner()
	runner.onStart = func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) {
		emit(agent.Event{Kind: agent.EventPlan, PlanSteps: []agent.PlanStep{{Title: "check hooks", Status: "pending"}}})
		emit(agent.Event{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{{ID: "bg-1", Label: "watch"}}})
		emit(agent.Event{Kind: agent.EventGoal, SessionID: "sess-1", Goal: &agent.Goal{ID: "g-1", Objective: "Ship hooks", Status: "active"}})
		emit(agent.Event{Kind: agent.EventToolStart, ToolID: "t-1", ToolKind: "command", ToolLabel: "Bash", ToolCommand: `gh pr create --title "Hook PR"`})
		emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "t-1", ToolDetail: "https://github.com/acme/app/pull/12\n", ToolMeta: "0.1s"})
		emit(agent.Event{Kind: agent.EventDone})
	}
	a.Runner = runner
	eng := a.ensureEngine()
	if _, err := eng.SendMessage(t.Context(), th.ID, core.SendMessageInput{Text: "run hooks"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	ready := func() bool {
		if len(th.tasks) != 1 || th.tasks[0].Label != "watch" || th.goal == nil || th.goal.Objective != "Ship hooks" {
			return false
		}
		for _, msg := range th.Messages {
			if msg != nil && msg.CreatedPR != nil && msg.CreatedPR.Number == "12" &&
				len(msg.PlanSteps) == 1 && msg.PlanSteps[0].Title == "check hooks" {
				return msg.PlanOpen
			}
		}
		return false
	}
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("desktop Engine hooks not applied: tasks=%+v goal=%+v messages=%+v", th.tasks, th.goal, th.Messages)
		}
		tester.Frame()
	}
	// Engine remains the canonical transcript writer; the hooks only updated UI sidecars.
	canonical, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatalf("ThreadByID: %v", err)
	}
	if canonical.Goal == nil || canonical.Goal.Objective != "Ship hooks" || len(canonical.Tasks) != 1 || canonical.Tasks[0].Label != "watch" {
		t.Fatalf("canonical Engine state missing observed events: %+v", canonical)
	}
	lastMsg := canonical.Messages[len(canonical.Messages)-1]
	if lastMsg.CreatedPR == nil || lastMsg.CreatedPR.Number != "12" || lastMsg.CreatedPR.Title != "Hook PR" {
		t.Fatalf("desktop PR badge hook did not persist canonical badge: %+v", lastMsg.CreatedPR)
	}
}
