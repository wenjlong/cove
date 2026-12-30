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
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"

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

func prepareEngineTurnThread(app *App, th *Thread) (*Thread, *ChatTab) {
	app.clearDemoData()
	app.ensureEngine()
	if th.Status == StatusRunning && len(th.Messages) == 0 && len(th.Queue) == 0 {
		th.Status = StatusReady
	}
	setTestThreads(app, th)
	app.ActiveThreadID = th.ID
	app.openThreadInPane(app.focusedPane(), th.ID)
	tab := app.activeTab()
	if tab == nil || tab.ThreadID != th.ID {
		app.resetChatPanes()
		app.openThreadInPane(app.focusedPane(), th.ID)
		tab = app.activeTab()
	}
	if tab != nil {
		tab.ComposerInput = ""
		tab.QuotedRefs = nil
		tab.Attachments = nil
	}
	app.Sync()
	return th, tab
}

func prepareEngineTurnTestThread(app *App) (*Thread, *ChatTab) {
	return prepareEngineTurnThread(app, &Thread{
		ID:           "th-engine-test",
		Title:        "Engine test",
		Workspace:    WorkspaceQuick,
		Provider:     ProviderClaude,
		ModelLabel:   "Claude",
		Mode:         agent.ModeAsk,
		Status:       StatusReady,
		TerminalLogs: nil,
	})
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

func TestDesktopCIResultOwnedByEngineMarksUnreadAndPersists(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	const raw = "https://github.com/example-owner/mock-project/pull/42"
	head := strings.Repeat("a", 40)
	th := &Thread{
		ID: "th-ci-result", Title: "CI result", Workspace: WorkspaceQuick,
		Provider: ProviderClaude, Status: StatusReady,
		Messages: []*Message{
			{ID: "msg-user-push", IsUser: true, Text: "git push"},
			{ID: "msg-reply-push", Text: "Pushed", CI: []config.SavedCI{{Head: head, Branch: "feat/ci", URL: raw, Started: 1}}},
		},
	}
	setTestThreads(app, th)
	app.ActiveThreadID = th.ID
	app.Sync()
	tester.Frame()
	eng := app.ensureEngine()
	if _, err := app.workspaceMutator().SetThreadUnread(t.Context(), th.ID, false); err != nil {
		t.Fatalf("SetThreadUnread false: %v", err)
	}
	app.renderThreadFromEngine(th.ID)
	tester.Frame()
	if th.Unread {
		t.Fatal("thread should start read")
	}

	app.applyCI(raw, head, git.CheckPassed, nil)
	frameUntil(t, tester, "Engine-owned CI result", func() bool {
		return th.Unread && len(th.Messages) >= 2 &&
			len(th.Messages[1].CI) == 1 && th.Messages[1].CI[0].Result == string(git.CheckPassed)
	})
	canonical, err := eng.ThreadByID(th.ID)
	if err != nil || !canonical.Unread || len(canonical.Messages) < 2 ||
		canonical.Messages[len(canonical.Messages)-1].CI[0].Result != string(git.CheckPassed) {
		t.Fatalf("canonical CI state = %+v, %v", canonical, err)
	}
	loaded, err := config.Load(app.PrefsPath)
	if err != nil || len(loaded.Threads) != 1 || !loaded.Threads[0].Unread {
		t.Fatalf("persisted unread missing: %+v, %v", loaded.Threads, err)
	}
	saved, err := config.LoadThreadMessages(app.PrefsPath, th.ID)
	if err != nil || len(saved) < 2 || len(saved[len(saved)-1].CI) != 1 || saved[len(saved)-1].CI[0].Result != string(git.CheckPassed) {
		t.Fatalf("persisted CI result missing: %+v, %v", saved, err)
	}
}

func TestDesktopQueuedAutoDrainRunsFinishHookAndInlineDiff(t *testing.T) {
	repoDir := t.TempDir()
	initSynthGitRepo(t, repoDir, "main")

	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnThread(app, &Thread{
		ID: "th-inline-drain", Title: "Inline drain", RepoID: "repo-inline",
		BaseBranch: "main", WorktreePath: repoDir, Workspace: WorkspaceMainRepo,
		Provider: ProviderClaude, ModelLabel: "Claude", Mode: agent.ModeAsk, Status: StatusReady,
	})
	appendTestRepos(t, app, Repo{ID: "repo-inline", Name: "inline", Path: repoDir, BaseBranch: "main"})
	refreshTestThreadRecord(app, th)
	app.Sync()
	tester.Frame()

	tab.ComposerInput = "first inline turn"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)

	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Sample\n\nFirst turn edit.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tab.ComposerInput = "queued inline follow-up"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "queued inline follow-up", func() bool {
		return len(th.Queue) == 1 && th.Queue[0].Text == "queued inline follow-up"
	})

	turn.finish()
	next := nextDesktopEngineTurn(t, tester, runner)
	if next.req.Prompt != "queued inline follow-up" {
		t.Fatalf("queued follow-up prompt = %q", next.req.Prompt)
	}
	finishLog := "✓ "
	frameUntil(t, tester, "first queued turn finish hook and inline diff", func() bool {
		if len(th.Messages) < 2 {
			return false
		}
		firstReply := th.Messages[1]
		hasFinishLog := false
		for _, line := range th.TerminalLogs {
			if strings.HasPrefix(line, finishLog) {
				hasFinishLog = true
				break
			}
		}
		return hasFinishLog && firstReply.InlineDiff != nil && len(firstReply.InlineDiff.Files) == 1 &&
			firstReply.InlineDiff.Files[0].Path == "README.md" && !firstReply.ThinkingLive
	})
	if th.Messages[1].ThinkingLive {
		t.Fatal("finishing queued turn remained streaming while the next turn runs")
	}
	next.finish()
	frameUntil(t, tester, "queued follow-up finished", func() bool {
		return th.Status == StatusReady && len(th.Queue) == 0
	})
}

func TestDesktopDeniedApprovalKeepsRunningAndDrainsQueuedTurn(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	tab.ComposerInput = "first desktop turn"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)
	turn.emitEvent(agent.Event{
		Kind:             agent.EventApproval,
		ApprovalID:       "ap-desktop-deny",
		ApprovalHeadline: "Run blocked command",
		ToolLabel:        "Bash",
		ToolCommand:      "echo blocked",
	})
	frameUntil(t, tester, "denial approval card", func() bool {
		return th.Status == StatusWaiting && len(th.Messages) >= 2 && len(th.Messages[len(th.Messages)-1].Approvals) == 1
	})

	tab.ComposerInput = "queued after denial"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "queued follow-up", func() bool {
		return len(th.Queue) == 1 && th.Queue[0].Text == "queued after denial"
	})

	tester.Frame()
	if err := tester.Click(app.t("chat.deny")); err != nil {
		t.Fatalf("click deny: %v", err)
	}
	var decision desktopEngineApproval
	gotDecision := false
	frameUntil(t, tester, "denied approval resolved through Engine", func() bool {
		if !gotDecision {
			select {
			case decision = <-turn.approvals:
				gotDecision = true
			default:
				return false
			}
			if decision.id != "ap-desktop-deny" || decision.decision != agent.ApprovalDeny {
				t.Fatalf("denied approval decision = %+v", decision)
			}
		}
		return th.Status == StatusRunning && len(th.Queue) == 1
	})
	canonical, err := app.ensureEngine().ThreadByID(th.ID)
	if err != nil || canonical.Status != "running" || len(canonical.QueuedMessages) != 1 {
		t.Fatalf("canonical state after denial = %+v, %v", canonical, err)
	}

	turn.finish()
	next := nextDesktopEngineTurn(t, tester, runner)
	if next.req.Prompt != "queued after denial" {
		t.Fatalf("queued follow-up did not drain after denied approval: %q", next.req.Prompt)
	}
	next.finish()
	frameUntil(t, tester, "queued follow-up finished", func() bool {
		return th.Status == StatusReady && len(th.Queue) == 0
	})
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
	setTestThreads(a, th)
	a.ActiveThreadID = th.ID
	a.onEngineEvent(core.Event{Kind: "thread.error", Payload: map[string]any{"thread_id": th.ID, "error": "original hook error"}})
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
	if !app.workspaceAdapter().ownsDemoThread(th.ID) {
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
