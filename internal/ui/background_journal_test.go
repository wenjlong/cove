package coveui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/remote"
)

type journalBackgroundFixture struct {
	mu           sync.Mutex
	started      chan remote.DesktopRunRequest
	approved     chan struct{}
	acknowledged chan string
	onAction     func(remote.DesktopAction)
}

func (b *journalBackgroundFixture) Start(_ context.Context, _ string, req remote.DesktopRunRequest) error {
	b.started <- req
	return nil
}

func (b *journalBackgroundFixture) Watch(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
	emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "journal first"}})
	emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventApproval, ApprovalID: "journal-approval", ApprovalHeadline: "Run journal check"}})
	select {
	case <-b.approved:
	case <-ctx.Done():
		return ctx.Err()
	}
	emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: " journal second"}})
	emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
	return nil
}

func (b *journalBackgroundFixture) Action(_ context.Context, _ string, action remote.DesktopAction) error {
	if b.onAction != nil {
		b.onAction(action)
	}
	if action.ApprovalID == "journal-approval" {
		select {
		case <-b.approved:
		default:
			close(b.approved)
		}
	}
	return nil
}

func (b *journalBackgroundFixture) Acknowledge(id string) {
	if b.acknowledged != nil {
		b.acknowledged <- id
	}
}

func (b *journalBackgroundFixture) CloseThread(string) {}

type instantJournalFixture struct {
	started chan remote.DesktopRunRequest
	saved   chan struct{}
}

func (b *instantJournalFixture) Start(_ context.Context, _ string, req remote.DesktopRunRequest) error {
	b.started <- req
	return nil
}

func (b *instantJournalFixture) Watch(_ context.Context, _ string, emit func(remote.DesktopEvent)) error {
	emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "instant journal reply"}})
	emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
	return nil
}

func (b *instantJournalFixture) Action(context.Context, string, remote.DesktopAction) error {
	return nil
}

func (b *instantJournalFixture) Acknowledge(string) {
	if b.saved != nil {
		select {
		case b.saved <- struct{}{}:
		default:
		}
	}
}

func (b *instantJournalFixture) CloseThread(string) {}

func TestBackgroundClientNewThreadRunsThroughWorkspaceEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.BackgroundRuns = true
	fixture := &instantJournalFixture{started: make(chan remote.DesktopRunRequest, 1), saved: make(chan struct{}, 1)}
	app.EnableBackgroundRuns(fixture)
	app.clearDemoData()

	pane := app.focusedPane()
	tab := app.openBlankTabInMode(pane, NewSessionQuick)
	tab.NewProvider = ProviderClaude
	tab.NewModelID = "mock-model"
	tab.NewMode = agent.ModeAsk
	tab.NewPrompt = "Quick journal thread"
	app.Sync()
	tester.Frame()
	app.createThreadInTab(pane, tab)

	var req remote.DesktopRunRequest
	frameUntil(t, tester, "new background journal thread submission", func() bool {
		select {
		case req = <-fixture.started:
			return true
		default:
			return false
		}
	})
	th := app.activeThread()
	if th == nil || !app.engineOwnsThreadID(th.ID) || req.ThreadID != th.ID || req.Prompt != "Quick journal thread" {
		t.Fatalf("new background thread = %+v, request = %+v", th, req)
	}
	frameUntil(t, tester, "new background journal thread reply", func() bool {
		return th.Status == StatusReady && len(th.Messages) >= 2 && th.Messages[len(th.Messages)-1].Text == "instant journal reply"
	})
	if th.RunHandle != nil {
		t.Fatal("new background journal thread used a local handle")
	}
	canonical, err := app.workspaceReader().ThreadByID(th.ID)
	if err != nil || len(canonical.Messages) < 2 {
		t.Fatalf("canonical new background thread = %+v, %v", canonical, err)
	}
}

func TestBackgroundClientTurnRunsThroughWorkspaceEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.BackgroundRuns = true
	fixture := &journalBackgroundFixture{
		started:      make(chan remote.DesktopRunRequest, 1),
		approved:     make(chan struct{}),
		acknowledged: make(chan string, 1),
	}
	app.EnableBackgroundRuns(fixture)
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	tab.ComposerInput = "Run through journal"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)

	var req remote.DesktopRunRequest
	frameUntil(t, tester, "background journal submission", func() bool {
		select {
		case req = <-fixture.started:
			return true
		default:
			return false
		}
	})
	if req.ThreadID != th.ID || req.Prompt != "Run through journal" || req.Baseline == nil {
		t.Fatalf("journal request = %+v", req)
	}
	if app.Runner != nil {
		t.Fatal("background journal turn unexpectedly required a local runner")
	}

	frameUntil(t, tester, "background journal approval waiting", func() bool {
		return th.Status == StatusWaiting && len(th.Messages) == 2 && th.Messages[1].Text == "journal first"
	})
	if th.RunHandle != nil {
		t.Fatal("background journal turn used a local handle")
	}
	canonical, err := app.ensureEngine().ThreadByID(th.ID)
	if err != nil || canonical.Status != "waiting" || len(canonical.Messages) != 2 {
		t.Fatalf("canonical background thread = %+v, %v", canonical, err)
	}

	if err := tester.Click(app.t("chat.approveToolLabel")); err != nil {
		t.Fatalf("approve journal tool: %v", err)
	}
	acked := false
	frameUntil(t, tester, "background journal completion", func() bool {
		if !acked {
			select {
			case <-fixture.acknowledged:
				acked = true
			default:
			}
		}
		return acked && th.Status == StatusReady && len(th.Messages) == 2 && th.Messages[1].Text == "journal first journal second"
	})

	persisted, err := config.Load(app.PrefsPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(persisted.Threads) != 1 || len(persisted.Threads[0].Messages) < 2 ||
		persisted.Threads[0].Messages[1].Text != "journal first journal second" ||
		persisted.Threads[0].Messages[1].BackgroundRun != nil {
		t.Fatalf("persisted journal thread = %+v", persisted.Threads)
	}
}

func normalizedContractEvents(events []core.Event) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		label := ev.Kind
		switch payload := ev.Payload.(type) {
		case map[string]any:
			if status, ok := payload["status"].(string); ok && status != "" {
				label += ":" + status
			}
		case map[string]string:
			if status, ok := payload["status"]; ok && status != "" {
				label += ":" + status
			}
		case core.Approval:
			label += ":" + payload.Decision
		}
		out = append(out, label)
	}
	return out
}

func collectUntilFinished(t *testing.T, events <-chan core.Event) []core.Event {
	t.Helper()
	var collected []core.Event
	waitUntil(t, "thread.finished event", func() bool {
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
	return collected
}

func persistedTurnShape(t *testing.T, prefsPath, threadID string) []string {
	t.Helper()
	saved, err := config.LoadThreadMessages(prefsPath, threadID)
	if err != nil {
		t.Fatalf("LoadThreadMessages: %v", err)
	}
	var out []string
	for _, msg := range saved {
		role := "assistant"
		if msg.IsUser {
			role = "user"
		}
		line := role + "|" + msg.Text + "|" + msg.Outcome
		for _, ap := range msg.Approvals {
			line += "|ap:" + ap.Headline + ":" + ap.Decision
		}
		if len(msg.Questions) > 0 {
			var history []core.QuestionHistoryEntry
			if err := json.Unmarshal(msg.Questions, &history); err != nil {
				t.Fatalf("unmarshal question history: %v", err)
			}
			for _, qh := range history {
				line += "|q:"
				if qh.Submitted {
					line += "submitted"
				}
				if qh.Skipped {
					line += "skipped"
				}
				line += ":" + fmt.Sprintf("%+v", qh.Answers)
			}
		}
		out = append(out, line)
	}
	return out
}

func TestBackgroundJournalEventsMatchNormalEngineTurn(t *testing.T) {
	// Normal foreground turn through the Engine runner.
	normalPrefs := filepath.Join(t.TempDir(), "preferences.json")
	normal, normalTester := newHeadlessApp(false, "en")
	normal.PrefsPath = normalPrefs
	normal.clearDemoData()
	runner := newDesktopEngineRunner()
	normal.Runner = runner
	normalThread, normalTab := prepareEngineTurnTestThread(normal)
	normalTester.Frame()
	normalEngine := normal.ensureEngine()
	_, _, normalEvents, unsubNormal := normalEngine.Bus().Subscribe(normalEngine.Bus().Seq())
	defer unsubNormal()
	normalTab.ComposerInput = "parity prompt"
	normal.Sync()
	normalTester.Frame()
	normal.sendMessageInTab(normal.focusedPane(), normalTab)
	normalTurn := nextDesktopEngineTurn(t, normalTester, runner)
	normalTurn.emitEvent(agent.Event{Kind: agent.EventText, Text: "parity reply"})
	normalTurn.emitEvent(agent.Event{Kind: agent.EventToolStart, ToolID: "tool-parity", ToolKind: "command", ToolLabel: "Run parity", ToolCommand: "echo parity"})
	zero := 0
	normalTurn.emitEvent(agent.Event{Kind: agent.EventToolEnd, ToolID: "tool-parity", ToolKind: "command", ToolLabel: "Run parity", ToolCommand: "echo parity", ToolDetail: "ok", ToolExitCode: &zero})
	normalTurn.emitEvent(agent.Event{Kind: agent.EventApproval, ApprovalID: "parity-approval", ApprovalHeadline: "Approve parity", ToolLabel: "Bash", ToolCommand: "echo parity"})
	frameUntil(t, normalTester, "normal parity approval", func() bool {
		return normalThread.Status == StatusWaiting && len(normalEngine.Snapshot().Approvals) == 1 &&
			normalTester.HasText("echo parity")
	})
	if _, err := normal.workspaceMutator().ResolveApproval(context.Background(), normalThread.ID, "parity-approval", "approved"); err != nil {
		t.Fatalf("normal ResolveApproval: %v", err)
	}
	frameUntil(t, normalTester, "normal parity approval resolved", func() bool {
		select {
		case <-normalTurn.approvals:
			return true
		default:
			return len(normalEngine.Snapshot().Approvals) == 0
		}
	})
	normalTurn.emitEvent(agent.Event{Kind: agent.EventText, Text: " after approval"})
	normalTurn.emitEvent(agent.Event{
		Kind:       agent.EventQuestions,
		QuestionID: "parity-question",
		Questions: []agent.QuestionItem{{
			Prompt: "Pick parity", Required: true,
			Options: []agent.QuestionOption{{Number: 1, Label: "One"}, {Number: 2, Label: "Two"}},
		}},
	})
	frameUntil(t, normalTester, "normal parity question", func() bool {
		if normalThread.Status != StatusWaiting || !normalTester.HasText("Pick parity") {
			return false
		}
		th, err := normal.workspaceReader().ThreadByID(normalThread.ID)
		return err == nil && len(th.Messages) >= 2 && len(th.Messages[1].Questions) == 1
	})
	th, err := normal.workspaceReader().ThreadByID(normalThread.ID)
	if err != nil || len(th.Messages) < 2 {
		t.Fatalf("normal question thread = %+v, %v", th, err)
	}
	questionID := th.Messages[1].Questions[0].ID
	if _, err := normal.workspaceMutator().AnswerQuestion(context.Background(), normalThread.ID, questionID, core.AnswerQuestionInput{
		Answers: []agent.QuestionAnswer{{Selected: []int{1}}},
	}); err != nil {
		t.Fatalf("normal AnswerQuestion: %v", err)
	}
	frameUntil(t, normalTester, "normal parity question answered", func() bool {
		select {
		case <-normalTurn.answers:
			return true
		default:
			return false
		}
	})
	normalTurn.emitEvent(agent.Event{Kind: agent.EventText, Text: " after question"})
	normalTurn.finish()
	frameUntil(t, normalTester, "normal parity turn finished", func() bool {
		return normalThread.Status == StatusReady
	})
	normalCollected := collectUntilFinished(t, normalEvents)
	normalPersisted := persistedTurnShape(t, normalPrefs, normalThread.ID)
	normal.Close()

	// Background journal turn emitting the same event sequence.
	approvalAction := make(chan remote.DesktopAction, 1)
	questionAction := make(chan remote.DesktopAction, 1)
	client := &scriptedJournal{
		watchFn: func(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
			emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "parity reply"}})
			emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventToolStart, ToolID: "tool-parity", ToolKind: "command", ToolLabel: "Run parity", ToolCommand: "echo parity"}})
			emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventToolEnd, ToolID: "tool-parity", ToolKind: "command", ToolLabel: "Run parity", ToolCommand: "echo parity", ToolDetail: "ok", ToolExitCode: &zero}})
			emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventApproval, ApprovalID: "parity-approval", ApprovalHeadline: "Approve parity", ToolLabel: "Bash", ToolCommand: "echo parity"}})
			select {
			case action := <-approvalAction:
				emit(remote.DesktopEvent{ApprovalID: "parity-approval", Decision: action.Decision})
			case <-ctx.Done():
				return ctx.Err()
			}
			emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: " after approval"}})
			emit(remote.DesktopEvent{
				Agent: &core.JournalAgentEvent{
					Kind:       core.JournalEventQuestions,
					QuestionID: "parity-question",
					Questions: []agent.QuestionItem{{
						Prompt: "Pick parity", Required: true,
						Options: []agent.QuestionOption{{Number: 1, Label: "One"}, {Number: 2, Label: "Two"}},
					}},
				},
				StructuredQuestion: true,
			})
			select {
			case <-questionAction:
			case <-ctx.Done():
				return ctx.Err()
			}
			emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: " after question"}})
			emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
			return nil
		},
		actionFn: func(_ context.Context, _ string, action remote.DesktopAction) error {
			if action.ApprovalID != "" {
				select {
				case approvalAction <- action:
				default:
				}
			}
			if action.QuestionID != "" {
				select {
				case questionAction <- action:
				default:
				}
			}
			return nil
		},
	}
	bgApp, bgTester, bgPrefs := newJournalFlowApp(t, false, client)
	defer bgApp.Close()
	bgThread, bgTab := prepareEngineTurnTestThread(bgApp)
	bgTester.Frame()
	bgEngine := bgApp.ensureEngine()
	_, _, bgEvents, unsubBg := bgEngine.Bus().Subscribe(bgEngine.Bus().Seq())
	defer unsubBg()
	bgTab.ComposerInput = "parity prompt"
	bgApp.Sync()
	bgTester.Frame()
	bgApp.sendMessageInTab(bgApp.focusedPane(), bgTab)
	frameUntil(t, bgTester, "background parity approval", func() bool {
		return bgThread.Status == StatusWaiting && len(bgEngine.Snapshot().Approvals) == 1 &&
			bgTester.HasText("echo parity")
	})
	if _, err := bgApp.workspaceMutator().ResolveApproval(context.Background(), bgThread.ID, "parity-approval", "approved"); err != nil {
		t.Fatalf("background ResolveApproval: %v", err)
	}
	frameUntil(t, bgTester, "background parity question", func() bool {
		if bgThread.Status != StatusWaiting || !bgTester.HasText("Pick parity") {
			return false
		}
		th, err := bgApp.workspaceReader().ThreadByID(bgThread.ID)
		return err == nil && len(th.Messages) >= 2 && len(th.Messages[1].Questions) == 1
	})
	bgTh, err := bgApp.workspaceReader().ThreadByID(bgThread.ID)
	if err != nil || len(bgTh.Messages) < 2 {
		t.Fatalf("background question thread = %+v, %v", bgTh, err)
	}
	bgQuestionID := bgTh.Messages[1].Questions[0].ID
	if _, err := bgApp.workspaceMutator().AnswerQuestion(context.Background(), bgThread.ID, bgQuestionID, core.AnswerQuestionInput{
		Answers: []agent.QuestionAnswer{{Selected: []int{1}}},
	}); err != nil {
		t.Fatalf("background AnswerQuestion: %v", err)
	}
	frameUntil(t, bgTester, "background parity finished", func() bool {
		th, err := bgApp.workspaceReader().ThreadByID(bgThread.ID)
		return err == nil && th.Status == "ready"
	})
	bgFinal, err := bgApp.workspaceReader().ThreadByID(bgThread.ID)
	if err != nil {
		t.Fatalf("background final thread: %v", err)
	}
	if len(bgFinal.Messages) < 2 || !strings.Contains(bgFinal.Messages[1].Text, "parity reply") ||
		!strings.Contains(bgFinal.Messages[1].Text, "after approval") ||
		!strings.Contains(bgFinal.Messages[1].Text, "after question") {
		t.Fatalf("background final messages = %+v", bgFinal.Messages)
	}
	bgCollected := collectUntilFinished(t, bgEvents)
	bgPersisted := persistedTurnShape(t, bgPrefs, bgThread.ID)
	starts, _, _, acks, _, _ := client.snapshot()
	if len(starts) != 1 || len(acks) != 1 {
		t.Fatalf("background journal starts/acks = %d/%d", len(starts), len(acks))
	}

	got, want := normalizedContractEvents(bgCollected), normalizedContractEvents(normalCollected)
	// Approval/question resolution publishes status transitions and follow-up
	// deltas from concurrent UI callbacks; compare the emitted event multiset
	// rather than depending on that scheduling order.
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("background events differ from normal turn:\n got=%v\nwant=%v", got, want)
	}
	if !slices.Equal(bgPersisted, normalPersisted) {
		t.Fatalf("background persistence differs from normal turn:\n got=%v\nwant=%v", bgPersisted, normalPersisted)
	}
}
