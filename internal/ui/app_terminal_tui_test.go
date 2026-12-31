package coveui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"cove/internal/agent"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestTerminalSessionHookBindsToItsLaunch(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.agentTermToken = "mock-current-launch"
	for _, incoming := range []struct {
		threadID string
		token    string
		session  string
		want     string
	}{
		{"mock-other-thread", "mock-current-launch", "mock-wrong-thread", ""},
		{th.ID, "mock-stale-launch", "mock-stale-session", ""},
		{th.ID, th.agentTermToken, "mock-terminal-session", "mock-terminal-session"},
		{th.ID, th.agentTermToken, "", "mock-terminal-session"},
	} {
		app.handleHookEvent(agent.HookEvent{
			ThreadID: incoming.threadID, EventName: "Stop",
			SessionID: incoming.session, SessionToken: incoming.token,
		})
		tester.Frame()
		if th.SessionID != incoming.want {
			t.Fatalf("session ID = %q, want %q", th.SessionID, incoming.want)
		}
	}
	app.ensureAgentTUI(th, true)
	if !strings.Contains(th.AgentTermCmd, "--resume mock-terminal-session") {
		t.Fatalf("expected restart to reuse terminal session, got %q", th.AgentTermCmd)
	}
}

func TestTerminalCanLinkSessionIDForResume(t *testing.T) {
	for _, dark := range []bool{false, true} {
		app, tester := newHeadlessApp(dark, "en")
		th := app.activeThread()
		th.SessionID = ""
		if err := tester.Click("TUI"); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click("Link session"); err != nil {
			t.Fatal(err)
		}
		tester.Advance(260 * time.Millisecond)
		if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
			theme := "light"
			if dark {
				theme = "dark"
			}
			savePNG(t, filepath.Join(dir, "cove-terminal-link-"+theme+".png"), tester.Image())
		}
		tester.Type("ses_synthetic")
		tester.Key(0, ui.KeyEnter)
		if th.SessionID != "ses_synthetic" {
			t.Fatalf("linked session ID = %q", th.SessionID)
		}
		if err := tester.Click("Restart"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(th.AgentTermCmd, "--resume ses_synthetic") {
			t.Fatalf("restart did not use the linked session: %q", th.AgentTermCmd)
		}
	}
}

func TestTUIWaitsForChatSession(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	for _, tc := range []struct {
		name, locale     string
		background, back bool
	}{
		{"foreground", "en", false, false},
		{"background", "zh-Hans", true, false},
		{"cancel switch", "en", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.background, tc.locale)
			th := app.activeThread()
			msg := &Message{ID: "mock-response", ThinkingLive: true, Text: "Synthetic response"}
			th.Messages = []*Message{{ID: "mock-input", Text: "Synthetic request", IsUser: true}, msg}
			th.Status, th.runningMessage = StatusRunning, msg
			cancelled := false
			handle := agent.NewRunHandle(func() { cancelled = true }, make(chan struct{}))
			th.RunHandle = handle
			commands := make(chan string, 3)
			app.openAgentTerminal = func(_ string, command, _ []string) (*terminal.Terminal, error) {
				commands <- strings.Join(command, " ")
				return nil, fmt.Errorf("mock PTY")
			}
			app.Sync()
			tester.Frame()
			if err := tester.Click("TUI"); err != nil {
				t.Fatal(err)
			}

			if cancelled || th.RunHandle != handle || !msg.ThinkingLive || th.cancelTUIStart != nil || len(commands) != 0 {
				t.Fatalf("switch interrupted chat or launched early: cancelled=%v commands=%d", cancelled, len(commands))
			}
			if !tester.HasText(app.t("chat.tuiWaiting")) || !tester.HasText(app.t("chat.stop")) {
				t.Fatal("pending switch should keep chat controls visible")
			}
			if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" && !tc.back {
				tester.Advance(300 * time.Millisecond)
				savePNG(t, filepath.Join(dir, "cove-tui-wait-"+tc.locale+".png"), tester.Image())
			}
			if tc.back {
				if err := tester.Click("Chat"); err != nil {
					t.Fatal(err)
				}
			}
			app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventSession, SessionID: "mock-final-session"}, nil, false)
			app.applyStreamFixtureEventForTest(th, msg, agent.Event{Kind: agent.EventTurnCompleted}, nil, false)
			tester.Frame()

			if th.cancelTUIStart != nil || len(commands) != 0 {
				t.Fatal("terminal launched before the final event")
			}
			done := agent.Event{Kind: agent.EventDone}
			app.applyStreamFixtureEventForTest(th, msg, done, nil, false)
			tester.Frame()
			if tc.back {
				if th.cancelTUIStart != nil || len(commands) != 0 || app.activeTab().ViewMode != 0 {
					t.Fatal("returning to chat did not cancel the pending switch")
				}
				return
			}
			frameUntil(t, tester, "resume after chat", func() bool { return th.AgentTermErr != "" })
			if len(commands) != 1 || !strings.Contains(<-commands, "--resume mock-final-session") {
				t.Fatalf("expected one resume after completion, got %q", th.AgentTermCmd)
			}
		})
	}
}

func TestTUIWaitsForQueuedTurns(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	runner := make(streamRunner, 2)
	app.Runner = runner
	th, tab := app.activeThread(), app.activeTab()
	th.Workspace, th.WorktreePath = WorkspaceQuick, ""
	th.Messages = nil
	th.AgentTermCmd = "stale preview"
	promoteTestThread(app, th)
	app.sendOrQueuePrompt(tab, th, "First prompt", nil, nil)
	app.sendOrQueuePrompt(tab, th, "Queued prompt", nil, nil)
	app.Sync()
	tester.Frame()
	frameUntil(t, tester, "first turn", func() bool { return len(runner) > 0 })
	first := <-runner
	if err := tester.Click("TUI"); err != nil {
		t.Fatal(err)
	}
	first(agent.Event{Kind: agent.EventSession, SessionID: "mock-first"})
	first(agent.Event{Kind: agent.EventDone})
	frameUntil(t, tester, "queued turn", func() bool { return len(runner) > 0 })
	if th.AgentTermCmd != "" || !tester.HasText(app.t("chat.tuiWaiting")) {
		t.Fatal("TUI took over between queued turns")
	}
	second := <-runner
	second(agent.Event{Kind: agent.EventSession, SessionID: "mock-second"})
	second(agent.Event{Kind: agent.EventDone})
	frameUntil(t, tester, "final TUI resume after queued turns", func() bool {
		return strings.Contains(th.AgentTermCmd, "--resume mock-second")
	})
}

func TestTUIRequiresSessionForChatHistory(t *testing.T) {
	mockCLIPath(t, ProviderCodex)
	for _, link := range []bool{true, false} {
		app, tester := newHeadlessApp(!link, "en")
		th := app.activeThread()
		th.Provider, th.Workspace = ProviderCodex, WorkspaceQuick
		th.Status, th.WorktreePath, th.RepoID = StatusReady, "", ""
		th.Messages = []*Message{{ID: "mock-input", IsUser: true, Text: "Synthetic request"}}
		promoteTestThread(app, th)
		commands := make(chan string, 2)
		app.openAgentTerminal = func(_ string, command, _ []string) (*terminal.Terminal, error) {
			commands <- strings.Join(command, " ")
			return nil, fmt.Errorf("mock PTY")
		}
		app.Sync()
		tester.Frame()
		if err := tester.Click("TUI"); err != nil {
			t.Fatal(err)
		}
		if th.cancelTUIStart != nil || len(commands) != 0 || !tester.HasText(app.t("chat.tuiMissingSession")) {
			t.Fatal("existing chat started a fresh terminal without a session ID")
		}
		if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
			if !link {
				tester.SetLocale("zh-Hans")
			}
			tester.Advance(300 * time.Millisecond)
			savePNG(t, filepath.Join(dir, "cove-tui-missing-"+app.lang()+".png"), tester.Image())
		}
		if link {
			if err := tester.Click("Link session"); err != nil {
				t.Fatal(err)
			}
			tester.Advance(260 * time.Millisecond)
			tester.Type("mock-session")
			tester.Key(0, ui.KeyEnter)
		} else if err := tester.Click(app.t("chat.tuiNewSession")); err != nil {
			t.Fatal(err)
		}
		frameUntil(t, tester, "chosen terminal launch", func() bool { return th.AgentTermErr != "" })
		if len(commands) != 1 {
			t.Fatalf("expected one launch, got %d", len(commands))
		}
		cmd := <-commands
		if strings.Contains(cmd, " resume ") != link || strings.Contains(cmd, "mock-session") != link {
			t.Fatalf("unexpected command after session choice: %q", cmd)
		}
	}
}

func TestTUIWaitsForStoppedChatToExit(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	synctest.Test(t, func(t *testing.T) {
		app := NewApp()
		app.DisableLiveTerminal()
		th := app.activeThread()
		th.SessionID = "mock-stopping"
		done := make(chan struct{})
		th.RunHandle = agent.NewRunHandle(nil, done)
		launches := 0
		app.openAgentTerminal = func(string, []string, []string) (*terminal.Terminal, error) {
			launches++
			return nil, fmt.Errorf("mock PTY")
		}
		app.stopActiveThreadTurn(th, nil)
		app.ensureAgentTUI(th, false)
		synctest.Wait()
		if launches != 0 {
			t.Fatal("terminal resumed a session still owned by the stopped chat")
		}
		app.ensureAgentTUI(th, true)
		close(done)
		synctest.Wait()
		if launches != 1 {
			t.Fatalf("expected a single resume after exit, got %d", launches)
		}
	})
}

func TestTUIDoesNotResumeParentOfPendingFork(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	parent := app.activeThread()
	parent.SessionID = "mock-parent"
	fork := app.forkThreadToNewTab(app.focusedPane(), parent)
	tester.Frame()
	if err := tester.Click("TUI"); err != nil {
		t.Fatal(err)
	}
	if fork.AgentTermCmd != "" || !tester.HasText(app.t("chat.tuiPendingFork")) {
		t.Fatalf("pending fork offered the parent session: %q", fork.AgentTermCmd)
	}
}

func TestChatToTUISwitcherAndSessionResume(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.SessionID = "sess-claude-88"

	// Switch from Chat to TUI via the subheader segmented control.
	if err := tester.Click("TUI"); err != nil {
		t.Fatalf("click TUI segment: %v", err)
	}
	if app.activeTab().ViewMode != 1 {
		t.Fatalf("expected ViewMode 1 (TUI), got %d", app.activeTab().ViewMode)
	}
	wantCmd := "claude --resume sess-claude-88 --permission-mode auto"
	if th.AgentTermCmd != wantCmd {
		t.Fatalf("expected AgentTermCmd %q, got %q", wantCmd, th.AgentTermCmd)
	}
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		savePNG(t, filepath.Join(dir, "cove-tui-mode-en.png"), tester.Image())
	}

	// Click Restart inside TUI toolbar after changing permission mode to Plan.
	th.Mode = agent.ModePlan
	if err := tester.Click("Restart"); err != nil {
		t.Fatalf("click Restart button: %v", err)
	}
	wantPlanCmd := "claude --resume sess-claude-88 --permission-mode plan"
	if th.AgentTermCmd != wantPlanCmd {
		t.Fatalf("expected updated AgentTermCmd %q, got %q", wantPlanCmd, th.AgentTermCmd)
	}

	// Verify Chinese locale rendering in TUI mode as well.
	tester.SetLocale("zh-Hans")
	if dir := os.Getenv("COVE_SCREENSHOT_DIR"); dir != "" {
		_ = tester.Click("重启")
		savePNG(t, filepath.Join(dir, "cove-tui-mode-zh.png"), tester.Image())
	}

	// Switch back to Chat view via the subheader segmented button ("对话" is also
	// a sidebar section title, so target the button role explicitly).
	chatSeg, ok := tester.AccessByRole(ui.RoleButton, "对话")
	if !ok {
		t.Fatal("expected 对话 segment button in subheader")
	}
	tester.ClickAt(ui.Point{X: chatSeg.Bounds.X + chatSeg.Bounds.W/2, Y: chatSeg.Bounds.Y + chatSeg.Bounds.H/2})
	if app.activeTab().ViewMode != 0 {
		t.Fatalf("expected ViewMode 0 (Chat), got %d", app.activeTab().ViewMode)
	}
}

func TestMainDirectoryTerminalDoesNotBlockUI(t *testing.T) {
	mockCLIPath(t, ProviderMiMoCode)
	synctest.Test(t, func(t *testing.T) {
		app := NewApp()
		app.DisableLiveTerminal()
		app.ShowOnboarding = false
		app.LastProvider = ProviderMiMoCode
		repo := Repo{ID: "sample", Name: "org/sample", Path: "/mock/sample", BaseBranch: "main"}
		setTestDemoRepos(t, app, repo)
		clearTestThreads(app)
		app.resetChatPanes()

		unblock := make(chan struct{})
		release := sync.OnceFunc(func() { close(unblock) })
		// A synchronous opener stalls the click until fake time advances.
		timeout := time.AfterFunc(time.Second, release)
		defer timeout.Stop()
		defer release()
		var dirs []string
		app.openAgentTerminal = func(dir string, command, env []string) (*terminal.Terminal, error) {
			dirs = append(dirs, dir)
			<-unblock
			return nil, fmt.Errorf("mock terminal initialization failed")
		}

		tester := ui.NewTester(app.View, 1280, 820)
		tester.SetLocale("zh-Hans")
		if err := tester.Click("在 org/sample 新建 Worktree"); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click("主目录"); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click("以终端方式打开"); err != nil {
			t.Fatal(err)
		}
		if !timeout.Stop() {
			t.Fatal("opening a main-directory terminal waited for initialization on the UI thread")
		}
		synctest.Wait()
		th := app.activeThread()
		if app.NewWorktree.Open || th == nil || th.Workspace != WorkspaceMainRepo || app.activeTab().ViewMode != 1 {
			t.Fatal("expected the modal to close and the main-directory terminal tab to open while initialization is blocked")
		}
		app.ensureAgentTUI(th, false)
		synctest.Wait()
		if len(dirs) != 1 || dirs[0] != repo.Path {
			t.Fatalf("terminal opened in %v, want one launch in %q", dirs, repo.Path)
		}
		release()
		synctest.Wait()
		tester.Frame()
		if !tester.HasText("✕ mock terminal initialization failed") {
			t.Fatal("expected initialization failure in the terminal tab")
		}
	})
}

func TestAgentTerminalDiscardsSupersededLaunch(t *testing.T) {
	mockCLIPath(t, ProviderClaude)
	for _, action := range []string{"restart", "delete", "close"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				app := NewApp()
				app.DisableLiveTerminal()
				th := app.activeThread()
				unblock := make(chan struct{})
				release := sync.OnceFunc(func() { close(unblock) })
				defer release()
				app.openAgentTerminal = func(string, []string, []string) (*terminal.Terminal, error) {
					<-unblock
					return nil, fmt.Errorf("mock cancelled launch")
				}
				app.ensureAgentTUI(th, false)
				synctest.Wait()

				wantErr := ""
				switch action {
				case "restart":
					wantErr = "mock replacement launch failed"
					app.openAgentTerminal = func(string, []string, []string) (*terminal.Terminal, error) {
						return nil, fmt.Errorf("mock replacement launch failed")
					}
					app.ensureAgentTUI(th, true)
				case "delete":
					app.deleteSessionOnly(th.ID)
				case "close":
					app.Close()
				}
				synctest.Wait()
				release()
				synctest.Wait()
				if th.AgentTermErr != wantErr {
					t.Fatalf("terminal error after %s = %q, want %q", action, th.AgentTermErr, wantErr)
				}
			})
		})
	}
}

func TestDSHTerminalShowsResolvedProfile(t *testing.T) {
	mockCLIPath(t, ProviderDSH)
	home := t.TempDir()
	t.Setenv("DSH_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "profiles", "tui"), 0o700); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		app, tester := newHeadlessApp(false, "en")
		th := app.activeThread()
		th.Provider = ProviderDSH
		th.SessionID = "mock-session"
		unblock := make(chan struct{})
		release := sync.OnceFunc(func() { close(unblock) })
		defer release()
		app.openAgentTerminal = func(string, []string, []string) (*terminal.Terminal, error) {
			<-unblock
			return nil, fmt.Errorf("mock terminal initialization failed")
		}
		if err := tester.Click("TUI"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if th.AgentTermCmd != "dsh" {
			t.Fatalf("pending command = %q, want dsh", th.AgentTermCmd)
		}
		release()
		synctest.Wait()
		tester.Frame()
		if !tester.HasText("$ dsh --profile tui --resume mock-session") {
			t.Fatalf("terminal did not show resolved command, got %q", th.AgentTermCmd)
		}
	})
}
