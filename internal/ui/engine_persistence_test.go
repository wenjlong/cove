package coveui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"

	"github.com/egoist/mygo"
)

func TestDesktopAppSavePresentationThroughEngine(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.ThemeMode = 2
	app.LocaleOverride = "fr"
	app.FontSize = 16
	app.UIFont = "Georgia"
	app.MonoFont = "JetBrains Mono"
	app.WorkspaceName = "Desktop Single Writer"
	app.SidebarHidden = true
	app.PinnedSectionCollapsed = true
	app.ProjectsSectionCollapsed = true
	app.ChatsSectionCollapsed = true
	app.NotifyApproval = false
	app.NotifyComplete = false
	app.HookPort = "55001"
	app.BackgroundRuns = false
	app.MobileSyncEnabled = false
	app.MobileSyncNetwork = "lan"
	app.CustomSyncURL = "https://example.invalid"
	app.BotsResidentEnabled = false
	app.BotsMobilePushNeedsYou = false
	app.BotsAutoScanOrca = true
	appendTestRepos(t, app, Repo{ID: "repo-real", Name: "sample/real", Path: t.TempDir(), BaseBranch: "main"})
	realThread := &Thread{
		ID:           "th-real",
		RepoID:       "repo-real",
		Title:        "Real session",
		Branch:       "feat/real",
		WorktreePath: t.TempDir(),
		Workspace:    WorkspaceWorktree,
		Provider:     ProviderClaude,
		Status:       StatusReady,
	}
	app.Threads = append(app.Threads, realThread)
	worktreeKey := worktreeGroupKey(realThread)
	app.setRepoCollapsed("repo-real", true)
	app.setWorktreeName(worktreeKey, "Shared Label")
	app.setWorktreeCollapsed(worktreeKey, true)

	app.savePreferences()
	loaded, err := config.Load(app.PrefsPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !loaded.Onboarded || loaded.Locale != "fr" || loaded.ThemeMode != 2 || loaded.FontSize != 16 ||
		loaded.UIFont != "Georgia" || loaded.MonoFont != "JetBrains Mono" ||
		loaded.WorkspaceName != "Desktop Single Writer" || !loaded.Sidebar.Hidden ||
		!loaded.Sidebar.PinnedCollapsed || !loaded.Sidebar.ProjectsCollapsed || !loaded.Sidebar.ChatsCollapsed ||
		loaded.NotifyApproval || loaded.NotifyComplete || loaded.HookPort != "55001" ||
		loaded.BackgroundRuns == nil || *loaded.BackgroundRuns ||
		!loaded.BotsAutoScanOrca || loaded.BotsResidentOn() || loaded.BotsMobilePushOn() {
		t.Fatalf("presentation fields were skipped: %+v", loaded)
	}
	if loaded.Sidebar.CollapsedRepos["repo-real"] || loaded.Sidebar.WorktreeNames[worktreeKey] != "" ||
		loaded.Sidebar.CollapsedWorktrees[worktreeKey] {
		t.Fatalf("ephemeral repo sidecars were persisted: %+v", loaded.Sidebar)
	}
	if !app.repoCollapsed("repo-real") || app.worktreeName(worktreeKey) != "Shared Label" || !app.worktreeCollapsed(worktreeKey) {
		t.Fatalf("ephemeral repo sidecar state lost in session")
	}
	if app.Engine == nil {
		t.Fatal("desktop save did not route through core.Engine")
	}
}

func TestDesktopSavePreferencesErrorsUseCurrentLocale(t *testing.T) {
	app, _ := newHeadlessApp(false, "fr")
	defer app.Close()
	done := make(chan error, 1)
	app.savePreferencesAfter(func(err error) { done <- err })
	err := <-done
	want := i18n.T("fr", "error.preferencesPathUnavailable")
	if err == nil || err.Error() != want {
		t.Fatalf("save error = %v, want localized %q", err, want)
	}
}

func TestDesktopPresentationSavePreservesRemoteHostSettings(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.ThemeMode = 1
	app.WorktreeRoot = filepath.Join(t.TempDir(), "desktop-stale-root")
	app.RunSetupScript = false
	app.EnabledAgents = map[Provider]bool{ProviderClaude: true}
	app.DefaultModels = map[Provider]string{ProviderClaude: "claude-stale-model"}
	eng := app.ensureEngine()
	tester.Frame()

	newRoot := filepath.Join(t.TempDir(), "remote-root")
	setup := true
	if _, err := eng.UpdateHostSettings(t.Context(), core.HostSettingsUpdate{
		WorktreeRoot:   &newRoot,
		RunSetupScript: &setup,
		EnabledAgents:  []string{"codex"},
		DefaultModels:  map[string]string{"codex": "gpt-5-codex"},
	}); err != nil {
		t.Fatalf("UpdateHostSettings: %v", err)
	}

	// The desktop UI still holds pre-update host values; its async presentation
	// save must not clobber the remote host-settings update.
	app.ThemeMode = 2
	done := make(chan error, 1)
	app.savePreferencesAfter(func(err error) { done <- err })
	if err := <-done; err != nil {
		t.Fatalf("savePreferencesAfter: %v", err)
	}
	loaded, err := config.Load(app.PrefsPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.ThemeMode != 2 {
		t.Fatalf("presentation save skipped ThemeMode: %+v", loaded)
	}
	if loaded.WorktreeRoot != newRoot || !loaded.RunSetupScript ||
		len(loaded.EnabledAgents) != 1 || loaded.EnabledAgents[0] != "codex" ||
		loaded.DefaultModels["codex"] != "gpt-5-codex" {
		t.Fatalf("desktop presentation save clobbered host settings: root=%q setup=%v agents=%v models=%v",
			loaded.WorktreeRoot, loaded.RunSetupScript, loaded.EnabledAgents, loaded.DefaultModels)
	}
	got, err := eng.HostSettings(t.Context())
	if err != nil || got.WorktreeRoot != newRoot || !got.RunSetupScript ||
		len(got.EnabledAgents) != 1 || got.EnabledAgents[0] != "codex" ||
		got.DefaultModels["codex"] != "gpt-5-codex" {
		t.Fatalf("HostSettings = %+v, %v", got, err)
	}
}

func TestDesktopAppClosePersistsInFlightAndQueuedTurns(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	_ = th
	tester.Frame()

	tab.ComposerInput = "first desktop prompt"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)
	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "partial desktop reply"})
	frameUntil(t, tester, "partial Engine reply", func() bool {
		return len(th.Messages) >= 2 && th.Messages[1].Text == "partial desktop reply"
	})

	tab.ComposerInput = "queued before close"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "queued desktop prompt", func() bool {
		return len(th.Queue) == 1 && th.Queue[0].Text == "queued before close"
	})

	// This latest chunk is committed by the Engine but intentionally not
	// rendered through a UI frame before close; close must not lose it.
	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: " and unframed tail"})
	app.Close()
	select {
	case <-turn.cancelled:
	default:
		t.Fatal("desktop close did not stop the in-flight Engine turn")
	}
	loaded, err := config.Load(app.PrefsPath)
	if err != nil || len(loaded.Threads) != 1 {
		t.Fatalf("Load: %+v, %v", loaded, err)
	}
	if len(loaded.Threads[0].Queue) != 1 || loaded.Threads[0].Queue[0].Text != "queued before close" {
		t.Fatalf("queued turn lost on close: %+v", loaded.Threads[0].Queue)
	}
	msgs, err := config.LoadThreadMessages(app.PrefsPath, th.ID)
	if err != nil || len(msgs) < 2 {
		t.Fatalf("LoadThreadMessages: %+v, %v", msgs, err)
	}
	if msgs[0].Text != "first desktop prompt" || msgs[1].Text != "partial desktop reply and unframed tail" ||
		msgs[1].BackgroundRun != nil || msgs[1].Outcome != string(agent.TurnCancelled) {
		t.Fatalf("in-flight transcript lost on desktop close: %+v", msgs)
	}
}

func TestDesktopAppUnreadWaitingAndNotificationsThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.NotifyComplete = true
	app.NotifyApproval = true
	var notifications []mygo.NotificationOptions
	app.notifyFunc = func(opts mygo.NotificationOptions) {
		notifications = append(notifications, opts)
	}
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	hasNotification := func(pred func(mygo.NotificationOptions) bool) bool {
		for _, n := range notifications {
			if pred(n) {
				return true
			}
		}
		return false
	}

	tab.ComposerInput = "Run checks"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)
	turn.emitEvent(agent.Event{
		Kind:             agent.EventApproval,
		ApprovalID:       "ap-desktop-notify",
		ApprovalHeadline: "Run synthetic check",
		ToolLabel:        "Bash",
		ToolCommand:      "echo ok",
	})
	approvalTitle := app.t("notify.approvalTitle")
	frameUntil(t, tester, "Engine approval waiting and notification", func() bool {
		return th.Status == StatusWaiting && th.Unread &&
			hasNotification(func(n mygo.NotificationOptions) bool {
				return strings.Contains(n.Title, approvalTitle) && parseNotificationThreadID(n.ID) == th.ID
			})
	})
	canonical, err := app.ensureEngine().ThreadByID(th.ID)
	if err != nil || canonical.Status != "waiting" || !canonical.Unread {
		t.Fatalf("canonical approval state = %+v, %v", canonical, err)
	}

	if err := tester.Click(app.t("chat.approveToolLabel")); err != nil {
		t.Fatalf("click approve: %v", err)
	}
	frameUntil(t, tester, "approval resolved", func() bool { return th.Status != StatusWaiting })
	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "Finished synthetic work"})
	turn.finish()
	completedTitle := app.t("notify.completedTitle")
	frameUntil(t, tester, "Engine completed notification", func() bool {
		return th.Status == StatusReady && th.Unread &&
			hasNotification(func(n mygo.NotificationOptions) bool {
				return strings.Contains(n.Title, completedTitle) && parseNotificationThreadID(n.ID) == th.ID
			})
	})

	// A second turn ending in a text question notifies and keeps navigation.
	tab.ComposerInput = "Ask a question"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn2 := nextDesktopEngineTurn(t, tester, runner)
	turn2.emitEvent(agent.Event{Kind: agent.EventText, Text: "Which color?\n- [1] Red\n- [2] Blue"})
	turn2.finish()
	questionTitle := app.t("notify.questionTitle")
	frameUntil(t, tester, "Engine question notification", func() bool {
		return th.Status == StatusReady && hasNotification(func(n mygo.NotificationOptions) bool {
			return strings.Contains(n.Title, questionTitle) && strings.Contains(n.ID, "|question:") &&
				parseNotificationThreadID(n.ID) == th.ID && strings.Contains(n.Body, "Which color?")
		})
	})
	var questionNotif mygo.NotificationOptions
	for _, n := range notifications {
		if strings.Contains(n.Title, questionTitle) && strings.Contains(n.ID, "|question:") {
			questionNotif = n
		}
	}
	app.ShowSettings = true
	app.ShowOnboarding = true
	app.HandleNotificationClick(questionNotif.ID)
	tester.Frame()
	if app.ShowSettings || app.ShowOnboarding {
		t.Fatal("notification click did not close overlays")
	}
	if got := app.activeThread(); got == nil || got.ID != th.ID {
		t.Fatalf("notification click selected %v, want %s", got, th.ID)
	}
}

func TestDesktopAppFailureNotificationThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.NotifyComplete = true
	var notifications []mygo.NotificationOptions
	app.notifyFunc = func(opts mygo.NotificationOptions) {
		notifications = append(notifications, opts)
	}
	runner := newDesktopEngineRunner()
	runner.failErr = errors.New("synthetic Engine failure")
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	tab.ComposerInput = "Fail now"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	title := app.t("notify.failedTitle")
	frameUntil(t, tester, "Engine failure notification", func() bool {
		if th.Status != StatusReady || !th.Unread {
			return false
		}
		for _, n := range notifications {
			if strings.Contains(n.Title, title) && strings.Contains(n.Body, "synthetic Engine failure") {
				return true
			}
		}
		return false
	})
}

func TestDesktopNotifierRendersCompletedFailedAndQuestionAndNavigates(t *testing.T) {
	app, got := newNotificationTestApp("en")
	target := app.Threads[0]
	notifier := desktopNotifier{app: app}

	notifier.OnThreadNotification(core.ThreadNotification{
		Kind:   core.ThreadNotificationCompleted,
		Thread: core.Thread{ID: target.ID, Title: "Notify me", Branch: "feat/notify", Model: "Claude"},
		Message: core.Message{
			ID: "msg-complete", Role: "assistant", Text: "All tests pass.",
		},
	})
	if len(*got) != 1 || !strings.Contains((*got)[0].Title, "Task finished") || (*got)[0].Body != "All tests pass." {
		t.Fatalf("completed notification = %+v", *got)
	}
	if parseNotificationThreadID((*got)[0].ID) != target.ID {
		t.Fatalf("completed notification ID lost thread: %q", (*got)[0].ID)
	}

	notifier.OnThreadNotification(core.ThreadNotification{
		Kind:      core.ThreadNotificationFailed,
		Thread:    core.Thread{ID: target.ID, Title: "Notify me", Branch: "feat/notify"},
		Message:   core.Message{ID: "msg-failed", Role: "assistant", Text: "partial"},
		ErrorText: "429 Too Many Requests",
	})
	if len(*got) != 2 || !strings.Contains((*got)[1].Title, "Run failed") || (*got)[1].Body != "429 Too Many Requests" {
		t.Fatalf("failed notification = %+v", *got)
	}

	app.ShowSettings = true
	notifier.OnThreadNotification(core.ThreadNotification{
		Kind:   core.ThreadNotificationQuestion,
		Thread: core.Thread{ID: target.ID, Title: "Notify me", Branch: "feat/notify"},
		Message: core.Message{
			ID: "msg-q", Role: "assistant", Text: "Choose one",
		},
		Question: core.Questionnaire{
			ID:    "msg-q-text",
			Items: []agent.QuestionItem{{Prompt: "Which color?", Options: []agent.QuestionOption{{Label: "Red"}}}},
		},
	})
	if len(*got) != 3 || !strings.Contains((*got)[2].Title, "Agent has a question") || (*got)[2].Body != "Which color?" {
		t.Fatalf("question notification = %+v", *got)
	}
	if !strings.Contains((*got)[2].ID, "|question:") {
		t.Fatalf("question notification ID = %q", (*got)[2].ID)
	}
	app.HandleNotificationClick((*got)[2].ID)
	if app.ShowSettings {
		t.Fatal("question notification click did not close settings")
	}

	app.NotifyComplete = false
	app.NotifyApproval = false
	notifier.OnThreadNotification(core.ThreadNotification{
		Kind:    core.ThreadNotificationCompleted,
		Thread:  core.Thread{ID: target.ID},
		Message: core.Message{ID: "msg-muted", Text: "muted"},
	})
	if len(*got) != 3 {
		t.Fatalf("disabled settings delivered notification: %+v", *got)
	}
}
