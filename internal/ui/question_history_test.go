package coveui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo"
)

func TestQuestionStatusAndHistory(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	th := a.activeThread()
	th.IsDemo, th.Status, th.Provider = false, StatusRunning, ProviderCodex
	m := &Message{ID: "mock-answer", ThinkingLive: true}
	th.Messages, th.runningMessage = []*Message{m}, m
	a.Sync()
	tester.Frame()
	first, second := &captureQuestionReply{pending: true}, &captureQuestionReply{pending: true}
	for _, reply := range []*captureQuestionReply{first, second} {
		a.applyDesktopEventForTest(th, m, agent.Event{Kind: agent.EventQuestions, QuestionRequest: reply, Questions: []agent.QuestionItem{
			{Prompt: "Mock color?", Options: []agent.QuestionOption{{Label: "Blue"}}},
			{Prompt: "Mock credential?", IsSecret: true, TextInput: &agent.QuestionTextInput{Prefill: "mock-prefill"}},
		}}, nil, false)
	}
	if !threadMatchesSidebarFilter(th, 1, "") {
		t.Error("waiting filter missed a blocking request")
	}
	before := string(savedMessagesForTest(t, a, th)[0].Questions)
	if !a.resolveLiveQuestion(th, m.LiveQuestions[0], []agent.QuestionAnswer{{Selected: []int{0}}, {Other: "mock-credential"}}, false) {
		t.Fatal("reply rejected")
	}
	if th.Status != StatusWaiting || before == string(savedMessagesForTest(t, a, th)[0].Questions) {
		t.Error("another question is still pending or history did not change")
	}
	second.pending = false
	a.applyDesktopEventForTest(th, m, agent.Event{Kind: agent.EventQuestions}, nil, false)
	if th.Status != StatusRunning || m.hasPendingQuestionRPC() {
		t.Fatal("withdrawn request still blocking")
	}
	m.finishStream()
	saved := savedMessagesForTest(t, a, th)
	raw, _ := json.Marshal(saved)
	if strings.Contains(string(raw), "mock-credential") || strings.Contains(string(raw), "mock-prefill") {
		t.Fatal("secret saved")
	}
	restored := NewApp()
	restored.DisableLiveTerminal()
	restored.ApplyPreferences("", config.Preferences{Onboarded: true, Threads: []config.SavedThread{{ID: "mock", Workspace: "quick", Provider: "codex", Messages: saved}}})
	got := restored.threadByID("mock").Messages[0]
	if len(got.LiveQuestions) != 2 || !got.LiveQuestions[0].Submitted || !got.LiveQuestions[0].Answers[0].Selected[0] || got.hasPendingQuestionRPC() {
		t.Fatalf("incorrectly restored questions %v", got.LiveQuestions)
	}
}

func TestBackgroundQuestionSidebar(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	a.BackgroundRuns = true
	client := &scriptedJournal{
		watchFn: func(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
			emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventText, Text: "Choose one."}})
			emit(remote.DesktopEvent{Agent: &agent.Event{Kind: agent.EventQuestions, QuestionID: "mock-block", Questions: mockAsyncQuestion().Questions}, StructuredQuestion: true})
			<-ctx.Done()
			return ctx.Err()
		},
	}
	a.EnableBackgroundRuns(client)
	defer a.Close()
	th, tab := prepareEngineTurnTestThread(a)
	tester.Frame()
	tab.ComposerInput = "which shape"
	a.Sync()
	tester.Frame()
	a.sendMessageInTab(a.focusedPane(), tab)
	frameUntil(t, tester, "background journal question waiting filter", func() bool {
		return th.Status == StatusWaiting && len(th.Messages) == 2 &&
			len(th.Messages[1].LiveQuestions) == 1 && th.Messages[1].LiveQuestions[0].engineQuestionID != "" &&
			threadMatchesSidebarFilter(th, 1, "") && tester.HasText("Which shape?")
	})
}

func TestAsyncQuestionPosition(t *testing.T) {
	for _, dark := range []bool{false, true} {
		locale := "en"
		if dark {
			locale = "zh-Hans"
		}
		a, tester := newHeadlessApp(dark, locale)
		th := a.activeThread()
		th.Provider, th.Status = ProviderCodex, StatusRunning
		m := &Message{ID: "mock-message", ThinkingLive: true}
		th.Messages = []*Message{m}
		q := mockAsyncQuestion()
		for _, ev := range []agent.Event{{Kind: agent.EventText, Text: q.Text}, q, {Kind: agent.EventToolEnd, ToolID: "mock-tool", ToolAction: agent.ToolActionRead, ToolTarget: "mock.txt"}, {Kind: agent.EventText, Text: "Mock follow-up."}} {
			a.applyDesktopEventForTest(th, m, ev, nil, false)
		}
		a.Sync()
		tester.Advance(time.Second)
		if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
			name := "feed-light.png"
			if dark {
				name = "feed-dark.png"
			}
			savePNG(t, filepath.Join(dir, name), tester.Image())
		}
		ask, ok := tester.Find("Which shape?")
		read, found := tester.Find("mock.txt")
		if !ok || !found || ask.Y >= read.Y || th.Status != StatusRunning {
			t.Fatalf("question y=%v (%t) read y=%v (%t)", ask.Y, ok, read.Y, found)
		}
	}
}

func TestAsyncQuestionRemote(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	m := &Message{ID: "mock-output", ThinkingLive: true}
	th := &Thread{ID: "mock-thread", Provider: ProviderCodex, Status: StatusRunning, Messages: []*Message{m}, runningMessage: m}
	setTestThreads(a, th)
	a.applyDesktopEventForTest(th, m, mockAsyncQuestion(), nil, false)
	cards := th.pendingQuestionCards(m)
	if len(cards) != 1 {
		t.Fatal("missing async question")
	}
	a.seedThreadViewForTest(th)
	eng := a.ensureEngine()
	err := eng.AnswerQuestion(t.Context(), th.ID, questionCardID(m, cards[0]), core.AnswerQuestionInput{Answers: []agent.QuestionAnswer{{Selected: []int{1}}}})
	if err != nil || len(th.Queue) != 1 || th.Queue[0].Text != "> Which shape?\n\nSquare" || len(th.pendingQuestionCards(m)) != 0 || !m.ThinkingLive {
		t.Fatalf("reply %v queue %+v", err, th.Queue)
	}
}

func TestFeedQuestionJump(t *testing.T) {
	a, tester := newHeadlessApp(false, "en")
	defer a.Close()
	var notificationID string
	a.notifyFunc = func(n mygo.NotificationOptions) { notificationID = n.ID }
	th := a.activeThread()
	th.Status, th.Provider = StatusRunning, ProviderCodex
	m := &Message{ID: "mock-turn", ThinkingLive: true}
	th.Messages = []*Message{m}
	a.applyDesktopEventForTest(th, m, mockAsyncQuestion(), nil, false)
	a.applyDesktopEventForTest(th, m, agent.Event{Kind: agent.EventText, Text: strings.Repeat("Mock status.\n\n", 52)}, nil, false)
	a.Sync()
	tester.Advance(time.Second)
	tab := a.activeTab()
	tab.chatScroll().ScrollTo(0, tab.chatScroll().MaxY())
	tester.Advance(time.Second)
	if err := tester.Click("Go to question"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if tab.chatScroll().Y() >= tab.chatScroll().MaxY() {
		t.Fatal("did not jump to earlier question")
	}
	tab.chatScroll().ScrollTo(0, tab.chatScroll().MaxY())
	tester.Advance(time.Second)
	a.HandleNotificationClick(notificationID)
	tester.Advance(time.Second)
	if tab.chatScroll().Y() >= tab.chatScroll().MaxY() {
		t.Fatal("notification did not jump to earlier question")
	}

	tab.chatScroll().ScrollTo(0, tab.chatScroll().MaxY())
	tester.Advance(time.Second)
	a.switchHost(remote.Host{URL: "http://127.0.0.1:0", Name: "Synthetic host"})
	tester.Frame()
	a.HandleNotificationClick(notificationID)
	tester.Advance(time.Second)
	prompt, ok := tester.Find("Which shape?")
	if a.remoteWorkspace() != nil || !ok || !a.chatAreaBounds.Contains(prompt.Center()) {
		t.Fatal("notification lost the question when remounting the local chat")
	}
}

func TestFeedAsyncEcho(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	q := mockAsyncQuestion()
	m := &Message{ID: "mock-output", ThinkingLive: true, Text: "Mock introduction.\n\n" + q.Text}
	th := &Thread{ID: "mock-thread", Provider: ProviderCodex, Status: StatusRunning, Messages: []*Message{m}, runningMessage: m}
	setTestThreads(a, th)
	a.applyDesktopEventForTest(th, m, q, nil, false)
	snap := a.remoteThreadForTest(th, nil, true).Messages[0]
	if len(snap.Questions) != 1 || snap.Questions[0].BeforeText == nil || *snap.Questions[0].BeforeText != "Mock introduction." || m.Text != snap.Text {
		t.Fatal("missing mobile presentation or changed original text")
	}
}

func TestAsyncQuestionSkipSaved(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			a, tester := newHeadlessApp(dark, "en")
			defer a.Close()
			a.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			runner := newDesktopEngineRunner()
			a.Runner = runner
			th, tab := prepareEngineTurnTestThread(a)
			th.Provider = ProviderCodex
			tester.Frame()
			tab.ComposerInput = "ask"
			a.Sync()
			tester.Frame()
			a.sendMessageInTab(a.focusedPane(), tab)
			turn := nextDesktopEngineTurn(t, tester, runner)
			ev := mockAsyncQuestion()
			turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "Preview ready.\n\n" + ev.Text})
			turn.emitEvent(ev)
			frameUntil(t, tester, "async question card rendered", func() bool {
				if len(th.Messages) < 2 {
					return false
				}
				msg := th.Messages[len(th.Messages)-1]
				return len(msg.LiveQuestions) == 1 && msg.LiveQuestions[0].engineQuestionID != "" && tester.HasText("Which shape?")
			})
			tester.Frame()
			if err := tester.Click("Skip"); err != nil {
				t.Fatal(err)
			}
			msgID := th.Messages[len(th.Messages)-1].ID
			frameUntil(t, tester, "skipped question committed to Engine", func() bool {
				canonical, err := a.workspaceReader().ThreadMessageByID(th.ID, msgID)
				return err == nil && len(canonical.QuestionHistory) == 1 && canonical.QuestionHistory[0].Skipped
			})
			turn.finish()
			frameUntil(t, tester, "skipped question turn finished", func() bool { return th.Status == StatusReady })
			saved, err := config.LoadThreadMessages(a.PrefsPath, th.ID)
			if err != nil || len(saved) != 2 {
				t.Fatalf("load: %v %+v", err, saved)
			}
			restored := NewApp()
			restored.DisableLiveTerminal()
			defer restored.Close()
			restored.ApplyPreferences("", config.Preferences{Onboarded: true, Threads: []config.SavedThread{{
				ID: th.ID, Workspace: "quick", Provider: "codex", Title: th.Title, Messages: saved,
			}}})
			got := restored.threadByID(th.ID)
			if got == nil || len(got.Messages) < 2 {
				t.Fatalf("restored thread = %+v", got)
			}
			last := got.Messages[len(got.Messages)-1]
			hasSkipped := false
			for _, card := range last.questionCards() {
				if card.Skipped && !card.Submitted {
					hasSkipped = true
				}
			}
			if !hasSkipped {
				t.Fatalf("skipped question reopened on restart: %+v", last.LiveQuestions)
			}
		})
	}
}

func TestAsyncQuestionAbnormalExit(t *testing.T) {
	for _, outcome := range []agent.TurnOutcome{agent.TurnCancelled, agent.TurnFailed, agent.TurnInterrupted} {
		t.Run(string(outcome), func(t *testing.T) {
			a := NewApp()
			a.DisableLiveTerminal()
			m := &Message{ID: "mock-output", ThinkingLive: true}
			th := &Thread{ID: "mock-thread", Provider: ProviderCodex, Status: StatusRunning, Messages: []*Message{m}, runningMessage: m, IsDemo: true}
			th.RunHandle = agent.NewRunHandle(func() {}, make(chan struct{}))
			setTestThreads(a, th)
			a.applyDesktopEventForTest(th, m, mockAsyncQuestion(), nil, false)
			if th.pendingAsyncQuestions() != 1 {
				t.Fatal("missing question")
			}
			if outcome == agent.TurnCancelled {
				th.cancelTurnForTest()
			} else {
				a.applyDesktopEventForTest(th, m, agent.Event{Kind: agent.EventDone, Outcome: outcome}, nil, false)
			}
			snap := a.remoteThreadForTest(th, nil, true).Messages[0]
			if th.pendingAsyncQuestions() != 0 || len(snap.Questions) != 0 {
				t.Fatal("question still pending after abnormal exit")
			}
			var restored Message
			restored.restoreQuestions(m.savedQuestions())
			if len(restored.LiveQuestions) != 1 || !restored.LiveQuestions[0].Skipped {
				t.Fatal("cancelled question should remain read-only in history")
			}
		})
	}
}
