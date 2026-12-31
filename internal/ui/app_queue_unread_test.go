package coveui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cove/internal/agent"

	"github.com/egoist/mygo/ui"
)

func TestMessageQueueAutoDrainPromoteEditAndRemove(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	runner := &mockQueueRunner{started: make(chan *controllableTurn, 8)}
	app.Runner = runner
	setTestThreads(app, &Thread{
		ID: "th-queue-auto", Workspace: WorkspaceQuick, Provider: ProviderClaude,
		ModelLabel: "Claude", Mode: agent.ModeAsk, Status: StatusReady,
	})
	app.ActiveThreadID = "th-queue-auto"
	app.resetChatPanes()
	app.Sync()
	tester.Frame()
	th := app.activeThread()
	tab := app.activeTab()

	// 1. Start Turn 1.
	tab.ComposerInput = "first task"
	app.Sync()
	tester.Frame()
	if err := tester.Click("发送"); err != nil {
		t.Fatalf("send first task: %v", err)
	}
	turn1 := waitTurnStart(t, tester, runner.started)
	if turn1.prompt != "first task" {
		t.Fatalf("expected turn1 prompt 'first task', got %q", turn1.prompt)
	}

	// 2. While Turn 1 is running, queue two follow-up prompts (no cancellation).
	tab.ComposerInput = "second task"
	app.Sync()
	tester.Frame()
	if err := tester.Click("排队"); err != nil {
		t.Fatalf("queue second task: %v", err)
	}
	tab.ComposerInput = "third task"
	app.Sync()
	tester.Frame()
	if err := tester.Click("排队"); err != nil {
		t.Fatalf("queue third task: %v", err)
	}
	tester.Frame()
	if len(th.Queue) != 2 {
		t.Fatalf("expected 2 queued messages, got %d", len(th.Queue))
	}
	if !tester.HasText("待发送队列 (2)") || !tester.HasText("second task") || !tester.HasText("third task") {
		t.Fatalf("expected queue strip with both queued prompts visible")
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		tab.ComposerInput = "顺便把单测覆盖率也补一下"
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-queue-steer-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "cove-queue-steer-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		tab.ComposerInput = ""
		tester.Frame()
		tester.Advance(260 * time.Millisecond)
	}

	// 3. Drag-and-drop "third task" onto "second task" to reorder the queue.
	src, ok := tester.Find("third task")
	if !ok {
		t.Fatal("expected to locate 'third task' row bounds for drag reorder")
	}
	dst, ok := tester.Find("second task")
	if !ok {
		t.Fatal("expected to locate 'second task' row bounds for drag reorder")
	}
	sx, sy := src.X+src.W/2, src.Y+src.H/2
	dx, dy := dst.X+dst.W/2, dst.Y+dst.H/2
	tester.Press(ui.Point{X: sx, Y: sy}, 0)
	tester.MoveTo(ui.Point{X: sx, Y: sy - 8})
	tester.MoveTo(ui.Point{X: dx, Y: dy})
	tester.Release(ui.Point{X: dx, Y: dy})
	tester.Frame()
	if th.Queue[0].Text != "third task" || th.Queue[1].Text != "second task" {
		t.Fatalf("expected drag-reordered queue [third task, second task], got %+v", th.Queue)
	}

	// 4. Edit index 1 ("second task") back into composer, then re-queue it.
	app.editQueuedMessage(tab, th, 1)
	if tab.ComposerInput != "second task" || len(th.Queue) != 1 {
		t.Fatalf("expected editQueuedMessage to restore draft into composer, draft=%q queue=%d", tab.ComposerInput, len(th.Queue))
	}
	tester.Frame()
	if err := tester.Click("排队"); err != nil {
		t.Fatalf("re-queue second task: %v", err)
	}
	if len(th.Queue) != 2 {
		t.Fatalf("expected 2 queued items after re-queue, got %d", len(th.Queue))
	}

	// 5. Complete Turn 1 -> auto-drains "third task" -> complete -> auto-drains "second task".
	close(turn1.release)
	turn2 := waitTurnStart(t, tester, runner.started)
	if turn2.prompt != "third task" {
		t.Fatalf("expected auto-drained turn2 'third task', got %q", turn2.prompt)
	}
	close(turn2.release)
	turn3 := waitTurnStart(t, tester, runner.started)
	if turn3.prompt != "second task" {
		t.Fatalf("expected auto-drained turn3 'second task', got %q", turn3.prompt)
	}
	close(turn3.release)

	frameUntil(t, tester, "queue to drain", func() bool {
		return th.Status == StatusReady && len(th.Queue) == 0 && th.RunHandle == nil
	})
	if th.Status != StatusReady || len(th.Queue) != 0 {
		t.Fatalf("expected thread idle with empty queue after drain, status=%v queue=%d", th.Status, len(th.Queue))
	}
}

func TestMessageSteerInterruptsTurnAndStopPreservesQueue(t *testing.T) {
	app, tester := newHeadlessApp(true, "zh-Hans")
	runner := &mockQueueRunner{started: make(chan *controllableTurn, 8)}
	app.Runner = runner
	setTestThreads(app, &Thread{
		ID: "th-queue-steer", Workspace: WorkspaceQuick, Provider: ProviderClaude,
		ModelLabel: "Claude", Mode: agent.ModeAsk, Status: StatusReady,
	})
	app.ActiveThreadID = "th-queue-steer"
	app.resetChatPanes()
	app.Sync()
	tester.Frame()
	th := app.activeThread()
	tab := app.activeTab()

	// 1. Start Turn 1.
	tab.ComposerInput = "slow refactor"
	app.Sync()
	tester.Frame()
	if err := tester.Click("发送"); err != nil {
		t.Fatalf("send slow refactor: %v", err)
	}
	turn1 := waitTurnStart(t, tester, runner.started)

	// 2. Steer directly from composer -> cancels Turn 1 and immediately starts Turn 2.
	tab.ComposerInput = "urgent hotfix"
	app.Sync()
	tester.Frame()
	if err := tester.Click("插队"); err != nil {
		t.Fatalf("steer urgent hotfix: %v", err)
	}
	select {
	case <-turn1.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected turn1 to be cancelled by steer")
	}
	turn2 := waitTurnStart(t, tester, runner.started)
	if turn2.prompt != "urgent hotfix" {
		t.Fatalf("expected steered turn2 'urgent hotfix', got %q", turn2.prompt)
	}
	// Wait for turn1's stale EventDone to flush and confirm turn2 stays active.
	<-turn1.done
	tester.Frame()
	stillRunning := th.Status == StatusRunning && th.RunHandle == nil && th.runningMessage != nil && th.runningMessage.ThinkingLive
	if !stillRunning {
		t.Fatalf("stale EventDone from cancelled turn1 must not clobber active steered turn2 (status=%v handle=%v running=%v)", th.Status, th.RunHandle, th.runningMessage)
	}

	// 3. Queue another prompt, then click Stop -> Turn 2 stops and queued item stays waiting (no auto-drain on explicit Stop).
	tab.ComposerInput = "later cleanup"
	app.Sync()
	tester.Frame()
	if err := tester.Click("排队"); err != nil {
		t.Fatalf("queue later cleanup: %v", err)
	}
	tester.Frame()
	if err := tester.Click("停止"); err != nil {
		t.Fatalf("click stop while queue non-empty: %v", err)
	}
	<-turn2.done
	tester.Frame()
	if th.Status != StatusReady || len(th.Queue) != 1 || th.Queue[0].Text != "later cleanup" {
		t.Fatalf("expected Stop to preserve queued prompt without auto-starting it, status=%v queue=%+v", th.Status, th.Queue)
	}

	// 4. Clicking "立即发送" on the remaining queued prompt dispatches it cleanly.
	tester.Frame()
	if err := tester.Click("立即发送"); err != nil {
		t.Fatalf("click send now on queued prompt: %v", err)
	}
	turn3 := waitTurnStart(t, tester, runner.started)
	if turn3.prompt != "later cleanup" {
		t.Fatalf("expected turn3 'later cleanup', got %q", turn3.prompt)
	}
	close(turn3.release)
	<-turn3.done
	tester.Frame()
}

type zcodeTestRunnerFunc func(context.Context, agent.RunRequest, func(agent.Event)) (*agent.RunHandle, error)

func (f zcodeTestRunnerFunc) Start(ctx context.Context, req agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
	return f(ctx, req, onEvent)
}

func TestZCodeLiveUserInputAndSteerUI(t *testing.T) {
	mockCLIPath(t, ProviderZCode)
	app, tester := newHeadlessApp(false, "en")
	app.RefreshCLIStatus()

	th := app.activeThread()
	th.Provider = ProviderZCode
	th.WorktreePath = t.TempDir()
	th.Messages = nil
	promoteTestThread(app, th)

	var (
		cancelled  bool
		gotQID     string
		gotAnswer  string
		gotSteer   string
		emitEvent  func(agent.Event)
		startedCh  = make(chan struct{})
		turnDoneCh = make(chan struct{})
	)
	app.Runner = zcodeTestRunnerFunc(func(_ context.Context, _ agent.RunRequest, onEvent func(agent.Event)) (*agent.RunHandle, error) {
		emitEvent = onEvent
		h := agent.NewInteractiveRunHandle(func() {
			cancelled = true
		}, turnDoneCh, nil).WithUserInputResolver(func(qid, ans string) bool {
			gotQID = qid
			gotAnswer = ans
			return true
		}).WithSteer(func(prompt string, _ []string) bool {
			gotSteer = prompt
			return true
		})
		close(startedCh)
		return h, nil
	})

	pane := app.focusedPane()
	tab := pane.Tabs[pane.ActiveTab]
	app.dispatchPromptToThread(tab, th, "Design the API", nil, nil)

	waitUntil(t, "mock runner Start to be invoked", func() bool {
		select {
		case <-startedCh:
			return true
		default:
			return false
		}
	})

	// 1. Live reverse RPC question card resolves directly on RunHandle without queueing.
	emitEvent(agent.Event{
		Kind:       agent.EventQuestions,
		QuestionID: "zcode-q-1",
		Questions: []agent.QuestionItem{
			{
				Prompt: "Pick transport",
				Options: []agent.QuestionOption{
					{Number: 1, Label: "NDJSON stdio"},
					{Number: 2, Label: "WebSocket"},
				},
			},
		},
	})
	app.Sync()
	tester.Frame()

	liveMsg := th.runningMessage
	if liveMsg == nil || liveMsg.Questions == nil || liveMsg.Questions.QuestionID != "zcode-q-1" {
		t.Fatalf("expected live QuestionCard with QuestionID zcode-q-1, got %+v", liveMsg)
	}
	if th.Status != StatusWaiting {
		t.Fatalf("expected StatusWaiting on interactive question, got %v", th.Status)
	}
	// Verify the live QuestionCard is actually clickable in the rendered UI while
	// ThinkingLive is still true (guards against interactive-mode deadlock).
	if err := tester.Click("NDJSON stdio"); err != nil {
		t.Fatalf("click live QuestionCard option: %v", err)
	}
	if err := tester.Click("Submit answers"); err != nil {
		t.Fatalf("click live QuestionCard submit button: %v", err)
	}
	if gotQID != "zcode-q-1" || !strings.Contains(gotAnswer, "NDJSON stdio") {
		t.Fatalf("expected ResolveUserInput(zcode-q-1, NDJSON stdio), got qid=%q ans=%q", gotQID, gotAnswer)
	}
	if len(th.Queue) != 0 || cancelled {
		t.Fatalf("expected live input resolution without queueing or cancelling (queue=%d cancelled=%v)", len(th.Queue), cancelled)
	}
	if th.Status != StatusRunning {
		t.Fatalf("expected StatusRunning after answering live question, got %v", th.Status)
	}

	// 2. Mid-flight steering invokes RunHandle.Steer without cancelling the live process
	//    and routes subsequent streamed text into the new post-steer assistant message.
	emitEvent(agent.Event{Kind: agent.EventText, Text: "Initial draft"})
	tester.Frame()
	tab.ComposerInput = "Switch to Go tests"
	app.steerMessageInTab(pane, tab)

	if cancelled {
		t.Fatal("expected native in-flight steer to avoid cancelling active process")
	}
	if gotSteer != "Switch to Go tests" {
		t.Fatalf("expected Steer prompt 'Switch to Go tests', got %q", gotSteer)
	}
	emitEvent(agent.Event{Kind: agent.EventText, Text: "Updated with Go tests"})
	emitEvent(agent.Event{Kind: agent.EventDone})
	close(turnDoneCh)
	threadID := th.ID
	frameUntil(t, tester, "steered reply committed in chronological transcript", func() bool {
		cur := app.threadByID(threadID)
		return cur != nil && len(cur.Messages) == 4 &&
			cur.Messages[1].Text == "Initial draft" &&
			cur.Messages[2].Text == "Switch to Go tests" &&
			cur.Messages[3].Text == "Updated with Go tests"
	})
	th = app.threadByID(threadID)
	if len(th.Messages) != 4 {
		t.Fatalf("expected 4 chronological messages [user1, assistant1, userSteer, assistant2], got %d", len(th.Messages))
	}
	if th.Messages[1].Text != "Initial draft" || th.Messages[2].Text != "Switch to Go tests" || th.Messages[3].Text != "Updated with Go tests" {
		t.Fatalf("unexpected chronological messages: %q | %q | %q", th.Messages[1].Text, th.Messages[2].Text, th.Messages[3].Text)
	}
}

func TestThreadUnreadMenuAndBackgroundCompletion(t *testing.T) {
	for _, theme := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(theme.name, func(t *testing.T) {
			app, tester := newHeadlessApp(theme.dark, "en")
			defer app.Close()
			const tabLabel = "Tab Add rate limiting to the public API"

			if err := tester.RightClick(tabLabel); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("Mark as unread"); err != nil {
				t.Fatal(err)
			}
			thread := app.activeThread()
			if !thread.Unread {
				t.Fatal("manual unread should remain set while the tab stays open")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "cove-unread-"+theme.name+".png"), tester.Image())
			}
			if err := tester.Click(tabLabel); err != nil {
				t.Fatal(err)
			}
			if thread.Unread {
				t.Fatal("opening the tab should clear unread")
			}

			result := &Message{ID: "synthetic-result"}
			thread.Messages = []*Message{result}
			thread.Status = StatusRunning
			if err := tester.RightClick(tabLabel); err != nil {
				t.Fatal(err)
			}
			tester.SetWindowActive(false)
			app.applyStreamFixtureEventForTest(thread, result, agent.Event{Kind: agent.EventDone}, nil, false)
			tester.Frame()
			if _, ok := tester.Find(app.t("menu.markRead")); !ok {
				t.Fatal("open menu did not reflect the newly unread response")
			}
			if !thread.Unread || thread.Status != StatusReady {
				t.Fatalf("background completion = unread %v, status %v", thread.Unread, thread.Status)
			}
		})
	}
}

func TestThreadUnreadLifecycleAndSidebarUX(t *testing.T) {
	for _, theme := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(theme.name, func(t *testing.T) {
			app, tester := newHeadlessApp(theme.dark, "en")
			defer app.Close()

			th1 := app.threadByID("th-1")
			th2 := app.threadByID("th-2")
			if th1 == nil || th2 == nil {
				t.Fatal("expected seeded th-1 and th-2")
			}

			// 1. Auto-unread clears when window returns to foreground; manual unread stays.
			res1 := &Message{ID: "syn-1"}
			th1.Messages = []*Message{res1}
			th1.Status = StatusRunning
			tester.SetWindowActive(false)
			app.applyStreamFixtureEventForTest(th1, res1, agent.Event{Kind: agent.EventDone}, nil, false)
			if !th1.Unread {
				t.Fatal("background completion should set unread")
			}
			tester.SetWindowActive(true)
			tester.Frame()
			if th1.Unread {
				t.Fatal("returning window to foreground should clear auto-unread on visible tab")
			}

			// Manual unread survives a background/foreground round-trip.
			const tab1Label = "Tab Add rate limiting to the public API"
			const tab2Label = "Tab Fix concurrent JWT refresh race condition"
			if err := tester.RightClick(tab1Label); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("Mark as unread"); err != nil {
				t.Fatal(err)
			}
			if !th1.Unread {
				t.Fatal("manual unread should be set")
			}
			tester.SetWindowActive(false)
			tester.Frame()
			tester.SetWindowActive(true)
			tester.Frame()
			if !th1.Unread {
				t.Fatal("manual unread should survive window focus round-trip")
			}

			// Sending a message clears even manual unread.
			app.Panes[0].currentTab().ComposerInput = "Follow-up synthetic message"
			app.sendMessageInTab(app.Panes[0], app.Panes[0].currentTab())
			tester.Frame()
			if th1.Unread {
				t.Fatal("sending a message should clear unread")
			}

			// 2. Cancelled turn must not mark unread, while approval and question do.
			tester.SetWindowActive(false)
			resCancel := &Message{ID: "syn-cancel"}
			th1.Messages = append(th1.Messages, resCancel)
			th1.Status = StatusRunning
			app.applyStreamFixtureEventForTest(th1, resCancel, agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled}, nil, false)
			if th1.Unread {
				t.Fatal("cancelled turn should not mark thread unread")
			}

			resWait := &Message{ID: "syn-wait"}
			th1.Messages = append(th1.Messages, resWait)
			th1.Status = StatusRunning
			app.applyStreamFixtureEventForTest(th1, resWait, agent.Event{Kind: agent.EventApproval, ApprovalID: "ap-syn", ApprovalHeadline: "Run synthetic tool"}, nil, false)
			if !th1.Unread {
				t.Fatal("background approval should mark thread unread")
			}
			tester.SetWindowActive(true)
			tester.Frame()
			if th1.Unread {
				t.Fatal("returning to foreground should clear approval auto-unread")
			}

			// 3. Settings overlay completion clears when closing Settings.
			app.OpenSettings()
			tester.Frame()
			resSettings := &Message{ID: "syn-settings"}
			th1.Messages = append(th1.Messages, resSettings)
			th1.Status = StatusRunning
			app.applyStreamFixtureEventForTest(th1, resSettings, agent.Event{Kind: agent.EventDone}, nil, false)
			if !th1.Unread {
				t.Fatal("completion while Settings is open should mark thread unread")
			}
			app.closeSettings()
			tester.Frame()
			if th1.Unread {
				t.Fatal("closing Settings should clear auto-unread on visible tab")
			}

			// 4. Right-clicking an inactive tab keeps the active tab intact and marks the inactive tab unread.
			if app.Panes[0].ActiveTab != 0 {
				t.Fatalf("expected ActiveTab 0, got %d", app.Panes[0].ActiveTab)
			}
			if err := tester.RightClick(tab2Label); err != nil {
				t.Fatal(err)
			}
			if app.Panes[0].ActiveTab != 0 {
				t.Fatalf("right-clicking inactive tab switched ActiveTab to %d", app.Panes[0].ActiveTab)
			}
			if err := tester.Click("Mark as unread"); err != nil {
				t.Fatal(err)
			}
			if !th2.Unread || app.Panes[0].ActiveTab != 0 {
				t.Fatalf("after marking inactive tab unread: th2.Unread=%v ActiveTab=%d", th2.Unread, app.Panes[0].ActiveTab)
			}

			// 5. Sidebar session right-click marks read/unread without switching tabs.
			if err := tester.RightClick("Fix concurrent JWT refresh race condition · Unread"); err != nil {
				t.Fatalf("right-click sidebar unread session: %v", err)
			}
			if err := tester.Click("Mark as read"); err != nil {
				t.Fatalf("click Mark as read in sidebar menu: %v", err)
			}
			if th2.Unread || app.ActiveThreadID != "th-1" {
				t.Fatalf("sidebar Mark as read: th2.Unread=%v ActiveThreadID=%q", th2.Unread, app.ActiveThreadID)
			}
			if err := tester.RightClick("Fix concurrent JWT refresh race condition"); err != nil {
				t.Fatalf("right-click sidebar read session: %v", err)
			}
			if err := tester.Click("Mark as unread"); err != nil {
				t.Fatalf("click Mark as unread in sidebar menu: %v", err)
			}
			if !th2.Unread || app.ActiveThreadID != "th-1" {
				t.Fatalf("sidebar Mark as unread: th2.Unread=%v ActiveThreadID=%q", th2.Unread, app.ActiveThreadID)
			}

			// 6. Collapsed repo header propagates unread state.
			app.setRepoCollapsed(th2.RepoID, true)
			app.markSidebar()
			tester.Frame()
			if _, ok := tester.Find("acme/api-server · Unread"); !ok {
				t.Fatal("collapsed repo header should expose unread state")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
				tester.Advance(260 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "cove-unread-ux-"+theme.name+".png"), tester.Image())
			}
			app.setRepoCollapsed(th2.RepoID, false)
			app.markSidebar()
			tester.Frame()

			// 7. Clicking a collapsed worktree with multiple sessions jumps to the unread one.
			th2Sib := &Thread{
				ID:           "th-2-sib",
				RepoID:       th2.RepoID,
				Title:        "Sibling unread check",
				Branch:       th2.Branch,
				BaseBranch:   th2.BaseBranch,
				WorktreePath: th2.WorktreePath,
				Provider:     ProviderCodex,
				Status:       StatusReady,
				Unread:       true,
			}
			th2.Unread = false
			appendTestDemoThreads(app, th2Sib)
			wtKey := normalizeWorktreeKey(th2.RepoID, th2.WorktreePath, th2.Branch)
			app.setWorktreeCollapsed(wtKey, true)
			app.markSidebar()
			tester.Frame()
			if err := tester.Click(th2.shortBranch() + " · Unread"); err != nil {
				t.Fatalf("click collapsed unread worktree: %v", err)
			}
			if app.ActiveThreadID != th2Sib.ID || th2Sib.Unread {
				t.Fatalf("clicking collapsed worktree selected %q (unread=%v), want %q (unread=false)", app.ActiveThreadID, th2Sib.Unread, th2Sib.ID)
			}

			// 8. Closing active tab reveals unread tab and clears its unread.
			app.setThreadUnread(th1, true)
			app.selectThread(th2.ID)
			tester.Frame()
			// Close tab for th2Sib if open, then close th2 to reveal th1.
			p := app.Panes[0]
			for i := len(p.Tabs) - 1; i >= 0; i-- {
				if p.Tabs[i].ThreadID == th2Sib.ID {
					app.closeTab(p, i)
				}
			}
			app.selectThread(th2.ID)
			app.setThreadUnread(th1, true)
			tester.Frame()
			app.closeTab(p, p.ActiveTab)
			tester.Frame()
			if app.ActiveThreadID != th1.ID || th1.Unread {
				t.Fatalf("closing active tab landed on %q (unread=%v), want %q (unread=false)", app.ActiveThreadID, th1.Unread, th1.ID)
			}
		})
	}
}
