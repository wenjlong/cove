package coveui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
)

// scriptedJournal is a synthetic background-run service used to exercise the
// Engine journal adapter exactly like a real detached desktop run.
type scriptedJournal struct {
	mu      sync.Mutex
	starts  []remote.DesktopRunRequest
	startID []string
	actions []remote.DesktopAction
	acks    []string
	closes  []string
	watches int

	startFn  func(context.Context, string, remote.DesktopRunRequest) error
	watchFn  func(context.Context, string, func(remote.DesktopEvent)) error
	actionFn func(context.Context, string, remote.DesktopAction) error
}

func (s *scriptedJournal) Start(ctx context.Context, id string, req remote.DesktopRunRequest) error {
	s.mu.Lock()
	s.starts = append(s.starts, req)
	s.startID = append(s.startID, id)
	s.mu.Unlock()
	if s.startFn != nil {
		return s.startFn(ctx, id, req)
	}
	return nil
}

func (s *scriptedJournal) Watch(ctx context.Context, id string, emit func(remote.DesktopEvent)) error {
	s.mu.Lock()
	s.watches++
	s.mu.Unlock()
	if s.watchFn != nil {
		return s.watchFn(ctx, id, emit)
	}
	emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "journal reply"}})
	emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
	return nil
}

func (s *scriptedJournal) Action(ctx context.Context, id string, action remote.DesktopAction) error {
	s.mu.Lock()
	s.actions = append(s.actions, action)
	s.mu.Unlock()
	if s.actionFn != nil {
		return s.actionFn(ctx, id, action)
	}
	return nil
}

func (s *scriptedJournal) Acknowledge(id string) {
	s.mu.Lock()
	s.acks = append(s.acks, id)
	s.mu.Unlock()
}

func (s *scriptedJournal) CloseThread(id string) {
	s.mu.Lock()
	s.closes = append(s.closes, id)
	s.mu.Unlock()
}

func (s *scriptedJournal) snapshot() (starts []remote.DesktopRunRequest, startIDs []string, actions []remote.DesktopAction, acks []string, closes []string, watches int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]remote.DesktopRunRequest(nil), s.starts...),
		append([]string(nil), s.startID...),
		append([]remote.DesktopAction(nil), s.actions...),
		append([]string(nil), s.acks...),
		append([]string(nil), s.closes...),
		s.watches
}

func newJournalFlowApp(t *testing.T, dark bool, client backgroundClient) (*App, *ui.Tester, string) {
	t.Helper()
	app, tester := newHeadlessApp(dark, "en")
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.BackgroundRuns = true
	app.EnableBackgroundRuns(client)
	return app, tester, app.PrefsPath
}

func TestBackgroundJournalSteerUsesEngineLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			steerActions := make(chan remote.DesktopAction, 4)
			finish := make(chan struct{})
			client := &scriptedJournal{
				watchFn: func(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "first"}})
					select {
					case action := <-steerActions:
						emit(remote.DesktopEvent{Steered: &remote.DesktopSteer{ID: action.Steer.ID, Text: action.Steer.Text}})
					case <-ctx.Done():
						return ctx.Err()
					}
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "after steer"}})
					select {
					case <-finish:
						emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
				actionFn: func(_ context.Context, _ string, action remote.DesktopAction) error {
					if action.Steer != nil {
						steerActions <- action
					}
					return nil
				},
			}
			app, tester, prefsPath := newJournalFlowApp(t, tc.dark, client)
			defer app.Close()
			th, tab := prepareEngineTurnTestThread(app)
			tester.Frame()

			tab.ComposerInput = "initial prompt"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			frameUntil(t, tester, "journal initial reply", func() bool {
				return th.Status == StatusRunning && len(th.Messages) == 2 && th.Messages[1].Text == "first"
			})

			tab.ComposerInput = "steer follow-up"
			app.Sync()
			tester.Frame()
			if err := tester.Click(app.t("chat.steer")); err != nil {
				t.Fatalf("click steer: %v", err)
			}
			frameUntil(t, tester, "journal steered turn", func() bool {
				if len(th.Messages) != 4 || th.Messages[2].Text != "steer follow-up" || th.Messages[3].Text != "after steer" {
					return false
				}
				starts, _, actions, _, _, _ := client.snapshot()
				return len(starts) == 1 && len(actions) == 1 && actions[0].Steer != nil
			})
			if th.RunHandle != nil {
				t.Fatal("steered background journal turn owned a local RunHandle")
			}
			starts, _, actions, _, _, _ := client.snapshot()
			if actions[0].Prompt != "steer follow-up" || actions[0].Steer.ID == "" || actions[0].Steer.Text != "steer follow-up" {
				t.Fatalf("journal steer action = %+v", actions[0])
			}
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) != 4 ||
				canonical.Messages[2].Role != "user" || canonical.Messages[2].Text != "steer follow-up" ||
				canonical.Messages[3].Role != "assistant" || canonical.Messages[3].Text != "after steer" {
				t.Fatalf("canonical steered thread = %+v, %v", canonical, err)
			}
			if len(starts) != 1 {
				t.Fatalf("steer started a second background run: %d", len(starts))
			}

			close(finish)
			frameUntil(t, tester, "steered journal turn finished", func() bool {
				_, _, _, acks, _, _ := client.snapshot()
				return th.Status == StatusReady && len(acks) == 1
			})
			saved, err := config.LoadThreadMessages(prefsPath, th.ID)
			if err != nil || len(saved) != 4 || saved[2].Text != "steer follow-up" || saved[3].Text != "after steer" {
				t.Fatalf("persisted steered messages = %+v, %v", saved, err)
			}
			if len(saved) > 1 && saved[len(saved)-1].BackgroundRun != nil {
				t.Fatalf("finished journal run remained pending: %+v", saved[len(saved)-1])
			}
		})
	}
}

func TestBackgroundJournalStructuredQuestionUsesEngineLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			answers := make(chan remote.DesktopAction, 4)
			finish := make(chan struct{})
			client := &scriptedJournal{
				watchFn: func(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "Pick one."}})
					emit(remote.DesktopEvent{
						Agent: &core.JournalAgentEvent{
							Kind:       core.JournalEventQuestions,
							QuestionID: "journal-question",
							Questions: []agent.QuestionItem{{
								Prompt: "Which shape?", Required: true,
								Options: []agent.QuestionOption{{Number: 1, Label: "Circle"}, {Number: 2, Label: "Square"}},
							}},
						},
						StructuredQuestion: true,
					})
					select {
					case action := <-answers:
						if action.QuestionID != "journal-question" || len(action.Answers) != 1 || len(action.Answers[0].Selected) != 1 || action.Answers[0].Selected[0] != 1 {
							return errors.New("unexpected journal question action")
						}
					case <-ctx.Done():
						return ctx.Err()
					}
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: " follow-up"}})
					select {
					case <-finish:
						emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
				actionFn: func(_ context.Context, _ string, action remote.DesktopAction) error {
					if action.QuestionID != "" {
						answers <- action
					}
					return nil
				},
			}
			app, tester, _ := newJournalFlowApp(t, tc.dark, client)
			defer app.Close()
			th, tab := prepareEngineTurnTestThread(app)
			th.Provider = ProviderCodex
			tester.Frame()

			tab.ComposerInput = "ask me"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			frameUntil(t, tester, "journal question card", func() bool {
				if th.Status != StatusWaiting || len(th.Messages) != 2 {
					return false
				}
				last := th.Messages[1]
				return (last.Questions != nil && last.Questions.engineQuestionID != "" ||
					len(last.LiveQuestions) == 1 && last.LiveQuestions[0].engineQuestionID != "") &&
					tester.HasText("Which shape?")
			})
			if !threadMatchesSidebarFilter(th, 1, "") {
				t.Fatal("waiting journal question missing from Waiting sidebar filter")
			}
			if err := tester.Click("2. Square"); err != nil {
				t.Fatalf("select question option: %v", err)
			}
			tester.Frame()
			if err := tester.Click(app.t("chat.questionSubmit")); err != nil {
				t.Fatalf("submit question: %v", err)
			}
			frameUntil(t, tester, "journal question answered", func() bool {
				canonical, err := app.workspaceReader().ThreadByID(th.ID)
				if err != nil || canonical.Status != "running" {
					return false
				}
				_, _, actions, _, _, _ := client.snapshot()
				if len(actions) != 1 {
					return false
				}
				for _, msg := range canonical.Messages {
					if strings.Contains(msg.Text, "follow-up") {
						return true
					}
				}
				return false
			})
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) != 2 {
				t.Fatalf("canonical journal question thread = %+v, %v", canonical, err)
			}
			history := canonical.Messages[1].QuestionHistory
			if len(history) != 1 || !history[0].Submitted || history[0].Skipped || len(history[0].Answers) != 1 || len(history[0].Answers[0].Selected) != 1 || history[0].Answers[0].Selected[0] != 1 {
				t.Fatalf("canonical question history = %+v", history)
			}
			_, _, actions, _, _, _ := client.snapshot()
			if len(actions) != 1 || actions[0].QuestionID != "journal-question" {
				t.Fatalf("journal question actions = %+v", actions)
			}
			close(finish)
			frameUntil(t, tester, "journal question turn finished", func() bool {
				_, _, _, acks, _, _ := client.snapshot()
				return th.Status == StatusReady && len(acks) == 1
			})
		})
	}
}

func TestBackgroundJournalAsyncQuestionFollowsEngineQueue(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			finish := make(chan struct{})
			watchCalls := 0
			ev := mockAsyncQuestion()
			client := &scriptedJournal{
				watchFn: func(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
					watchCalls++
					if watchCalls == 1 {
						emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "Preview ready.\n\n" + ev.Text}})
						emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{
							Kind: core.JournalEventQuestions, AsyncQuestionID: ev.AsyncQuestionID, Text: ev.Text,
							Questions: ev.Questions,
						}})
						select {
						case <-finish:
							emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
							return nil
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "follow-up done"}})
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
					return nil
				},
			}
			app, tester, _ := newJournalFlowApp(t, tc.dark, client)
			defer app.Close()
			th, tab := prepareEngineTurnTestThread(app)
			th.Provider = ProviderCodex
			tester.Frame()
			tab.ComposerInput = "ask"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			frameUntil(t, tester, "journal async question card", func() bool {
				if len(th.Messages) < 2 || th.Status != StatusRunning {
					return false
				}
				msg := th.Messages[1]
				return len(msg.LiveQuestions) == 1 && msg.LiveQuestions[0].engineQuestionID != "" &&
					tester.HasText(app.t("chat.questionSubmit"))
			})
			if err := tester.Click("2. Square"); err != nil {
				t.Fatal(err)
			}
			tester.Frame()
			if err := tester.Click(app.t("chat.questionSubmit")); err != nil {
				t.Fatal(err)
			}
			const want = "> Which shape?\n\nSquare"
			frameUntil(t, tester, "journal async answer queued through Engine", func() bool {
				if len(th.Queue) != 1 || th.Queue[0].Text != want || th.Status != StatusRunning {
					return false
				}
				msg := th.Messages[len(th.Messages)-1]
				return len(msg.LiveQuestions) == 1 && msg.LiveQuestions[0].Submitted
			})
			close(finish)
			frameUntil(t, tester, "journal async follow-up started", func() bool {
				starts, _, _, _, _, watches := client.snapshot()
				return watches >= 2 && len(starts) == 2 && len(th.Messages) >= 4
			})
			frameUntil(t, tester, "journal async follow-up finished", func() bool {
				current, err := app.workspaceReader().ThreadByID(th.ID)
				return err == nil && th.Status == StatusReady && current.Status == "ready" &&
					len(current.Messages) >= 2 && current.Messages[len(current.Messages)-1].Text == "follow-up done" &&
					current.Messages[len(current.Messages)-2].Text == want
			})
		})
	}
}

func TestBackgroundJournalCancellationUsesEngineCancel(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			client := &scriptedJournal{
				watchFn: func(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "working"}})
					close(started)
					<-ctx.Done()
					return ctx.Err()
				},
			}
			app, tester, prefsPath := newJournalFlowApp(t, tc.dark, client)
			defer app.Close()
			th, tab := prepareEngineTurnTestThread(app)
			tester.Frame()

			tab.ComposerInput = "long task"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			frameUntil(t, tester, "journal watch started", func() bool {
				select {
				case <-started:
					return true
				default:
					return false
				}
			})
			frameUntil(t, tester, "journal turn running", func() bool {
				return th.Status == StatusRunning && len(th.Messages) == 2 && th.Messages[1].Text == "working"
			})
			if err := tester.Click(app.t("chat.stop")); err != nil {
				t.Fatalf("click stop: %v", err)
			}
			frameUntil(t, tester, "journal cancel action", func() bool {
				_, _, actions, _, _, _ := client.snapshot()
				return len(actions) == 1 && actions[0].Cancel
			})
			frameUntil(t, tester, "journal turn cancelled", func() bool {
				return th.Status == StatusReady && th.RunHandle == nil
			})
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || canonical.Status != "ready" || len(canonical.Messages) != 2 || canonical.Messages[1].IsStreaming {
				t.Fatalf("canonical cancelled thread = %+v, %v", canonical, err)
			}
			saved, err := config.LoadThreadMessages(prefsPath, th.ID)
			if err != nil || len(saved) != 2 || saved[1].BackgroundRun != nil {
				t.Fatalf("persisted cancelled messages = %+v, %v", saved, err)
			}
		})
	}
}

func TestBackgroundJournalRecoveryAndResubmission(t *testing.T) {
	for _, tc := range []struct {
		name      string
		missing   bool
		wantStart int
	}{{"resume existing run", false, 0}, {"resubmit missing run", true, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			prefsPath := filepath.Join(t.TempDir(), "preferences.json")
			first := &scriptedJournal{
				watchFn: func(ctx context.Context, _ string, emit func(remote.DesktopEvent)) error {
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "first"}})
					emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventApproval, ApprovalID: "recover-approval", ApprovalHeadline: "Run recovery check"}})
					<-ctx.Done()
					return ctx.Err()
				},
			}
			app := NewApp()
			app.DisableLiveTerminal()
			app.PrefsPath = prefsPath
			app.BackgroundRuns = true
			app.EnableBackgroundRuns(first)
			tester := ui.NewTester(app.View, 1320, 840)
			tester.SetLocale("en")
			th, tab := prepareEngineTurnTestThread(app)
			app.Sync()
			tester.Frame()
			tab.ComposerInput = "survive restart"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			frameUntil(t, tester, "first journal run pending approval", func() bool {
				_, _, _, _, _, watches := first.snapshot()
				return watches >= 1 && th.Status == StatusWaiting && len(th.Messages) == 2 && len(th.Messages[1].Approvals) == 1
			})
			threadID := th.ID
			app.Close()
			saved, err := config.LoadThreadMessages(prefsPath, threadID)
			if err != nil || len(saved) != 2 || saved[1].BackgroundRun == nil {
				t.Fatalf("pending background run was lost on close: %+v, %v", saved, err)
			}
			savedRun := *saved[1].BackgroundRun
			_, _, firstActions, firstAcks, _, _ := first.snapshot()
			if len(firstActions) != 0 || len(firstAcks) != 0 {
				t.Fatalf("closing desktop cancelled/acknowledged journal run: actions=%+v acks=%v", firstActions, firstAcks)
			}

			prefs, err := config.Load(prefsPath)
			if err != nil {
				t.Fatal(err)
			}
			disabled := false
			prefs.BackgroundRuns = &disabled
			approvalAction := make(chan remote.DesktopAction, 1)
			second := &scriptedJournal{}
			second.actionFn = func(_ context.Context, _ string, action remote.DesktopAction) error {
				if action.ApprovalID == "recover-approval" {
					select {
					case approvalAction <- action:
					default:
					}
				}
				return nil
			}
			watchCalls := 0
			second.watchFn = func(ctx context.Context, id string, emit func(remote.DesktopEvent)) error {
				watchCalls++
				if tc.missing && watchCalls == 1 {
					return remote.ErrDesktopRunMissing
				}
				emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: "first"}})
				emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventApproval, ApprovalID: "recover-approval", ApprovalHeadline: "Run recovery check"}})
				select {
				case action := <-approvalAction:
					emit(remote.DesktopEvent{ApprovalID: "recover-approval", Decision: action.Decision})
				case <-ctx.Done():
					return ctx.Err()
				}
				emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventText, Text: " second"}})
				emit(remote.DesktopEvent{Agent: &core.JournalAgentEvent{Kind: core.JournalEventDone}})
				return nil
			}

			reopened := NewApp()
			reopened.DisableLiveTerminal()
			defer reopened.Close()
			reopenedTester := ui.NewTester(reopened.View, 1320, 840)
			reopenedTester.SetLocale("en")
			reopened.ApplyPreferences(prefsPath, prefs)
			reopened.EnableBackgroundRuns(second)
			reopened.ResumeBackgroundRuns()
			reopened.Sync()
			reopenedTester.Frame()
			reopenedThread := reopened.threadByID(threadID)
			if reopenedThread == nil {
				t.Fatalf("restored thread %s missing", threadID)
			}
			frameUntil(t, reopenedTester, "resumed background run waiting for approval", func() bool {
				_, _, _, _, _, watches := second.snapshot()
				return watches >= 1 && reopenedThread.Status == StatusWaiting &&
					len(reopenedThread.Messages) >= 2 && len(reopenedThread.Messages[1].Approvals) == 1 &&
					reopenedTester.HasText("Run recovery check")
			})
			if err := reopenedTester.Click(reopened.t("chat.approveToolLabel")); err != nil {
				t.Fatalf("approve resumed turn: %v", err)
			}
			frameUntil(t, reopenedTester, "recovered journal turn finished", func() bool {
				_, _, _, acks, _, _ := second.snapshot()
				return reopenedThread.Status == StatusReady && len(acks) == 1 &&
					len(reopenedThread.Messages) >= 2 && reopenedThread.Messages[1].Text == "first second"
			})
			starts, startIDs, actions, acks, _, _ := second.snapshot()
			if len(starts) != tc.wantStart {
				t.Fatalf("resubmitted starts = %d, want %d", len(starts), tc.wantStart)
			}
			if tc.wantStart > 0 && (startIDs[0] != savedRun.ID || starts[0].Prompt != "survive restart" || starts[0].ThreadID != threadID) {
				t.Fatalf("resubmitted request = id %q req %+v, want id %q", startIDs[0], starts[0], savedRun.ID)
			}
			if len(actions) == 0 || actions[0].ApprovalID != "recover-approval" || actions[0].Decision != core.JournalApprovalAllowOnce {
				t.Fatalf("resumed approval action = %+v", actions)
			}
			if acks[0] != savedRun.ID {
				t.Fatalf("acknowledged id = %q, want %q", acks[0], savedRun.ID)
			}
			persisted, err := config.LoadThreadMessages(prefsPath, threadID)
			if err != nil || len(persisted) != 2 || persisted[1].Text != "first second" || persisted[1].BackgroundRun != nil ||
				len(persisted[1].Approvals) != 1 || persisted[1].Approvals[0].Decision != "approved" {
				t.Fatalf("persisted recovered messages = %+v, %v", persisted, err)
			}
			if starts != nil && len(startIDs) > 1 {
				t.Fatalf("unexpected repeated resubmissions: %v", startIDs)
			}
		})
	}
}

func TestBackgroundJournalSettingPersistsAndRoutesNewTurnsLocally(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.ThemeMode = 1
	prefs.Threads = []config.SavedThread{{
		ID: "th-1", Workspace: string(WorkspaceQuick), Provider: string(ProviderCodex),
		Messages: []config.SavedMessage{{ID: "msg-u-2", IsUser: true, Text: "synthetic prompt"}, {ID: "msg-a-3"}},
	}}
	client := &scriptedJournal{}
	newApp := func(p config.Preferences) *App {
		app := NewApp()
		app.DisableLiveTerminal()
		app.ApplyPreferences(path, p)
		app.EnableBackgroundRuns(client)
		return app
	}
	app := newApp(prefs)
	before := app.engineSnapshot().SessionCacheGeneration()
	app.OpenSettings()
	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	if !app.BackgroundRuns {
		t.Fatal("existing preferences should enable background runs")
	}
	if err := tester.Click("Run chat tasks in the background"); err != nil {
		t.Fatal(err)
	}
	after := app.engineSnapshot().SessionCacheGeneration()
	if before == "" || after == before {
		t.Fatalf("toggle did not rotate Engine session cache generation: %q -> %q", before, after)
	}
	persisted, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if app.BackgroundRuns || persisted.BackgroundRuns == nil || *persisted.BackgroundRuns {
		t.Fatal("the switch did not persist the disabled setting")
	}
	app.Close()

	reopened := newApp(persisted)
	defer reopened.Close()
	local := &captureRunner{}
	reopened.Runner = local
	thread := reopened.threadByID("th-1")
	if thread == nil {
		t.Fatal("restored thread missing")
	}
	reopened.dispatchQueuedMessage(reopened.activeTab(), thread, QueuedMessage{Text: "synthetic prompt"})
	waitUntil(t, "local Engine reply projection", func() bool {
		msgs := thread.Messages
		return len(msgs) >= 2 && msgs[len(msgs)-1].Text == "Synthetic reply for synthetic prompt"
	})
	if got := thread.Messages[len(thread.Messages)-1].Text; got != "Synthetic reply for synthetic prompt" {
		t.Fatalf("local reply = %q", got)
	}
	req, ok := local.lastRequest()
	if !ok {
		t.Fatal("local turn never reached Engine runner")
	}
	gen := reopened.engineSnapshot().SessionCacheGeneration()
	if got := req.SessionCacheGeneration; got == "" || got == after || !strings.HasPrefix(got, gen) {
		t.Fatalf("local turn session cache generation = %q, fresh prefix = %q, previous = %q", got, gen, after)
	}
	if starts, _, _, _, _, _ := client.snapshot(); len(starts) != 0 {
		t.Fatalf("background client received %d turns while disabled", len(starts))
	}
}

func TestLegacyUIBackgroundPathRemoved(t *testing.T) {
	forbidden := []*regexp.Regexp{
		regexp.MustCompile(`\bbackgroundRuntime\b`),
		regexp.MustCompile(`\bbackgroundRun\b`),
		regexp.MustCompile(`\battachBackgroundRun\b`),
		regexp.MustCompile(`\bwatchBackgroundRun\b`),
		regexp.MustCompile(`\bfinishBackgroundRun\b`),
		regexp.MustCompile(`\blaunchBackgroundRun\b`),
		regexp.MustCompile(`\blaunchBackgroundClientTurn\b`),
		regexp.MustCompile(`\bapplyBackgroundClientEvent\b`),
		regexp.MustCompile(`\bapplyBackgroundSteer\b`),
		regexp.MustCompile(`\bapplyBackgroundDecision\b`),
		regexp.MustCompile(`\bsteerBackgroundRun\b`),
		regexp.MustCompile(`\bsendBackgroundAction\b`),
		regexp.MustCompile(`\bpersistBackgroundThreadState\b`),
		regexp.MustCompile(`\bstopBackgroundBefore\b`),
		regexp.MustCompile(`\bcloseBackgroundThread\b`),
		regexp.MustCompile(`\bbackgroundReplies\b`),
		regexp.MustCompile(`\bbackgroundQuestion\b`),
		regexp.MustCompile(`\bbackgroundPending\b`),
		regexp.MustCompile(`\b(?:a|t|th|msg|thread)\.background\b`),
		regexp.MustCompile(`\bbackgroundRun\s*:`),
		regexp.MustCompile(`\bmessage\.backgroundRun\b`),
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("background.go"); !os.IsNotExist(err) {
		t.Fatalf("legacy background.go still exists: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source := string(data)
		for _, pattern := range forbidden {
			if loc := pattern.FindStringIndex(source); loc != nil {
				t.Fatalf("legacy UI background path %q remains in %s", pattern.String(), name)
			}
		}
	}
}
