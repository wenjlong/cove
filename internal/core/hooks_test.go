package core

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
)

func TestEngineOwnsTurnRequestAndIsolatesHookMutations(t *testing.T) {
	reqCh := make(chan agent.RunRequest, 1)
	runner := &fakeRunner{onStart: func(_ context.Context, req agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
		reqCh <- req
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	}}
	var (
		beforeSaw agent.RunRequest
		startSaw  agent.RunRequest
	)
	eng, err := NewEngine(Options{
		Runner:                 runner,
		DisableHookServer:      true,
		DisableStartupRefresh:  true,
		SessionCacheGeneration: "base-",
		BeforeTurn: func(_ context.Context, _ string, req *agent.RunRequest) func() {
			beforeSaw = *req
			req.Prompt = "before-hook-mutated"
			req.SessionID = "before-hook-session"
			req.HookURL = "http://before-hook.invalid"
			req.Images = append(req.Images, "before-hook.png")
			return nil
		},
		OnTurnStart: func(_, _ string, req agent.RunRequest) {
			startSaw = req
			req.Prompt = "start-hook-mutated"
			req.HookURL = "http://start-hook.invalid"
			req.Images = append(req.Images, "start-hook.png")
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	goal := &config.SavedGoal{ID: "g-1", Objective: "Ship it", Status: "active"}
	eng.SyncThreadMeta([]Thread{{
		ID:              th.ID,
		Provider:        "codex",
		Workspace:       "quick",
		SessionID:       "session-1",
		CacheGeneration: "thread-gen-",
		Goal:            goal,
		Status:          "ready",
	}})

	_, _, events, unsub := eng.Bus().Subscribe(eng.Bus().Seq())
	defer unsub()
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{
		Text:    "/goal resume",
		Handoff: &Handoff{Context: "[Cove] ", Snapshot: "snapshot"},
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	var req agent.RunRequest
	select {
	case req = <-reqCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for runner request")
	}
	select {
	case ev := <-events:
		for ev.Kind != "thread.finished" {
			select {
			case ev = <-events:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for thread.finished")
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for turn events")
	}

	if req.Prompt != "[Cove] /goal resume" || req.SessionID != "session-1" || req.HookURL != "" ||
		len(req.Images) != 0 || req.SessionCacheGeneration != "base-thread-gen-" || req.SessionGoal == nil ||
		req.SessionGoal.Objective != "Ship it" {
		t.Fatalf("runner received mutated or undecorated request: %+v", req)
	}
	if beforeSaw.Prompt != req.Prompt || beforeSaw.SessionID != req.SessionID || beforeSaw.SessionCacheGeneration != req.SessionCacheGeneration {
		t.Fatalf("BeforeTurn did not observe the Engine-built request: %+v", beforeSaw)
	}
	if startSaw.Prompt != req.Prompt || startSaw.SessionID != req.SessionID || startSaw.HookURL != req.HookURL {
		t.Fatalf("OnTurnStart did not observe the Engine-built request: %+v", startSaw)
	}
	got, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ready" || got.Messages[0].Text != "/goal resume" {
		t.Fatalf("hook mutations leaked into Engine state: %+v", got)
	}
}

func TestEngineDomainHooksObserveImmutableSnapshots(t *testing.T) {
	var (
		mu           sync.Mutex
		planSaw      []PlanStep
		tasksSaw     []agent.BackgroundTask
		goalSaw      *agent.Goal
		toolSaw      ToolCall
		eventSaw     []agent.EventKind
		startedCount int
		finishOut    agent.TurnOutcome
		finishCount  int
	)
	finished := make(chan struct{}, 1)
	runner := &fakeRunner{onStart: func(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventPlan, PlanSteps: []agent.PlanStep{{Title: "step one", Status: "pending"}}})
		emit(agent.Event{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{{ID: "bg-1", Label: "watch"}}})
		emit(agent.Event{
			Kind:      agent.EventGoal,
			SessionID: "broken",
			Goal:      &agent.Goal{ID: "g-bad", Objective: "Wrong session", Status: "active"},
		})
		emit(agent.Event{
			Kind:      agent.EventGoal,
			SessionID: "sess-1",
			Goal:      &agent.Goal{ID: "g-1", Objective: "Ship it", Status: "active"},
		})
		emit(agent.Event{Kind: agent.EventToolStart, ToolID: "t1", ToolKind: "command", ToolLabel: "Bash", ToolCommand: `gh pr create --title "Mock PR"`})
		emit(agent.Event{Kind: agent.EventToolEnd, ToolID: "t1", ToolDetail: "https://github.com/acme/app/pull/12\n", ToolMeta: "0.1s"})
		emit(agent.Event{Kind: agent.EventDone})
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	}}
	eng, err := NewEngine(Options{
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		OnTurnStart: func(_, _ string, req agent.RunRequest) {
			mu.Lock()
			startedCount++
			mu.Unlock()
			req.Prompt = "hook-mutated"
		},
		OnTurnFinish: func(_, _ string, outcome agent.TurnOutcome) {
			mu.Lock()
			finishCount++
			finishOut = outcome
			mu.Unlock()
			select {
			case finished <- struct{}{}:
			default:
			}
		},
		OnPlan: func(_, _ string, steps []PlanStep) {
			mu.Lock()
			planSaw = append([]PlanStep(nil), steps...)
			mu.Unlock()
			if len(steps) > 0 {
				steps[0].Title = "hook-mutated"
			}
		},
		OnBackgroundTasks: func(_ string, tasks []agent.BackgroundTask) {
			mu.Lock()
			tasksSaw = append([]agent.BackgroundTask(nil), tasks...)
			mu.Unlock()
			if len(tasks) > 0 {
				tasks[0].Label = "hook-mutated"
			}
		},
		OnGoal: func(_, _ string, goal *agent.Goal, _ string) {
			mu.Lock()
			if goal != nil {
				g := *goal
				goalSaw = &g
			}
			mu.Unlock()
			if goal != nil {
				goal.Objective = "hook-mutated"
			}
		},
		OnToolFinished: func(_, _ string, tool ToolCall) {
			mu.Lock()
			toolSaw = tool
			mu.Unlock()
			tool.Command = "hook-mutated"
			tool.Label = "hook-mutated"
		},
		EventObserver: func(_, _ string, ev agent.Event) {
			mu.Lock()
			eventSaw = append(eventSaw, ev.Kind)
			mu.Unlock()
			if len(ev.Tasks) > 0 {
				ev.Tasks[0].Label = "observer-mutated"
			}
			if len(ev.PlanSteps) > 0 {
				ev.PlanSteps[0].Title = "observer-mutated"
			}
			if ev.Goal != nil {
				ev.Goal.Objective = "observer-mutated"
			}
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	eng.SyncThreadMeta([]Thread{{ID: th.ID, Provider: "codex", Workspace: "quick", SessionID: "sess-1", Status: "ready"}})
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "run"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for OnTurnFinish")
	}

	mu.Lock()
	gotPlan := append([]PlanStep(nil), planSaw...)
	gotTasks := append([]agent.BackgroundTask(nil), tasksSaw...)
	gotGoal := goalSaw
	gotTool := toolSaw
	gotEvents := append([]agent.EventKind(nil), eventSaw...)
	gotStarted, gotFinishCount, gotFinishOut := startedCount, finishCount, finishOut
	mu.Unlock()
	if gotStarted != 1 || gotFinishCount != 1 || gotFinishOut != "" {
		t.Fatalf("lifecycle hooks start=%d finish=%d outcome=%q", gotStarted, gotFinishCount, gotFinishOut)
	}
	if len(gotPlan) != 1 || gotPlan[0].Title != "step one" || len(gotTasks) != 1 || gotTasks[0].Label != "watch" {
		t.Fatalf("plan/tasks hook snapshots mismatch: %+v %+v", gotPlan, gotTasks)
	}
	if gotGoal == nil || gotGoal.Objective != "Ship it" {
		t.Fatalf("goal hook snapshot mismatch: %+v", gotGoal)
	}
	if gotTool.ID != "t1" || gotTool.Command != `gh pr create --title "Mock PR"` || !strings.Contains(gotTool.Output, "/pull/12") {
		t.Fatalf("tool hook snapshot mismatch: %+v", gotTool)
	}
	if len(gotEvents) == 0 {
		t.Fatal("expected EventObserver to receive events")
	}

	snapshot, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Goal == nil || snapshot.Goal.Objective != "Ship it" {
		t.Fatalf("goal hook mutation leaked into Engine state: %+v", snapshot.Goal)
	}
	if len(snapshot.Tasks) != 1 || snapshot.Tasks[0].Label != "watch" {
		t.Fatalf("task hook or observer mutation leaked into Engine state: %+v", snapshot.Tasks)
	}
	msg := snapshot.Messages[len(snapshot.Messages)-1]
	if len(msg.PlanSteps) != 1 || msg.PlanSteps[0].Title != "step one" {
		t.Fatalf("plan hook or observer mutation leaked into Engine state: %+v", msg.PlanSteps)
	}
	if len(msg.Tools) != 1 || msg.Tools[0].Command != `gh pr create --title "Mock PR"` || msg.Tools[0].Label != "Bash" {
		t.Fatalf("tool hook mutation leaked into Engine state: %+v", msg.Tools)
	}
}

func TestEngineCodexGoalAndSlashCommandRequestRules(t *testing.T) {
	reqCh := make(chan agent.RunRequest, 4)
	runner := &fakeRunner{onStart: func(_ context.Context, req agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
		reqCh <- req
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	}}
	eng, err := NewEngine(Options{Runner: runner, DisableHookServer: true, DisableStartupRefresh: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	goal := &config.SavedGoal{ID: "g1", Objective: "Finish", Status: "paused"}
	eng.SyncThreadMeta([]Thread{{ID: th.ID, Provider: "codex", Workspace: "quick", SessionID: "sess", Goal: goal, Status: "ready"}})
	send := func(text string) agent.RunRequest {
		_, _, events, unsub := eng.Bus().Subscribe(eng.Bus().Seq())
		defer unsub()
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: text}); err != nil {
			t.Fatal(err)
		}
		var req agent.RunRequest
		select {
		case req = <-reqCh:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for request")
		}
		for {
			select {
			case ev := <-events:
				if ev.Kind == "thread.finished" {
					return req
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for thread.finished")
			}
		}
	}
	if req := send("/goal resume"); req.Prompt != "/goal resume" || req.SessionGoal == nil || req.SessionGoal.Objective != "Finish" {
		t.Fatalf("codex goal control did not carry SessionGoal: %+v", req)
	}
	if req := send("ordinary prompt"); req.SessionGoal != nil {
		t.Fatalf("ordinary codex prompt unexpectedly carried SessionGoal: %+v", req.SessionGoal)
	}
	if req := send("/review something"); req.Prompt != "/review something" {
		t.Fatalf("codex slash command was rewritten: %q", req.Prompt)
	}
	eng.SyncThreadMeta([]Thread{{ID: th.ID, Provider: "codex", Workspace: "quick", SessionID: "sess", Goal: goal, ForkPending: true, Status: "ready"}})
	if req := send("/goal resume"); !req.ForkSession || req.SessionGoal != nil {
		t.Fatalf("forked turn should not carry SessionGoal: %+v", req)
	}

	// Claude expands /review only when not advertised, and AutoNote handoff replaces the prompt.
	claudeReqCh := make(chan agent.RunRequest, 2)
	runner.onStart = func(_ context.Context, req agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
		claudeReqCh <- req
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	}
	claude, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	eng.SyncThreadMeta([]Thread{{ID: claude.ID, Provider: "claude", Workspace: "quick", Status: "ready", AvailableCommands: []agent.SlashCommand{{Name: "compact"}}}})
	if _, err := eng.SendMessage(t.Context(), claude.ID, SendMessageInput{Text: "/review thing"}); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-claudeReqCh:
		if !strings.Contains(req.Prompt, "Review the changes on the current branch.") || !strings.Contains(req.Prompt, "\n\nthing") {
			t.Fatalf("claude /review not expanded: %q", req.Prompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for claude request")
	}
	eng.SyncThreadMeta([]Thread{{ID: claude.ID, Provider: "claude", Workspace: "quick", Status: "ready", AvailableCommands: []agent.SlashCommand{{Name: "review"}}}})
	if _, err := eng.SendMessage(t.Context(), claude.ID, SendMessageInput{
		Text:    "/review thing",
		Handoff: &Handoff{Context: "  hidden context  ", Snapshot: "snap", AutoNote: true},
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-claudeReqCh:
		if req.Prompt != "hidden context" || req.HandoffSnapshot != "snap" {
			t.Fatalf("advertised /review or AutoNote handoff mismatch: %+v", req)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second claude request")
	}
}

func TestEngineTurnFinishHookObservesCancelOnce(t *testing.T) {
	var (
		mu     sync.Mutex
		events []agent.TurnOutcome
	)
	finished := make(chan struct{}, 4)
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
		done := make(chan struct{})
		var once sync.Once
		return agent.NewRunHandle(func() { once.Do(func() { close(done) }) }, done), nil
	}}
	eng, err := NewEngine(Options{
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		OnTurnFinish: func(_, _ string, outcome agent.TurnOutcome) {
			mu.Lock()
			events = append(events, outcome)
			mu.Unlock()
			finished <- struct{}{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "long"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.CancelThread(th.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cancel OnTurnFinish")
	}
	eng.bgWG.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 || events[0] != agent.TurnCancelled {
		t.Fatalf("finish hook outcomes = %v, want one cancelled", events)
	}
}

func TestEngineGoalEventUpdatesThreadGoalForMatchingSession(t *testing.T) {
	runner := &fakeRunner{onStart: func(_ context.Context, _ agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
		emit(agent.Event{Kind: agent.EventGoal, SessionID: "sess", Goal: &agent.Goal{ID: "g1", Objective: "Ship", Status: "active"}})
		emit(agent.Event{Kind: agent.EventGoal, SessionID: "other", Goal: &agent.Goal{ID: "g2", Objective: "Wrong", Status: "active"}})
		emit(agent.Event{Kind: agent.EventDone})
		done := make(chan struct{})
		close(done)
		return agent.NewRunHandle(func() {}, done), nil
	}}
	eng, err := NewEngine(Options{
		Runner:                runner,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	eng.SyncThreadMeta([]Thread{{ID: th.ID, Provider: "claude", Workspace: "quick", SessionID: "sess", Status: "ready"}})
	_, _, events, unsub := eng.Bus().Subscribe(eng.Bus().Seq())
	defer unsub()
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "start"}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case ev := <-events:
			if ev.Kind == "thread.finished" {
				got, err := eng.ThreadByID(th.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got.Goal == nil || got.Goal.Objective != "Ship" || got.Goal.ID != "g1" {
					t.Fatalf("goal event did not update Engine thread: %+v", got.Goal)
				}
				return
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for thread.finished")
		}
	}
}
