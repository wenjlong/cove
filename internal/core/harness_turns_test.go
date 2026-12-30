package core

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/harness/harnesstest"
	"cove/internal/harnessfixture"
	"cove/internal/i18n"
)

type fakeAdapterHandle struct {
	engine *Engine
	fake   *harnesstest.Fake
}

func harnessTurnScript(events ...harness.Event) harnesstest.TurnScript {
	return harnesstest.TurnScript{
		Events:     events,
		Completion: harness.Completion{Outcome: harness.OutcomeCompleted},
	}
}

func i18nGoalTUIOnly(eng *Engine) string {
	return i18n.T(eng.prefs.Locale, "goal.tuiOnly")
}

func newFakeEngine(t *testing.T, id string, mutate func(*Options)) (*Engine, *fakeAdapterHandle) {
	t.Helper()
	fake, registry := harnessfixture.NewRegistryWithFake(id)
	opts := Options{
		Harnesses:             registry,
		DisableStartupRefresh: true,
		PrefsPath:             filepath.Join(t.TempDir(), "preferences.json"),
	}
	if mutate != nil {
		mutate(&opts)
	}
	eng, err := NewEngine(opts)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return eng, &fakeAdapterHandle{engine: eng, fake: fake}
}

func TestEngineHarnessNeutralTurnRequestSessionsAndHandoff(t *testing.T) {
	eng, h := newFakeEngine(t, "claude", nil)
	fake := h.fake
	fake.Sessions = append(fake.Sessions, harness.NativeSessionSummary{
		Ref: harness.SessionRef{Harness: "claude", ID: "sess-1"},
	})
	model := "claude-sonnet"
	tier := "fast"
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{
		WorkspaceMode: "quick", Provider: "claude", ModelID: &model, Effort: "high",
		ServiceTier: &tier, PermissionMode: "plan", Prompt: "",
	})
	if err != nil {
		t.Fatalf("CreateThread: %v", err)
	}
	if _, err := eng.SetThreadContextWindow(t.Context(), th.ID, "1m"); err != nil {
		t.Fatalf("SetThreadContextWindow: %v", err)
	}
	if _, err := eng.SetThreadSession(t.Context(), th.ID, "sess-1", false); err != nil {
		t.Fatalf("SetThreadSession: %v", err)
	}
	imported := t.TempDir()
	eng.mu.Lock()
	if cur := eng.findThreadLocked(th.ID); cur != nil {
		cur.ImportedDir = &imported
		cur.Messages = []Message{
			{ID: "m-user", Role: "user", Text: "prior question"},
			{
				ID: "m-assistant", Role: "assistant", Text: "prior answer",
				ReasoningSteps: []string{"prior thought"},
				Tools:          []ToolCall{{ID: "tool-1", Kind: "command", Action: "command", Target: "ls", Label: "Run ls", Output: "ok"}},
				Usage:          &config.SavedUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
			},
		}
	}
	eng.mu.Unlock()

	img := filepath.Join(t.TempDir(), "shot.png")
	doc := filepath.Join(t.TempDir(), "notes.txt")
	fake.QueueTurn(harnessTurnScript(
		harness.SessionBound{Session: harness.SessionRef{Harness: "claude", ID: "sess-1"}},
		harness.TextDelta{Text: "done"},
	))
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{
		Text:        "/review thing",
		QuotedFiles: []string{"sample.txt"},
		Handoff:     &Handoff{Context: "hidden handoff note", Snapshot: "legacy snapshot", AutoNote: true},
		LocalAttachments: []StagedAttachment{
			{Name: "shot.png", Path: img, IsImage: true},
			{Name: "notes.txt", Path: doc},
		},
	}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && cur.Status == "ready"
	})
	req, ok := fake.LastTurnRequest()
	if !ok {
		t.Fatal("fake adapter did not receive a turn")
	}
	if req.ThreadID != th.ID || req.WorkspaceDir == "" {
		t.Fatalf("turn identity = %+v", req)
	}
	if req.Prompt != "Referenced files: sample.txt\n\n/review thing" {
		t.Fatalf("prompt was rewritten or decorated: %q", req.Prompt)
	}
	if len(req.Attachments) != 2 || req.Attachments[0].Kind != harness.AttachmentImage ||
		req.Attachments[0].Path != img || req.Attachments[0].Name != "shot.png" ||
		req.Attachments[1].Kind != harness.AttachmentFile || req.Attachments[1].Path != doc {
		t.Fatalf("attachments = %+v", req.Attachments)
	}
	if req.Session.Mode != harness.SessionResume || req.Session.Ref.Harness != "claude" ||
		req.Session.Ref.ID != "sess-1" || !req.Session.RequireExisting {
		t.Fatalf("session intent = %+v", req.Session)
	}
	if req.Model != "claude-sonnet" || req.Effort != "high" || req.PermissionMode != "plan" ||
		req.ServiceTier != "fast" || req.ContextWindow != "1m" {
		t.Fatalf("options = %+v", req)
	}
	if req.Handoff == nil || req.Handoff.Note != "hidden handoff note" {
		t.Fatalf("handoff = %+v", req.Handoff)
	}
	if len(req.Handoff.Turns) != 2 || req.Handoff.Turns[0].Text != "prior question" ||
		!req.Handoff.Turns[0].IsUser || req.Handoff.Turns[1].Reasoning[0] != "prior thought" ||
		len(req.Handoff.Turns[1].Tools) != 1 || req.Handoff.Turns[1].Usage == nil || req.Handoff.Turns[1].Usage.TotalTokens != 15 {
		t.Fatalf("handoff turns = %+v", req.Handoff.Turns)
	}

	// Fork intent passes through with strict imported semantics.
	if _, err := eng.SetThreadSession(t.Context(), th.ID, "sess-1", true); err != nil {
		t.Fatal(err)
	}
	fake.QueueTurn(harnessTurnScript(
		harness.SessionBound{Session: harness.SessionRef{Harness: "claude", ID: "sess-fork"}},
	))
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "fork"}); err != nil {
		t.Fatalf("fork SendMessage: %v", err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && cur.Status == "ready" && cur.SessionID == "sess-fork"
	})
	forkReq, _ := fake.LastTurnRequest()
	if forkReq.Session.Mode != harness.SessionFork || forkReq.Session.Ref.ID != "sess-1" || !forkReq.Session.RequireExisting {
		t.Fatalf("fork intent = %+v", forkReq.Session)
	}
}

func TestEngineHarnessStrictResumeFailureDoesNotStartFreshSession(t *testing.T) {
	eng, h := newFakeEngine(t, "claude", nil)
	fake := h.fake
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SetThreadSession(t.Context(), th.ID, "missing-session", false); err != nil {
		t.Fatal(err)
	}
	imported := t.TempDir()
	eng.mu.Lock()
	if cur := eng.findThreadLocked(th.ID); cur != nil {
		cur.ImportedDir = &imported
	}
	eng.mu.Unlock()
	_, _, events, unsub := eng.Bus().Subscribe(eng.Bus().Seq())
	defer unsub()
	_, err = eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "resume"})
	if !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("strict resume error = %v, want ErrSessionNotFound", err)
	}
	if _, ok := fake.LastTurnRequest(); ok {
		t.Fatal("strict resume failure started a turn")
	}
	cur, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.SessionID != "missing-session" {
		t.Fatalf("strict resume failure changed session to %q", cur.SessionID)
	}
	last := cur.Messages[len(cur.Messages)-1]
	if !strings.Contains(last.Text, harness.ErrSessionNotFound.Error()) || last.Outcome != string(harness.OutcomeFailed) {
		t.Fatalf("strict resume failure message = %+v", last)
	}
	select {
	case ev := <-events:
		if ev.Kind == "message.delta" {
			t.Fatalf("strict resume failure emitted streaming delta: %+v", ev)
		}
	default:
	}
}

func TestEngineHarnessSealedEventsDriveCanonicalState(t *testing.T) {
	eng, h := newFakeEngine(t, "claude", nil)
	fake := h.fake
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	// Prepare session config service tier so we can verify it survives.
	if _, err := eng.SetThreadServiceTier(t.Context(), th.ID, "fast"); err != nil {
		t.Fatal(err)
	}
	exitOK := 0
	fake.QueueTurn(harnessTurnScript(
		harness.SessionBound{Session: harness.SessionRef{Harness: "claude", ID: "sess-1"}},
		harness.SessionInfo{Title: "Auto Generated Title"},
		harness.ReasoningDelta{BlockID: "r1", Text: "think", Replace: true},
		harness.TextDelta{TextID: "t1", BlockID: "b1", Text: "Hel"},
		harness.TextDelta{BlockID: "b1", Text: "Hello", Replace: true},
		harness.ToolEvent{Phase: harness.ToolStarted, ID: "tool-1", Kind: "command", Action: harness.ToolActionCommand, Target: "ls", Label: "Run ls", Command: "ls"},
		harness.ToolEvent{Phase: harness.ToolUpdated, ID: "tool-1", Output: "partial"},
		harness.ToolEvent{Phase: harness.ToolFinished, ID: "tool-1", Output: "done", ExitCode: &exitOK, Meta: "0.1s"},
		harness.ToolEvent{Phase: harness.ToolStarted, ID: "tool-2", Kind: "edit", Label: "Edit"},
		harness.ToolDiscarded{ID: "tool-2"},
		harness.PlanUpdated{Steps: []harness.PlanStep{{Title: "step one", Status: "done"}}},
		harness.UsageUpdated{Usage: harness.Usage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15, ContextUsed: 20, ContextWindow: 200}},
		harness.StatusNote{Text: "Checking", Detail: "detail"},
		harness.BackgroundTasksChanged{Tasks: []harness.BackgroundTask{{ID: "bg-1", ToolID: "tool-1", Label: "watch"}}},
		harness.SuggestionsUpdated{Suggestions: []string{"next step"}},
		harness.LogEntry{Text: "log line"},
		harness.CommandsChanged{Commands: []harness.Command{{Name: "deploy", Description: "Deploy", Trigger: "/"}}},
		harness.SessionConfigChanged{
			Session:               harness.SessionRef{Harness: "claude", ID: "sess-1"},
			PermissionModes:       []harness.PermissionModeOption{{ID: "plan", Label: "Plan", ReadOnly: true}},
			CurrentPermissionMode: "plan",
			ServiceTiers:          []harness.ServiceTierOption{{ID: "fast", Label: "Fast"}},
			CurrentServiceTier:    "fast",
			ContextWindow:         &harness.ContextWindowOption{ID: "200k", Label: "200K"},
		},
		harness.GoalChanged{
			Session: &harness.SessionRef{Harness: "claude", ID: "sess-1"},
			Goal:    &harness.Goal{ID: "g1", Objective: "Ship it", Status: "active", TokensUsed: 42},
		},
	))
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "run"}); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && cur.Status == "ready" && cur.SessionID == "sess-1"
	})
	cur, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Title != "Auto Generated Title" || cur.ContextUsed != 20 || cur.ContextWindow != 200 {
		t.Fatalf("thread metadata = %+v", cur)
	}
	if len(cur.AvailableCommands) != 1 || cur.AvailableCommands[0].Name != "deploy" {
		t.Fatalf("commands = %+v", cur.AvailableCommands)
	}
	if len(cur.Tasks) != 1 || cur.Tasks[0].ID != "bg-1" || len(cur.ServiceTiers) != 1 ||
		cur.CurrentTier != "fast" || cur.ServiceTier != "fast" ||
		len(cur.Permissions) != 1 || cur.Permissions[0].ID != "plan" {
		t.Fatalf("session config state = %+v", cur)
	}
	if cur.Goal == nil || cur.Goal.Objective != "Ship it" || cur.Goal.TokensUsed != 42 ||
		cur.Goal.TimeUsedSeconds != 0 {
		t.Fatalf("goal = %+v", cur.Goal)
	}
	msg := cur.Messages[len(cur.Messages)-1]
	if msg.Text != "Hello" || len(msg.PlanSteps) != 1 || msg.PlanSteps[0].Title != "step one" ||
		msg.Usage == nil || msg.Usage.ContextUsed != 20 || len(msg.Suggestions) != 1 || msg.Suggestions[0] != "next step" {
		t.Fatalf("message = %+v", msg)
	}
	if len(msg.ReasoningSteps) != 1 || msg.ReasoningSteps[0] != "think" {
		t.Fatalf("reasoning = %+v", msg.ReasoningSteps)
	}
	var tool *ToolCall
	for i := range msg.Tools {
		if msg.Tools[i].ID == "tool-1" {
			tool = &msg.Tools[i]
		}
		if msg.Tools[i].ID == "tool-2" {
			t.Fatalf("discarded tool retained: %+v", msg.Tools[i])
		}
	}
	if tool == nil || tool.Label != "Run ls" || tool.Command != "ls" || tool.Output != "done" || tool.IsRunning || tool.DurationText != "0.1s" {
		t.Fatalf("tool = %+v", tool)
	}
	var statusSeen bool
	for _, t := range msg.Tools {
		if t.Kind == "status" && t.Label == "Checking" && t.Output == "detail" {
			statusSeen = true
		}
	}
	if !statusSeen {
		t.Fatalf("status activity missing: %+v", msg.Tools)
	}
}

func TestEngineHarnessInteractionApprovalAndQuestion(t *testing.T) {
	t.Run("approval", func(t *testing.T) {
		eng, h := newFakeEngine(t, "claude", nil)
		fake := h.fake
		th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		script := harnessTurnScript(harness.InteractionRequested{Request: harness.InteractionRequest{
			Ref:      harness.InteractionRef{Harness: "claude", ID: "ap-1"},
			Kind:     harness.InteractionApproval,
			ThreadID: th.ID,
			Approval: &harness.ApprovalRequest{
				ToolID: "tool-1", Headline: "Run ls",
				Params: []harness.ApprovalParam{{Key: "Tool", Value: "Bash"}, {Key: "Command", Value: "ls"}},
			},
		}})
		script.Hold = true
		script.CompleteOnResolve = true
		fake.QueueTurn(script)
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "approve"}); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			return err == nil && cur.Status == "waiting" && len(eng.Snapshot().Approvals) == 1
		})
		ap := eng.Snapshot().Approvals[0]
		if ap.ID != "ap-1" || ap.ToolName != "Bash" || ap.Command != "ls" {
			t.Fatalf("approval = %+v", ap)
		}
		resolved, err := eng.ResolveApproval("ap-1", "always_allowed")
		if err != nil || resolved.Decision != "always_allowed" {
			t.Fatalf("ResolveApproval = %+v, %v", resolved, err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			return err == nil && cur.Status == "ready"
		})
		cur, _ := eng.ThreadByID(th.ID)
		msg := cur.Messages[len(cur.Messages)-1]
		if len(msg.Approvals) != 1 || msg.Approvals[0].Decision != "always_allowed" ||
			msg.Approvals[0].Headline != "ls" {
			t.Fatalf("approval history = %+v", msg.Approvals)
		}
		if _, err := eng.ResolveApproval("ap-1", "approved"); !errors.Is(err, ErrApprovalResolved) {
			t.Fatalf("duplicate approval error = %v", err)
		}
	})

	t.Run("question", func(t *testing.T) {
		eng, h := newFakeEngine(t, "claude", nil)
		fake := h.fake
		th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		script := harnessTurnScript(harness.InteractionRequested{Request: harness.InteractionRequest{
			Ref:      harness.InteractionRef{Harness: "claude", ID: "q-1"},
			Kind:     harness.InteractionQuestion,
			ThreadID: th.ID,
			Question: &harness.QuestionRequest{
				CanCancel: true,
				Items: []harness.QuestionItem{{
					Prompt: "Pick color", Required: true,
					Options: []harness.QuestionOption{{Number: 1, Label: "Blue"}},
				}},
			},
		}})
		script.Hold = true
		script.CompleteOnResolve = true
		fake.QueueTurn(script)
		if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "ask"}); err != nil {
			t.Fatal(err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			if err != nil || cur.Status != "waiting" || len(cur.Messages) == 0 {
				return false
			}
			return len(cur.Messages[len(cur.Messages)-1].Questions) == 1
		})
		cur, _ := eng.ThreadByID(th.ID)
		q := cur.Messages[len(cur.Messages)-1].Questions[0]
		if q.RunnerID != "q-1" || q.Items[0].Prompt != "Pick color" {
			t.Fatalf("question = %+v", q)
		}
		answer := AnswerQuestionInput{Answers: []harness.QuestionAnswer{{Selected: []int{0}}}}
		msg, err := eng.ResolveQuestion(t.Context(), th.ID, q.ID, answer)
		if err != nil {
			t.Fatalf("ResolveQuestion: %v", err)
		}
		if len(msg.QuestionHistory) != 1 || !msg.QuestionHistory[0].Submitted ||
			len(msg.QuestionHistory[0].Answers) != 1 || msg.QuestionHistory[0].Answers[0].Selected[0] != 0 {
			t.Fatalf("question history = %+v", msg.QuestionHistory)
		}
		if _, err := eng.ResolveQuestion(t.Context(), th.ID, q.ID, answer); !errors.Is(err, ErrQuestionClosed) {
			t.Fatalf("duplicate question error = %v", err)
		}
		waitUntilCore(t, func() bool {
			cur, err := eng.ThreadByID(th.ID)
			return err == nil && cur.Status == "ready"
		})
	})
}

func TestEngineHarnessGoalUnsupportedCancellationAndReleaseThread(t *testing.T) {
	var finishedMu sync.Mutex
	var finishedOutcomes []harness.Outcome
	eng, h := newFakeEngine(t, "claude", func(opts *Options) {
		opts.OnTurnFinish = func(_, _ string, outcome harness.Outcome) {
			finishedMu.Lock()
			finishedOutcomes = append(finishedOutcomes, outcome)
			finishedMu.Unlock()
		}
	})
	fake := h.fake
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	fake.QueueTurn(harnessTurnScript(harness.GoalUnsupported{Command: "/goal x"}))
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "/goal x"}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		finishedMu.Lock()
		finished := len(finishedOutcomes) >= 1
		finishedMu.Unlock()
		return err == nil && cur.Status == "ready" && len(cur.Messages) > 0 && finished
	})
	cur, _ := eng.ThreadByID(th.ID)
	last := cur.Messages[len(cur.Messages)-1]
	if last.Text != i18nGoalTUIOnly(eng) || last.Outcome != string(harness.OutcomeFailed) {
		t.Fatalf("goal unsupported message = %+v", last)
	}
	finishedMu.Lock()
	gotFinished := append([]harness.Outcome(nil), finishedOutcomes...)
	finishedMu.Unlock()
	if len(gotFinished) != 1 || gotFinished[0] != harness.OutcomeFailed {
		t.Fatalf("outcomes = %v", gotFinished)
	}

	// Cancellation completes a held fake run with cancelled outcome.
	hold := harnessTurnScript(harness.TextDelta{Text: "working"})
	hold.Hold = true
	fake.QueueTurn(hold)
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "long"}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && cur.Status == "running" && len(cur.Messages) >= 2
	})
	if err := eng.CancelThread(th.ID); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && cur.Status == "ready"
	})
	cur, _ = eng.ThreadByID(th.ID)
	if cur.Messages[len(cur.Messages)-1].IsStreaming {
		t.Fatalf("cancelled message still streaming: %+v", cur.Messages[len(cur.Messages)-1])
	}
	if err := eng.DeleteThread(t.Context(), th.ID, false, false); err != nil {
		t.Fatal(err)
	}
	released := fake.ReleasedThreads()
	if len(released) != 1 || released[0] != th.ID {
		t.Fatalf("released threads = %v", released)
	}
}

func TestEngineHarnessSteerTaskStopAndFailedCompletion(t *testing.T) {
	var outcomesMu sync.Mutex
	var outcomes []harness.Outcome
	eng, h := newFakeEngine(t, "claude", func(opts *Options) {
		opts.OnTurnFinish = func(_, _ string, outcome harness.Outcome) {
			outcomesMu.Lock()
			outcomes = append(outcomes, outcome)
			outcomesMu.Unlock()
		}
	})
	fake := h.fake
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	script := harnessTurnScript(
		harness.TextDelta{Text: "working"},
		harness.BackgroundTasksChanged{Tasks: []harness.BackgroundTask{{ID: "task-1", ToolID: "t1", Label: "server"}}},
	)
	script.Hold = true
	script.SteerResult = true
	script.StopTaskResult = true
	fake.QueueTurn(script)
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "start"}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && len(cur.Tasks) == 1 && cur.Status == "running"
	})
	if !eng.StopTask(th.ID, "task-1") {
		t.Fatal("StopTask was not routed to the adapter run")
	}
	queued, err := eng.AddQueuedMessage(t.Context(), th.ID, SendMessageInput{Text: "steer me"})
	if err != nil {
		t.Fatal(err)
	}
	ok, err := eng.SteerQueuedMessage(t.Context(), th.ID, queued.ID)
	if err != nil || !ok {
		t.Fatalf("SteerQueuedMessage = (%v, %v)", ok, err)
	}
	cur, _ := eng.ThreadByID(th.ID)
	if len(cur.QueuedMessages) != 0 || len(cur.Messages) < 4 || cur.Messages[2].Text != "steer me" {
		t.Fatalf("steered transcript = %+v", cur.Messages)
	}
	if err := eng.CancelThread(th.ID); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && cur.Status == "ready"
	})

	// Failed completion surfaces error text and fails exactly once.
	fake.QueueTurn(harnesstest.TurnScript{
		Events:     []harness.Event{harness.TextDelta{Text: "partial"}},
		Completion: harness.Completion{Outcome: harness.OutcomeFailed, Err: "synthetic adapter failure"},
	})
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "fail"}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		outcomesMu.Lock()
		finished := len(outcomes) >= 2
		outcomesMu.Unlock()
		return err == nil && cur.Status == "ready" && len(cur.Messages) >= 6 && finished
	})
	cur, _ = eng.ThreadByID(th.ID)
	last := cur.Messages[len(cur.Messages)-1]
	if last.Outcome != string(harness.OutcomeFailed) || !strings.Contains(last.Text, "synthetic adapter failure") {
		t.Fatalf("failed message = %+v", last)
	}
	outcomesMu.Lock()
	gotOutcomes := append([]harness.Outcome(nil), outcomes...)
	outcomesMu.Unlock()
	if len(gotOutcomes) != 2 || gotOutcomes[0] != harness.OutcomeCancelled || gotOutcomes[1] != harness.OutcomeFailed {
		t.Fatalf("outcomes = %v", gotOutcomes)
	}
}

func TestEngineHarnessCommandsDiscoveryAndChangedCatalog(t *testing.T) {
	eng, h := newFakeEngine(t, "claude", nil)
	fake := h.fake
	fake.CommandList = []harness.Command{{Name: "deploy", Description: "Deploy preview", Trigger: "/"}}
	th, err := eng.CreateThread(t.Context(), CreateThreadInput{WorkspaceMode: "quick", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if got := eng.CachedCommands("claude", th.WorktreePath); len(got) != 1 || got[0].Name != "deploy" {
		t.Fatalf("CachedCommands after discovery = %+v", got)
	}
	projected, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(projected.AvailableCommands) != 1 || projected.AvailableCommands[0].Name != "deploy" {
		t.Fatalf("projected commands = %+v", projected.AvailableCommands)
	}

	fake.QueueTurn(harnessTurnScript(
		harness.CommandsChanged{Commands: []harness.Command{
			{Name: "skill:docs", Description: "Docs", Trigger: "@"},
			{Name: "release", Description: "Release", Trigger: "/", Builtin: "review"},
		}},
	))
	if _, err := eng.SendMessage(t.Context(), th.ID, SendMessageInput{Text: "go"}); err != nil {
		t.Fatal(err)
	}
	waitUntilCore(t, func() bool {
		cur, err := eng.ThreadByID(th.ID)
		return err == nil && cur.Status == "ready" && len(cur.AvailableCommands) == 2
	})
	cur, _ := eng.ThreadByID(th.ID)
	if cur.AvailableCommands[0].Trigger != "@" || cur.AvailableCommands[0].Name != "skill:docs" ||
		cur.AvailableCommands[1].Builtin != "review" {
		t.Fatalf("adapter commands changed = %+v", cur.AvailableCommands)
	}
	if got := eng.CachedCommands("claude", th.WorktreePath); len(got) != 2 || got[1].Name != "release" {
		t.Fatalf("CachedCommands after update = %+v", got)
	}
}
