package coveui

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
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
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "journal first"}})
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventApproval, ApprovalID: "journal-approval", ApprovalHeadline: "Run journal check"}})
	select {
	case <-b.approved:
	case <-ctx.Done():
		return ctx.Err()
	}
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: " journal second"}})
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventDone}})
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
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "instant journal reply"}})
	emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventDone}})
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
	if th == nil || th.IsDemo || req.ThreadID != th.ID || req.Prompt != "Quick journal thread" {
		t.Fatalf("new background thread = %+v, request = %+v", th, req)
	}
	frameUntil(t, tester, "new background journal thread reply", func() bool {
		return th.Status == StatusReady && len(th.Messages) >= 2 && th.Messages[len(th.Messages)-1].Text == "instant journal reply"
	})
	if th.background != nil || th.RunHandle != nil {
		t.Fatal("new background journal thread used the legacy background path")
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
	if th.background != nil || th.RunHandle != nil {
		t.Fatal("background journal turn used the legacy UI background path")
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
