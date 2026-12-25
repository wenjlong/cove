package coveui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cove/internal/agent"

	"github.com/egoist/mygo/ui"
)

func TestDesktopRetryStartsTurnThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	runner.mu.Lock()
	runner.failErr = errors.New("synthetic first-attempt failure")
	runner.mu.Unlock()
	tab.ComposerInput = "Retry this prompt"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "failed Engine turn", func() bool {
		return th.Status == StatusReady && len(th.Messages) >= 2 && th.Messages[1].outcome == agent.TurnFailed
	})
	if th.RunHandle != nil {
		t.Fatal("failed desktop turn owned a local RunHandle")
	}

	runner.mu.Lock()
	runner.failErr = nil
	runner.mu.Unlock()
	app.retryLastPrompt(app.focusedPane(), tab, th)
	turn := nextDesktopEngineTurn(t, tester, runner)
	if turn.req.Prompt != "Retry this prompt" || turn.req.ThreadID != th.ID {
		t.Fatalf("retry request = %+v", turn.req)
	}
	if th.RunHandle != nil {
		t.Fatal("retry owned a local RunHandle instead of Engine")
	}
	turn.finish()
	frameUntil(t, tester, "retried turn finished", func() bool { return th.Status == StatusReady })
}

func TestDesktopEditStartsTurnThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	tester.Frame()

	tab.ComposerInput = "First request"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	first := nextDesktopEngineTurn(t, tester, runner)
	first.emitEvent(agent.Event{Kind: agent.EventSession, SessionID: "session-first"})
	first.finish()
	frameUntil(t, tester, "first turn finished", func() bool {
		return th.Status == StatusReady && len(th.Messages) == 2 && th.SessionID == "session-first"
	})

	tab.ComposerInput = "Original second request"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	second := nextDesktopEngineTurn(t, tester, runner)
	second.finish()
	frameUntil(t, tester, "second turn finished", func() bool {
		return th.Status == StatusReady && len(th.Messages) == 4
	})

	pane := app.focusedPane()
	if !app.beginMessageEdit(pane, tab, th, th.Messages[2]) {
		t.Fatal("could not begin editing the last user message")
	}
	tab.ComposerInput = "Revised second request"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(pane, tab)
	edited := nextDesktopEngineTurn(t, tester, runner)
	if edited.req.SessionID != "" || edited.req.ForkSession {
		t.Fatalf("edited turn resumed the old session: %+v", edited.req)
	}
	if !strings.Contains(edited.req.Prompt, "First request") || !strings.Contains(edited.req.Prompt, "Revised second request") ||
		strings.Contains(edited.req.Prompt, "Original second request") {
		t.Fatalf("edited prompt = %q", edited.req.Prompt)
	}
	if th.RunHandle != nil {
		t.Fatal("edited turn owned a local RunHandle instead of Engine")
	}
	edited.finish()
	frameUntil(t, tester, "edited turn finished", func() bool {
		return th.Status == StatusReady && len(th.Messages) == 4 && th.Messages[2].Text == "Revised second request"
	})
	canonical, err := app.ensureEngine().ThreadByID(th.ID)
	if err != nil || len(canonical.Messages) != 4 || canonical.Messages[2].Text != "Revised second request" {
		t.Fatalf("canonical edited thread = %+v, %v", canonical, err)
	}
}

func TestDesktopHandoffReachesEngineRunnerWithPromptAndSnapshot(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	src := app.activeThread()
	src.Workspace = WorkspaceQuick
	src.WorktreePath = ""
	src.Status = StatusReady
	src.SessionID = "source-session"
	src.Messages = sampleHandoff().Messages
	src.Messages[1].Text = strings.Repeat("a", 5000) + "missing handoff detail" + strings.Repeat("b", 5000)
	promoteTestThread(app, src)
	app.Sync()
	tester.Frame()

	h := app.makeHandoff(src, handoffContinue, ProviderCodex, "", "", true)
	dst := app.startHandoff(app.focusedPane(), src, h, "continue the work")
	if dst == nil {
		t.Fatal("handoff did not create a target thread")
	}
	turn := nextDesktopEngineTurn(t, tester, runner)
	if turn.req.Prompt != h.prompt("continue the work") || turn.req.HandoffSnapshot != h.snapshot {
		t.Fatalf("handoff request prompt/snapshot mismatch: %+v", turn.req)
	}
	if !strings.Contains(turn.req.HandoffSnapshot, "missing handoff detail") {
		t.Fatalf("handoff snapshot lost supplemental history: %q", turn.req.HandoffSnapshot)
	}
	if dst.RunHandle != nil {
		t.Fatal("handoff turn owned a local RunHandle instead of Engine")
	}
	canonical, err := app.ensureEngine().ThreadByID(dst.ID)
	if err != nil {
		t.Fatalf("handoff thread missing from Engine: %v", err)
	}
	if len(canonical.Messages) < 2 || canonical.Messages[0].HandoffFrom != string(h.from) || canonical.Messages[0].HandoffTo != string(h.target) {
		t.Fatalf("handoff marker missing from canonical thread: %+v", canonical.Messages)
	}
	turn.finish()
	frameUntil(t, tester, "handoff turn finished", func() bool { return dst.Status == StatusReady })
}

func TestDesktopTaskContinuationSteersThroughEngine(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnTestThread(app)
	th.Provider = ProviderCodex
	tester.Frame()

	tab.ComposerInput = "Start the mock server"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)
	turn.emitEvent(agent.Event{Kind: agent.EventToolStart, ToolID: "mock-tool", ToolKind: "command", ToolCommand: "mock-server"})
	turn.emitEvent(agent.Event{Kind: agent.EventText, Text: "The mock server is running."})
	turn.emitEvent(agent.Event{Kind: agent.EventTurnCompleted})
	turn.emitEvent(agent.Event{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{{ID: "mock-pid", ToolID: "mock-tool", Label: "mock-server"}}})
	frameUntil(t, tester, "monitoring background task through Engine", func() bool {
		return th.Status == StatusRunning && len(th.tasks) == 1 && th.monitoringTasks()
	})

	tab.ComposerInput = "Follow up while task runs"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	var steered string
	gotSteer := false
	frameUntil(t, tester, "task follow-up steered through Engine", func() bool {
		if !gotSteer {
			select {
			case steered = <-turn.steered:
				gotSteer = true
			default:
				return false
			}
		}
		return th.Status == StatusRunning && len(th.Queue) == 0 && len(th.Messages) >= 4
	})
	if steered != "Follow up while task runs" {
		t.Fatalf("steer prompt = %q", steered)
	}
	select {
	case <-turn.cancelled:
		t.Fatal("task continuation cancelled the active Engine turn")
	default:
	}
	if th.RunHandle != nil {
		t.Fatal("task continuation owned a local RunHandle instead of Engine")
	}

	// A queued follow-up drains through Engine once task monitoring becomes available.
	tab.ComposerInput = "Queued follow-up while task runs"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "queued task follow-up", func() bool {
		return len(th.Queue) == 1 && th.Queue[0].Text == "Queued follow-up while task runs"
	})
	turn.emitEvent(agent.Event{Kind: agent.EventTurnCompleted})
	turn.emitEvent(agent.Event{Kind: agent.EventBackgroundTasks, Tasks: []agent.BackgroundTask{{ID: "mock-pid", ToolID: "mock-tool", Label: "mock-server"}}})
	var drained string
	gotDrain := false
	frameUntil(t, tester, "queued task follow-up steered through Engine", func() bool {
		if !gotDrain {
			select {
			case drained = <-turn.steered:
				gotDrain = true
			default:
				return false
			}
		}
		return len(th.Queue) == 0 && len(th.Messages) >= 6
	})
	if drained != "Queued follow-up while task runs" {
		t.Fatalf("drained steer prompt = %q", drained)
	}
	turn.finish()
	frameUntil(t, tester, "task turns finished", func() bool { return th.Status == StatusReady })
}

func TestDesktopGoalControlSteersLiveEngineTurn(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	th, tab := prepareEngineTurnThread(app, &Thread{
		ID: "th-goal-control", Title: "Goal control", Workspace: WorkspaceQuick,
		Provider: ProviderCodex, ModelLabel: "Codex", Mode: agent.ModeAsk, Status: StatusReady,
	})
	tester.Frame()

	tab.ComposerInput = "/goal finish the synthetic task"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	turn := nextDesktopEngineTurn(t, tester, runner)

	app.sendGoalCommand(tab, th, "/goal pause")
	var steered string
	gotSteer := false
	frameUntil(t, tester, "live goal control steered through Engine", func() bool {
		if !gotSteer {
			select {
			case steered = <-turn.steered:
				gotSteer = true
			default:
				return false
			}
		}
		return th.pendingGoal == ""
	})
	if steered != "/goal pause" {
		t.Fatalf("goal steer prompt = %q", steered)
	}
	if len(th.Queue) != 0 || len(th.Messages) != 2 {
		t.Fatalf("live goal control queued or rewrote transcript: queue=%+v messages=%d", th.Queue, len(th.Messages))
	}
	if th.RunHandle != nil {
		t.Fatal("live goal control owned a local RunHandle instead of Engine")
	}
	select {
	case <-turn.cancelled:
		t.Fatal("live goal control cancelled the active Engine turn")
	default:
	}
	turn.finish()
	frameUntil(t, tester, "goal turn finished", func() bool { return th.Status == StatusReady })
}

func TestDesktopNewWorktreeTurnStartsThroughEngine(t *testing.T) {
	app := NewApp()
	app.DisableLiveTerminal()
	defer app.Close()
	runner := newDesktopEngineRunner()
	app.Runner = runner
	app.WorktreeRoot = t.TempDir()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.CLIStatus = map[agent.Provider]agent.CLIStatus{
		agent.ProviderClaude: {Provider: agent.ProviderClaude, Binary: "claude", Installed: true},
	}
	app.clearDemoData()
	repoDir := filepath.Join(t.TempDir(), "sample-repo")
	initSynthGitRepo(t, repoDir, "main")
	repo, err := app.AddLocalRepo(repoDir)
	if err != nil {
		t.Fatalf("AddLocalRepo: %v", err)
	}
	tester := ui.NewTester(app.View, 1320, 840)
	tester.SetLocale("en")
	app.Sync()
	tester.Frame()

	attachmentPath := filepath.Join(t.TempDir(), "fixture.txt")
	if err := os.WriteFile(attachmentPath, []byte("synthetic attachment"), 0o600); err != nil {
		t.Fatal(err)
	}
	imagePath := filepath.Join(t.TempDir(), "fixture.png")
	if err := os.WriteFile(imagePath, []byte("synthetic image"), 0o600); err != nil {
		t.Fatal(err)
	}
	pane := app.focusedPane()
	tab := app.openBlankTabInMode(pane, NewSessionWorktree)
	tab.NewRepoIdx = 0
	tab.NewProvider = ProviderClaude
	tab.NewModelID = "mock-model"
	tab.NewEffort = "high"
	tab.NewMode = agent.ModePlan
	tab.NewServiceTier = "priority"
	tab.NewPrompt = "Add hello constant"
	tab.Attachments = []Attachment{
		{ID: "att-file", Name: "fixture.txt", Path: attachmentPath},
		{ID: "att-image", Name: "fixture.png", Path: imagePath, IsImage: true},
	}
	app.Sync()
	tester.Frame()

	app.createThreadInTab(pane, tab)
	turn := nextDesktopEngineTurn(t, tester, runner)
	th := app.activeThread()
	if th == nil || !app.engineOwnsThreadID(th.ID) {
		t.Fatalf("expected real active thread, got %+v", th)
	}
	if th.RunHandle != nil {
		t.Fatal("new worktree turn owned a local RunHandle instead of Engine")
	}
	if app.Engine == nil {
		t.Fatal("new worktree flow did not create Engine state")
	}
	if turn.req.ThreadID != th.ID || turn.req.Provider != agent.ProviderClaude || turn.req.Model != "mock-model" ||
		turn.req.Effort != "high" || turn.req.ServiceTier != "priority" || turn.req.Mode != agent.ModePlan {
		t.Fatalf("new worktree request decoration = %+v", turn.req)
	}
	if !strings.HasPrefix(th.Branch, "task/") {
		t.Fatalf("missing worktree branch: %q", th.Branch)
	}
	if turn.req.WorktreePath == "" || turn.req.WorktreePath != th.WorktreePath {
		t.Fatalf("worktree path mismatch: req=%q thread=%q", turn.req.WorktreePath, th.WorktreePath)
	}
	if _, err := os.Stat(turn.req.WorktreePath); err != nil {
		t.Fatalf("worktree was not created on disk: %v", err)
	}
	if th.BaseBranch != "main" || repo.BaseBranch != "main" {
		t.Fatalf("base branch mismatch: thread=%q repo=%q", th.BaseBranch, repo.BaseBranch)
	}
	if !strings.Contains(turn.req.Prompt, "Add hello constant") || !strings.Contains(turn.req.Prompt, "[Attached file: "+attachmentPath+"]") ||
		!strings.Contains(turn.req.Prompt, "[Attached image: "+imagePath+"]") {
		t.Fatalf("new worktree prompt = %q", turn.req.Prompt)
	}
	if len(turn.req.Files) != 1 || turn.req.Files[0] != attachmentPath || len(turn.req.Images) != 1 || turn.req.Images[0] != imagePath {
		t.Fatalf("new worktree attachments = files %v images %v", turn.req.Files, turn.req.Images)
	}
	canonical, err := app.Engine.ThreadByID(th.ID)
	if err != nil {
		t.Fatalf("new worktree thread missing from Engine: %v", err)
	}
	if canonical.Status != "running" || canonical.Provider != "claude" || canonical.WorktreePath != th.WorktreePath ||
		canonical.Branch != th.Branch || canonical.ModelID != "mock-model" || canonical.Effort != "high" ||
		canonical.ServiceTier != "priority" || canonical.PermissionMode != agent.ModePlan {
		t.Fatalf("canonical new worktree thread = %+v", canonical)
	}
	turn.finish()
	frameUntil(t, tester, "new worktree turn finished", func() bool { return th.Status == StatusReady })
}
