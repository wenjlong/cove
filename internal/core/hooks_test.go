package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
)

func TestEngineOwnsTurnRequestAndIsolatesHookMutations(t *testing.T) {
	reqCh := make(chan harness.TurnRequest, 1)
	fixture := newCoreFixture()
	fixture.onTurn(func(_ context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		reqCh <- cloneTurnRequest(req)
		run := newCoreRun(emit)
		run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
		return run, nil
	})
	var (
		beforeSaw harness.TurnRequest
		startSaw  harness.TurnRequest
	)
	eng, err := NewEngine(Options{Harnesses: fixture.registry,
		DisableStartupRefresh:  true,
		SessionCacheGeneration: "base-",
		BeforeTurn: func(_ context.Context, _ string, req *harness.TurnRequest) func() {
			beforeSaw = cloneTurnRequest(*req)
			req.Prompt = "before-hook-mutated"
			req.Session = harness.SessionIntent{Mode: harness.SessionResume, Ref: harness.SessionRef{Harness: "codex", ID: "before-hook-session"}}
			req.Attachments = append(req.Attachments, harness.Attachment{Kind: harness.AttachmentImage, Path: "before-hook.png"})
			return nil
		},
		OnTurnStart: func(_, _ string, req harness.TurnRequest) {
			startSaw = cloneTurnRequest(req)
			req.Prompt = "start-hook-mutated"
			req.Attachments = append(req.Attachments, harness.Attachment{Kind: harness.AttachmentImage, Path: "start-hook.png"})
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
	sessionID, cacheGen := "session-1", "thread-gen-"
	if _, err := eng.SetThreadSession(t.Context(), th.ID, sessionID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SetThreadGoal(t.Context(), th.ID, goal); err != nil {
		t.Fatal(err)
	}
	eng.SetThreadCacheGeneration(th.ID, cacheGen)

	_, _, events, unsub := eng.Bus().Subscribe(eng.Bus().Seq())
	defer unsub()
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{
		Text:    "/goal resume",
		Handoff: &Handoff{Context: "[Cove] ", Snapshot: "snapshot"},
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	var req harness.TurnRequest
	select {
	case req = <-reqCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for adapter request")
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

	if req.Prompt != "/goal resume" || req.Session.Ref.ID != "session-1" || req.Session.Mode != harness.SessionResume ||
		len(req.Attachments) != 0 || req.Handoff == nil || req.Handoff.Note != "[Cove] " {
		t.Fatalf("adapter received mutated or undecorated request: %+v", req)
	}
	if beforeSaw.Prompt != "/goal resume" || beforeSaw.Session.Ref.ID != "session-1" || beforeSaw.Session.Mode != harness.SessionResume ||
		len(beforeSaw.Attachments) != 0 || beforeSaw.Handoff == nil || beforeSaw.Handoff.Note != "[Cove] " {
		t.Fatalf("BeforeTurn did not observe the Engine-built request: %+v", beforeSaw)
	}
	if startSaw.Prompt != "/goal resume" || startSaw.Session.Ref.ID != "session-1" || len(startSaw.Attachments) != 0 {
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
		tasksSaw     []harness.BackgroundTask
		goalSaw      *harness.Goal
		toolSaw      ToolCall
		eventSaw     []string
		startedCount int
		finishOut    harness.Outcome
		finishCount  int
	)
	finished := make(chan struct{}, 1)
	fixture := newCoreFixture()
	fixture.onTurn(func(_ context.Context, _ harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		run := newCoreRun(emit)
		run.Emit(harness.PlanUpdated{Steps: []harness.PlanStep{{Title: "step one", Status: "pending"}}})
		run.Emit(harness.BackgroundTasksChanged{Tasks: []harness.BackgroundTask{{ID: "bg-1", Label: "watch"}}})
		broken := harness.SessionRef{Harness: "codex", ID: "broken"}
		run.Emit(harness.GoalChanged{Session: &broken, Goal: &harness.Goal{ID: "g-bad", Objective: "Wrong session", Status: "active"}})
		match := harness.SessionRef{Harness: "codex", ID: "sess-1"}
		run.Emit(harness.GoalChanged{Session: &match, Goal: &harness.Goal{ID: "g-1", Objective: "Ship it", Status: "active"}})
		run.Emit(harness.ToolEvent{Phase: harness.ToolStarted, ID: "t1", Kind: "command", Label: "Bash", Command: `gh pr create --title "Mock PR"`})
		run.Emit(harness.ToolEvent{Phase: harness.ToolFinished, ID: "t1", Output: "https://github.com/acme/app/pull/12\n", Meta: "0.1s"})
		run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
		return run, nil
	})
	eng, err := NewEngine(Options{Harnesses: fixture.registry,
		DisableStartupRefresh: true,
		OnTurnStart: func(_, _ string, req harness.TurnRequest) {
			mu.Lock()
			startedCount++
			mu.Unlock()
			req.Prompt = "hook-mutated"
		},
		OnTurnFinish: func(_, _ string, outcome harness.Outcome) {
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
		OnBackgroundTasks: func(_ string, tasks []harness.BackgroundTask) {
			mu.Lock()
			tasksSaw = append([]harness.BackgroundTask(nil), tasks...)
			mu.Unlock()
			if len(tasks) > 0 {
				tasks[0].Label = "hook-mutated"
			}
		},
		OnGoal: func(_, _ string, goal *harness.Goal, _ string) {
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
		EventObserver: func(_, _ string, ev harness.Event) {
			mu.Lock()
			eventSaw = append(eventSaw, fmt.Sprintf("%T", ev))
			mu.Unlock()
			switch typed := ev.(type) {
			case harness.BackgroundTasksChanged:
				if len(typed.Tasks) > 0 {
					typed.Tasks[0].Label = "observer-mutated"
				}
			case harness.PlanUpdated:
				if len(typed.Steps) > 0 {
					typed.Steps[0].Title = "observer-mutated"
				}
			case harness.GoalChanged:
				if typed.Goal != nil {
					typed.Goal.Objective = "observer-mutated"
				}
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
	if _, err := eng.SetThreadSession(t.Context(), th.ID, "sess-1", false); err != nil {
		t.Fatal(err)
	}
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
	gotTasks := append([]harness.BackgroundTask(nil), tasksSaw...)
	gotGoal := goalSaw
	gotTool := toolSaw
	gotEvents := append([]string(nil), eventSaw...)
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
	fixture := newCoreFixture()
	var lastReq harness.TurnRequest
	var mu sync.Mutex
	fixture.onTurn(func(_ context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		mu.Lock()
		lastReq = cloneTurnRequest(req)
		mu.Unlock()
		run := newCoreRun(emit)
		run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
		return run, nil
	})
	eng, err := NewEngine(Options{Harnesses: fixture.registry, DisableStartupRefresh: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	goal := &config.SavedGoal{ID: "g1", Objective: "Finish", Status: "paused"}
	if _, err := eng.SetThreadSession(t.Context(), th.ID, "sess", false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SetThreadGoal(t.Context(), th.ID, goal); err != nil {
		t.Fatal(err)
	}
	send := func(text string, handoff *Handoff) harness.TurnRequest {
		_, _, events, unsub := eng.Bus().Subscribe(eng.Bus().Seq())
		defer unsub()
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: text, Handoff: handoff}); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case ev := <-events:
				if ev.Kind == "thread.finished" {
					mu.Lock()
					defer mu.Unlock()
					return lastReq
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for thread.finished")
			}
		}
	}
	if req := send("/goal resume", nil); req.Prompt != "/goal resume" || req.Session.Mode != harness.SessionResume || req.Session.Ref.ID != "sess" {
		t.Fatalf("codex goal control prompt or session mismatch: %+v", req)
	}
	if req := send("ordinary prompt", nil); req.Prompt != "ordinary prompt" {
		t.Fatalf("ordinary codex prompt rewritten: %q", req.Prompt)
	}
	if req := send("/review something", nil); req.Prompt != "/review something" {
		t.Fatalf("codex slash command was rewritten: %q", req.Prompt)
	}
	if _, err := eng.SetThreadSession(t.Context(), th.ID, "sess", true); err != nil {
		t.Fatal(err)
	}
	if req := send("/goal resume", nil); req.Session.Mode != harness.SessionFork || req.Session.Ref.ID != "sess" {
		t.Fatalf("forked turn session mismatch: %+v", req)
	}

	// Engine passes raw composer text and neutral handoff context; adapters own
	// command expansion and handoff materialization.
	claude, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SendMessage(t.Context(), claude.ID, SendMessageInput{
		Text:    "/review thing",
		Handoff: &Handoff{Context: "  hidden context  ", Snapshot: "snap", AutoNote: true},
	}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(claude.ID)
		return err == nil && cur.Status == "ready"
	})
	got := fixture.turnRequest("claude")
	if got.Prompt != "/review thing" || got.Handoff == nil || got.Handoff.Note != "  hidden context  " {
		t.Fatalf("claude neutral request mismatch: %+v", got)
	}
}
func TestQueuedAutoDrainRunsAfterTurnAndFinishHookBeforeNextTurn(t *testing.T) {
	releaseFirst := make(chan struct{})
	started := make(chan string, 4)
	fixture := newCoreFixture()
	fixture.onTurn(func(runCtx context.Context, req harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		run := newCoreRun(emit)
		if req.Prompt == "first" {
			started <- req.Prompt
			go func() {
				select {
				case <-releaseFirst:
					run.Emit(harness.TextDelta{Text: "first done"})
					run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
				case <-runCtx.Done():
					run.Complete(harness.Completion{Outcome: harness.OutcomeCancelled})
				}
			}()
			return run, nil
		}
		run.Emit(harness.TextDelta{Text: "second done"})
		run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
		return run, nil
	})

	var (
		mu          sync.Mutex
		order       []string
		msgPrompts  = map[string]string{}
		finishCount = 0
		allFinished = make(chan struct{}, 1)
	)
	record := func(step string) {
		mu.Lock()
		order = append(order, step)
		mu.Unlock()
	}
	recordLocked := func(step string) {
		order = append(order, step)
	}
	eng, err := NewEngine(Options{Harnesses: fixture.registry,
		DisableStartupRefresh: true,
		BeforeTurn: func(_ context.Context, _ string, req *harness.TurnRequest) func() {
			prompt := req.Prompt
			record("before:" + prompt)
			return func() { record("after:" + prompt) }
		},
		OnTurnStart: func(_, messageID string, req harness.TurnRequest) {
			record("start:" + req.Prompt)
			mu.Lock()
			msgPrompts[messageID] = req.Prompt
			mu.Unlock()
		},
		OnTurnFinish: func(_, messageID string, _ harness.Outcome) {
			mu.Lock()
			prompt := msgPrompts[messageID]
			recordLocked("finish:" + prompt)
			finishCount++
			done := finishCount == 2
			mu.Unlock()
			if done {
				select {
				case allFinished <- struct{}{}:
				default:
				}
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
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "first"}); err != nil {
		t.Fatalf("SendMessage first: %v", err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first turn")
	}
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "second"}); err != nil {
		t.Fatalf("SendMessage second: %v", err)
	}
	close(releaseFirst)
	select {
	case <-allFinished:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued turn finish hooks")
	}

	mu.Lock()
	got := append([]string(nil), order...)
	mu.Unlock()
	index := func(step string) int {
		for i, s := range got {
			if s == step {
				return i
			}
		}
		return -1
	}
	for _, want := range []string{"after:first", "finish:first", "after:second", "finish:second", "before:second", "start:second"} {
		if index(want) < 0 {
			t.Fatalf("missing hook step %q in %v", want, got)
		}
	}
	if index("after:first") > index("before:second") || index("finish:first") > index("before:second") {
		t.Fatalf("finishing turn hooks must run before the queued turn starts: %v", got)
	}
}

func TestEngineTurnFinishHookObservesCancelOnce(t *testing.T) {
	var (
		mu     sync.Mutex
		events []harness.Outcome
	)
	finished := make(chan struct{}, 4)
	fixture := newCoreFixture()
	fixture.onTurn(func(_ context.Context, _ harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		return newCoreRun(emit).withCancel(func() {}), nil
	})
	eng, err := NewEngine(Options{Harnesses: fixture.registry,
		DisableStartupRefresh: true,
		OnTurnFinish: func(_, _ string, outcome harness.Outcome) {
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
	if len(events) != 1 || events[0] != harness.OutcomeCancelled {
		t.Fatalf("finish hook outcomes = %v, want one cancelled", events)
	}
}

func TestEngineGoalEventUpdatesThreadGoalForMatchingSession(t *testing.T) {
	fixture := newCoreFixture()
	fixture.onTurn(func(_ context.Context, _ harness.TurnRequest, emit func(harness.Event)) (harness.Run, error) {
		run := newCoreRun(emit)
		match := harness.SessionRef{Harness: "claude", ID: "sess"}
		run.Emit(harness.GoalChanged{Session: &match, Goal: &harness.Goal{ID: "g1", Objective: "Ship", Status: "active"}})
		other := harness.SessionRef{Harness: "claude", ID: "other"}
		run.Emit(harness.GoalChanged{Session: &other, Goal: &harness.Goal{ID: "g2", Objective: "Wrong", Status: "active"}})
		run.Complete(harness.Completion{Outcome: harness.OutcomeCompleted})
		return run, nil
	})
	eng, err := NewEngine(Options{Harnesses: fixture.registry,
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
	if _, err := eng.SetThreadSession(t.Context(), th.ID, "sess", false); err != nil {
		t.Fatal(err)
	}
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
