package coveui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/core"

	"github.com/egoist/mygo/ui"
)

type desktopEngineApproval struct {
	id       string
	decision agent.ApprovalDecision
}

type desktopEngineAnswer struct {
	id     string
	answer string
}

type desktopEngineTurn struct {
	req       agent.RunRequest
	emit      func(agent.Event)
	done      chan struct{}
	cancelled chan struct{}
	steered   chan string
	approvals chan desktopEngineApproval
	answers   chan desktopEngineAnswer
	doneOnce  sync.Once
	cancelOne sync.Once
}

func (t *desktopEngineTurn) emitEvent(ev agent.Event) {
	if t.emit != nil {
		t.emit(ev)
	}
}

func (t *desktopEngineTurn) finish() {
	t.emitEvent(agent.Event{Kind: agent.EventDone})
	t.doneOnce.Do(func() { close(t.done) })
}

type desktopEngineRunner struct {
	mu      sync.Mutex
	failErr error
	turns   chan *desktopEngineTurn
}

func newDesktopEngineRunner() *desktopEngineRunner {
	return &desktopEngineRunner{turns: make(chan *desktopEngineTurn, 8)}
}

func (r *desktopEngineRunner) Start(_ context.Context, req agent.RunRequest, emit func(agent.Event)) (*agent.RunHandle, error) {
	r.mu.Lock()
	failErr := r.failErr
	r.mu.Unlock()
	if failErr != nil {
		return nil, failErr
	}
	turn := &desktopEngineTurn{
		req:       req,
		emit:      emit,
		done:      make(chan struct{}),
		cancelled: make(chan struct{}),
		steered:   make(chan string, 4),
		approvals: make(chan desktopEngineApproval, 4),
		answers:   make(chan desktopEngineAnswer, 4),
	}
	cancel := func() {
		turn.cancelOne.Do(func() { close(turn.cancelled) })
		turn.doneOnce.Do(func() { close(turn.done) })
	}
	handle := agent.NewInteractiveRunHandle(cancel, turn.done, func(approvalID string, decision agent.ApprovalDecision) bool {
		select {
		case turn.approvals <- desktopEngineApproval{id: approvalID, decision: decision}:
		default:
		}
		return true
	}).WithUserInputResolver(func(questionID, answer string) bool {
		select {
		case turn.answers <- desktopEngineAnswer{id: questionID, answer: answer}:
		default:
		}
		return true
	}).WithSteer(func(prompt string, _ []string) bool {
		select {
		case turn.steered <- prompt:
		default:
		}
		return true
	})
	r.turns <- turn
	return handle, nil
}

func nextDesktopEngineTurn(t *testing.T, tester *ui.Tester, runner *desktopEngineRunner) *desktopEngineTurn {
	t.Helper()
	var turn *desktopEngineTurn
	frameUntil(t, tester, "scripted Engine turn", func() bool {
		select {
		case turn = <-runner.turns:
			return true
		default:
			return false
		}
	})
	return turn
}

func prepareEngineTurnTestThread(app *App) (*Thread, *ChatTab) {
	th, tab := app.activeThread(), app.activeTab()
	th.IsDemo = false
	th.Workspace = WorkspaceQuick
	th.WorktreePath = ""
	th.RepoID = ""
	th.Provider = ProviderClaude
	th.ModelLabel = "Claude"
	th.ModelID = ""
	th.Mode = agent.ModeAsk
	th.Status = StatusReady
	th.Messages = nil
	th.Queue = nil
	th.TerminalLogs = nil
	th.RunHandle = nil
	th.runningMessage = nil
	th.SessionID = ""
	th.Unread = false
	th.goal = nil
	th.tasks = nil
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.Attachments = nil
	app.Sync()
	return th, tab
}

func TestDesktopTurnSubmitLiveRenderingAndStopThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	tab.ComposerInput = "Hello Engine"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)
	if turn.req.Prompt != "Hello Engine" || turn.req.ThreadID != th.ID {
		t.Fatalf("engine request = %+v", turn.req)
	}
	if th.RunHandle != nil {
		t.Fatal("desktop turn owned a RunHandle instead of Engine")
	}
	frameUntil(t, tester, "Engine turn transcript", func() bool {
		return th.Status == StatusRunning && len(th.Messages) == 2 && th.Messages[1].ThinkingLive
	})
	eng := app.ensureEngine()
	canonical, err := eng.ThreadByID(th.ID)
	if err != nil || canonical.Status != "running" || len(canonical.Messages) != 2 {
		t.Fatalf("canonical Engine thread = %+v, %v", canonical, err)
	}
	if tab.ComposerInput != "" {
		t.Fatalf("composer was not cleared after Engine accept: %q", tab.ComposerInput)
	}

	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "Engine streaming reply"})
	frameUntil(t, tester, "live Engine text projection", func() bool {
		return len(th.Messages) == 2 && th.Messages[1].Text == "Engine streaming reply" && tester.HasText("Engine streaming reply")
	})
	tester.Frame()
	if !tester.HasText(app.t("chat.stop")) {
		t.Fatal("running Engine turn did not expose Stop")
	}

	if err := tester.Click(app.t("chat.stop")); err != nil {
		t.Fatalf("click Stop: %v", err)
	}
	frameUntil(t, tester, "Engine turn cancelled", func() bool {
		select {
		case <-turn.cancelled:
			return th.Status == StatusReady && len(th.Messages) == 2 && !th.Messages[1].ThinkingLive
		default:
			return false
		}
	})
	tester.Frame()
	canonical, err = eng.ThreadByID(th.ID)
	if err != nil || canonical.Status != "ready" || canonical.Messages[1].IsStreaming {
		t.Fatalf("Engine cancel state = %+v, %v", canonical, err)
	}
}

func TestDesktopTurnApprovalAndQuestionThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	// Submit a turn and resolve an interactive approval card through Engine.
	tab.ComposerInput = "Run checks"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)
	turn.emitEvent(agent.Event{
		Kind:             agent.EventApproval,
		ApprovalID:       "ap-desktop-1",
		ApprovalHeadline: "Run synthetic check",
		ToolLabel:        "Bash",
		ToolCommand:      "echo ok",
	})
	eng := app.ensureEngine()
	frameUntil(t, tester, "approval card rendered", func() bool {
		return th.Status == StatusWaiting && len(eng.Snapshot().Approvals) == 1 &&
			len(th.Messages) >= 2 && len(th.Messages[len(th.Messages)-1].Approvals) == 1 &&
			tester.HasText("echo ok")
	})
	if err := tester.Click(app.t("chat.approveToolLabel")); err != nil {
		t.Fatalf("click approve: %v", err)
	}
	var approval desktopEngineApproval
	gotApproval := false
	frameUntil(t, tester, "approval resolved via Engine", func() bool {
		if !gotApproval {
			select {
			case approval = <-turn.approvals:
				gotApproval = true
			default:
				return false
			}
			if approval.id != "ap-desktop-1" || approval.decision != agent.ApprovalAllowOnce {
				t.Fatalf("approval decision = %+v", approval)
			}
		}
		return len(eng.Snapshot().Approvals) == 0 && th.Status != StatusWaiting
	})

	// Emit a structured question on the same turn and answer it through Engine.
	turn.emitEvent(agent.Event{
		Kind:       agent.EventQuestions,
		QuestionID: "q-desktop-1",
		Questions: []agent.QuestionItem{{
			Prompt: "Pick color", Required: true,
			Options: []agent.QuestionOption{{Number: 1, Label: "Amber"}, {Number: 2, Label: "Blue"}},
		}},
	})
	frameUntil(t, tester, "structured question rendered", func() bool {
		if th.Status != StatusWaiting || len(th.Messages) == 0 {
			return false
		}
		last := th.Messages[len(th.Messages)-1]
		return last.Questions != nil && last.Questions.engineQuestionID != "" && tester.HasText("Pick color")
	})
	if err := tester.Click("2. Blue"); err != nil {
		t.Fatalf("click question option: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("chat.questionSubmit")); err != nil {
		t.Fatalf("click question submit: %v", err)
	}
	var answer desktopEngineAnswer
	gotAnswer := false
	frameUntil(t, tester, "question answered via Engine", func() bool {
		if !gotAnswer {
			select {
			case answer = <-turn.answers:
				gotAnswer = true
			default:
				return false
			}
			if answer.id != "q-desktop-1" || !strings.Contains(answer.answer, "Blue") {
				t.Fatalf("question answer = %+v", answer)
			}
		}
		return th.Status == StatusRunning
	})
	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "All set"})
	frameUntil(t, tester, "turn after answer", func() bool {
		return len(th.Messages) >= 2 && th.Messages[len(th.Messages)-1].Text == "All set"
	})
	turn.finish()
	frameUntil(t, tester, "turn finished", func() bool { return th.Status == StatusReady })
}

func TestDesktopEngineLifecycleEventsEmittedOnceInOrder(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	eng := app.ensureEngine()
	_, _, events, unsub := eng.Bus().Subscribe(eng.Bus().Seq())
	defer unsub()

	tab.ComposerInput = "Lifecycle ordering"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)

	turn.emitEvent(agent.Event{
		Kind:             agent.EventApproval,
		ApprovalID:       "ap-life-1",
		ApprovalHeadline: "Run lifecycle check",
		ToolLabel:        "Bash",
		ToolCommand:      "echo lifecycle",
	})
	frameUntil(t, tester, "lifecycle approval card", func() bool {
		return th.Status == StatusWaiting && len(eng.Snapshot().Approvals) == 1
	})
	if err := tester.Click(app.t("chat.approveToolLabel")); err != nil {
		t.Fatalf("approve: %v", err)
	}
	frameUntil(t, tester, "lifecycle approval resolved", func() bool {
		return len(eng.Snapshot().Approvals) == 0 && th.Status != StatusWaiting
	})

	turn.emitEvent(agent.Event{
		Kind:       agent.EventQuestions,
		QuestionID: "q-life-1",
		Questions: []agent.QuestionItem{{
			Prompt: "Pick one", Required: true,
			Options: []agent.QuestionOption{{Number: 1, Label: "Amber"}, {Number: 2, Label: "Blue"}},
		}},
	})
	frameUntil(t, tester, "lifecycle question card", func() bool {
		if th.Status != StatusWaiting || len(th.Messages) == 0 {
			return false
		}
		card := th.Messages[len(th.Messages)-1].Questions
		return card != nil && card.engineQuestionID != "" && tester.HasText("Pick one")
	})
	if err := tester.Click("1. Amber"); err != nil {
		t.Fatalf("pick question option: %v", err)
	}
	tester.Frame()
	if err := tester.Click(app.t("chat.questionSubmit")); err != nil {
		t.Fatalf("submit question: %v", err)
	}
	frameUntil(t, tester, "lifecycle question answered", func() bool {
		return th.Status == StatusRunning
	})
	turn.finish()
	frameUntil(t, tester, "lifecycle turn finished", func() bool {
		return th.Status == StatusReady
	})

	var collected []core.Event
	frameUntil(t, tester, "lifecycle event stream", func() bool {
		for {
			select {
			case ev := <-events:
				collected = append(collected, ev)
				if ev.Kind == "thread.finished" {
					return true
				}
			default:
				return false
			}
		}
	})

	counts := map[string]int{}
	first := map[string]int{}
	for i, ev := range collected {
		counts[ev.Kind]++
		if _, ok := first[ev.Kind]; !ok {
			first[ev.Kind] = i
		}
	}
	for kind, want := range map[string]int{
		"approval.requested": 1,
		"approval.resolved":  1,
		"question.updated":   1,
		"question.resolved":  1,
		"thread.finished":    1,
	} {
		if counts[kind] != want {
			t.Fatalf("%s emitted %d times, want %d; events=%v", kind, counts[kind], want, eventKinds(collected))
		}
	}
	if first["approval.requested"] > first["approval.resolved"] {
		t.Fatalf("approval lifecycle out of order: %v", eventKinds(collected))
	}
	if first["question.updated"] > first["question.resolved"] {
		t.Fatalf("question lifecycle out of order: %v", eventKinds(collected))
	}
	if first["approval.resolved"] > first["thread.finished"] || first["question.resolved"] > first["thread.finished"] {
		t.Fatalf("terminal event arrived before lifecycle resolution: %v", eventKinds(collected))
	}
}

func eventKinds(events []core.Event) []string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = ev.Kind
	}
	return out
}

func TestDesktopTextQuestionUsesLocalizedOtherThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "fr")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	tab.ComposerInput = "Ask question"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)
	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "Which color?\n- [1] Red\n- [2] Blue"})
	turn.finish()
	frameUntil(t, tester, "text question card", func() bool {
		if th.Status != StatusReady || len(th.Messages) < 2 {
			return false
		}
		card := th.Messages[len(th.Messages)-1].Questions
		return card != nil && card.engineQuestionID != "" && tester.HasText("Which color?")
	})
	tester.Frame()
	otherLabel := app.t("chat.questionOther")
	if !tester.HasText(otherLabel) {
		t.Fatalf("localized Other option missing: %q", otherLabel)
	}
	if err := tester.Click(otherLabel); err != nil {
		t.Fatalf("click %q: %v", otherLabel, err)
	}
	tester.Frame()
	if err := tester.Click(app.t("chat.questionOtherPlaceholder")); err != nil {
		t.Fatalf("click other input: %v", err)
	}
	tester.Type("Turquoise")
	tester.Frame()
	if err := tester.Click(app.t("chat.questionSubmit")); err != nil {
		t.Fatalf("submit other answer: %v", err)
	}
	turn2 := nextDesktopEngineTurn(t, tester, runner)
	if want := otherLabel + ": Turquoise"; turn2.req.Prompt != want {
		t.Fatalf("question reply prompt = %q, want %q", turn2.req.Prompt, want)
	}
	turn2.finish()
	frameUntil(t, tester, "question follow-up turn finished", func() bool { return th.Status == StatusReady })
}

func TestDesktopQueueAndSteerThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	tab.ComposerInput = "first task"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)

	tab.ComposerInput = "queued follow-up"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "queued message in Engine", func() bool {
		return len(th.Queue) == 1 && th.Queue[0].Text == "queued follow-up"
	})
	tester.Frame()
	if !tester.HasText("queued follow-up") {
		t.Fatal("queued prompt missing from rendered queue strip")
	}

	app.steerQueuedMessage(app.focusedPane(), tab, th, 0)
	var steered string
	gotSteer := false
	frameUntil(t, tester, "native steer accepted", func() bool {
		if !gotSteer {
			select {
			case steered = <-turn.steered:
				gotSteer = true
			default:
				return false
			}
			if steered != "queued follow-up" {
				t.Fatalf("steer prompt = %q", steered)
			}
		}
		return len(th.Queue) == 0 && len(th.Messages) >= 4
	})
	if th.Messages[2].Text != "queued follow-up" || th.Messages[3].IsUser {
		t.Fatalf("chronology after steer = %+v", th.Messages)
	}
	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "after steer"})
	frameUntil(t, tester, "post-steer assistant text", func() bool {
		return len(th.Messages) >= 4 && th.Messages[3].Text == "after steer" && tester.HasText("after steer")
	})
	turn.finish()
	frameUntil(t, tester, "steered turn finished", func() bool { return th.Status == StatusReady })
}

func TestDesktopAgentStartFailureThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.NotifyComplete = false
	runner := newDesktopEngineRunner()
	launchErr := errors.New("synthetic Engine launch failure")
	runner.failErr = launchErr
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	tab.ComposerInput = "fail now"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "Engine start failure", func() bool {
		return th.Status == StatusReady && len(th.Messages) >= 2 && th.Messages[1].outcome == agent.TurnFailed
	})
	msg := th.Messages[len(th.Messages)-1]
	if msg.lastError != launchErr.Error() || !strings.Contains(msg.Text, launchErr.Error()) {
		t.Fatalf("failure transcript = %+v", msg)
	}
	if !th.Unread {
		t.Fatal("failed Engine turn should mark the thread unread")
	}
	canonical, err := app.ensureEngine().ThreadByID(th.ID)
	if err != nil || canonical.Status != "ready" || canonical.Unread != true || !strings.Contains(canonical.Messages[len(canonical.Messages)-1].Text, launchErr.Error()) {
		t.Fatalf("canonical failure state = %+v, %v", canonical, err)
	}
}

func TestDesktopHookAgentStartFailureShowsToast(t *testing.T) {
	a := &App{}
	a.DisableLiveTerminal()
	th := &Thread{ID: "th-hook-failure", Status: StatusRunning, Messages: []*Message{{ID: "m-hook-failure"}}}
	a.Threads = []*Thread{th}
	a.ActiveThreadID = th.ID
	a.onEngineAgentEvent(th.ID, "m-hook-failure", agent.Event{Kind: agent.EventError, Err: "original hook error"})
	msg := th.Messages[0]
	if msg.outcome != agent.TurnFailed || msg.lastError != "original hook error" {
		t.Fatalf("hook failure sidecar = %+v", msg)
	}
	if !strings.Contains(a.pendingToast, "original hook error") {
		t.Fatalf("toast = %q, want original error", a.pendingToast)
	}
}

func TestDemoFixtureTurnStaysUILocal(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app.PrefsPath = prefsPath
	th, tab := app.activeThread(), app.activeTab()
	if !th.IsDemo {
		t.Fatal("expected seeded demo fixture thread")
	}
	th.Messages = nil
	tab.ComposerInput = "demo preview"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "demo fixture reply", func() bool {
		return len(th.Messages) >= 2
	})
	select {
	case turn := <-runner.turns:
		t.Fatalf("demo fixture entered Engine runner: %+v", turn.req)
	default:
	}
	if app.Engine != nil {
		t.Fatalf("demo fixture created Engine state: %+v", app.Engine.Snapshot().Threads)
	}
	if data, err := os.ReadFile(prefsPath); err == nil && strings.Contains(string(data), th.ID) {
		t.Fatalf("demo fixture leaked into persisted preferences: %s", data)
	}
}
