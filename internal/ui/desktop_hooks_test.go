package coveui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/git"
)

func TestDesktopGoalStatusHookUpdatesSidecarView(t *testing.T) {
	th := &Thread{
		ID: "th-goal-hook", Workspace: WorkspaceQuick, Provider: ProviderCodex,
		SessionID: "sess-1", Status: StatusReady,
	}
	app, tester := newWorkspaceHeadlessApp(t, false, "en", th)
	defer app.Close()
	th = app.threadByID(th.ID)
	th.pendingGoal = "goal.pause"
	th.resumeOnQuota = true
	app.Sync()
	tester.Frame()

	ctx := context.Background()
	oldGoal := &agent.Goal{ID: "g-1", Objective: "Old objective", Status: "active"}
	oldSaved := config.SavedGoal(*oldGoal)
	app.muteEngineEcho(func() {
		if _, err := app.workspaceMutator().SetThreadGoal(ctx, th.ID, &oldSaved); err != nil {
			t.Fatalf("SetThreadGoal seed: %v", err)
		}
	})
	app.renderThreadFromEngine(th.ID)
	newGoal := &agent.Goal{ID: "g-2", Objective: "Ship hooks", Status: "active"}
	saved := config.SavedGoal(*newGoal)
	app.muteEngineEcho(func() {
		if _, err := app.workspaceMutator().SetThreadGoal(ctx, th.ID, &saved); err != nil {
			t.Fatalf("SetThreadGoal new: %v", err)
		}
	})
	beforeRev := th.goalRev.Peek()
	app.onEngineGoal(th.ID, "m-1", newGoal, "goal unsupported")
	frameUntil(t, tester, "goal status hook applied", func() bool {
		return th.goal != nil && th.goal.ID == "g-2" && th.goalUnsupported && th.pendingGoal == "" && !th.resumeOnQuota
	})
	if th.goalRev.Peek() == beforeRev || th.goalAt.IsZero() {
		t.Fatal("goal status hook did not bump goal view state")
	}
	if goalStatusKey(ProviderClaude, "complete") != "goal.inferred" {
		t.Fatal("goal status key inference changed")
	}
}

func TestDesktopPlanAndTaskHooksUpdateSidecarsOnly(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	th := app.activeThread()
	th.Workspace = WorkspaceQuick
	th.Messages = []*Message{{ID: "m-hook", ThinkingLive: true}}
	promoteTestThread(app, th)
	app.Sync()
	tester.Frame()
	app.ensureEngine()

	app.onEnginePlan(th.ID, "m-hook", []core.PlanStep{{Title: "Run checks", Status: "in_progress"}})
	frameUntil(t, tester, "plan hook sidecar", func() bool {
		msg := threadMessageByID(th, "m-hook")
		return msg != nil && len(msg.PlanSteps) == 1 && msg.PlanSteps[0].Title == "Run checks" && msg.PlanOpen
	})
	tasks := []agent.BackgroundTask{{ID: "bg-1", ToolID: "task-tool", Label: "watch build"}}
	app.onEngineBackgroundTasks(th.ID, tasks)
	frameUntil(t, tester, "task hook sidecar", func() bool {
		return len(th.tasks) == 1 && th.tasks[0].Label == "watch build"
	})
	tasks[0].Label = "mutated by hook caller"
	if th.tasks[0].Label != "watch build" {
		t.Fatal("background task hook aliased caller slice")
	}
}

func TestDesktopInlineDiffCardSnapshotPreservesHistoricalPreview(t *testing.T) {
	changes := []git.FileChange{{
		Name:       "main.go",
		Path:       "main.go",
		ChangeKind: "M",
		OldContent: "package main\n",
		NewContent: "package main\n\nfunc main() {}\n",
	}}
	live := buildDiffFiles(changes)
	block := snapshotChanges(changes, live)
	if block == nil || len(block.Paths) != 1 || block.Paths[0] != "main.go" || len(block.Files) != 1 {
		t.Fatalf("inline diff card = %+v", block)
	}
	restored := block.Files[0].restoreDiff()
	if restored == nil || restored.PanelDiff == nil {
		t.Fatal("inline diff card could not restore historical preview")
	}
	if restored.PanelDiff.Old.String() != "package main\n" || restored.PanelDiff.New.String() != "package main\n\nfunc main() {}\n" {
		t.Fatalf("restored preview = old %q new %q", restored.PanelDiff.Old.String(), restored.PanelDiff.New.String())
	}
}

func TestDesktopToolFinishedHookRendersPRBadgeSidecarOnly(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	th := app.activeThread()
	th.Workspace = WorkspaceQuick
	th.Messages = []*Message{{ID: "m-tool", ThinkingLive: true}}
	promoteTestThread(app, th)
	app.Sync()
	tester.Frame()
	eng := app.ensureEngine()

	app.onEngineToolFinished(th.ID, "m-tool", core.ToolCall{
		ID:      "tool-1",
		Kind:    "command",
		Command: `gh pr create --title "Hook PR"`,
		Output:  "https://github.com/acme/app/pull/12\n",
	})
	frameUntil(t, tester, "PR badge sidecar", func() bool {
		msg := threadMessageByID(th, "m-tool")
		return msg != nil && msg.CreatedPR != nil && msg.CreatedPR.Number == "12" && msg.CreatedPR.Title == "Hook PR"
	})
	canonical, err := eng.ThreadByID(th.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(canonical.Messages) != 1 || canonical.Messages[0].CreatedPR == nil ||
		canonical.Messages[0].CreatedPR.Number != "12" || canonical.Messages[0].CreatedPR.Title != "Hook PR" {
		t.Fatalf("PR discovery did not persist canonical badge: %+v", canonical.Messages)
	}
}

func TestDesktopHookQuestionPresentation(t *testing.T) {
	before := "Intro"
	echo := "Which color?"
	card := engineNotificationQuestionCard(&Message{ID: "m-q", Text: "Intro\nWhich color?"}, core.Questionnaire{
		ID:         "m-q-q1",
		Async:      true,
		CanCancel:  true,
		Echo:       echo,
		SourceEnd:  6,
		BeforeText: &before,
		AfterText:  "tail",
		Items:      []agent.QuestionItem{{Prompt: "Which color?", Options: []agent.QuestionOption{{Number: 1, Label: "Blue"}}}},
	})
	if card == nil || !card.ReplyAsMessage || !card.engineCanCancel || card.BeforeText != before ||
		card.AfterText != "tail" || card.SourceText != echo || card.SourceEnd != 6 || card.ID != "m-q-q1" {
		t.Fatalf("unexpected question card presentation: %+v", card)
	}
	dst := &Message{ID: "m-q"}
	applyEngineMessageView(dst, core.Message{
		ID:   "m-q",
		Role: "assistant",
		Text: "Pick one",
		Questions: []core.Questionnaire{{
			ID:        "m-q-q1",
			CanCancel: true,
			Items:     []agent.QuestionItem{{Prompt: "Pick one", Options: []agent.QuestionOption{{Number: 1, Label: "Amber"}}}},
		}},
	})
	if dst.Questions == nil || dst.Questions.engineQuestionID != "m-q-q1" || !dst.Questions.Structured || !dst.Questions.Parsed {
		t.Fatalf("Engine question presentation missing: %+v", dst.Questions)
	}
}

func TestDemoFixturesStayOutsideEnginePersistenceAndRemoteState(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.Runner = newDesktopEngineRunner()
	th := app.activeThread()
	if !app.workspaceAdapter().ownsDemoThread(th.ID) {
		t.Fatal("expected seeded demo fixture thread")
	}
	eng := app.ensureEngine()
	if snap := eng.Snapshot(); len(snap.Threads) != 0 || len(snap.Repos) != 0 {
		t.Fatalf("seed engine leaked demo fixtures: %+v %+v", snap.Threads, snap.Repos)
	}
	tab := app.activeTab()
	tab.ComposerInput = "demo preview"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tab)
	frameUntil(t, tester, "demo preview reply", func() bool {
		return app.workspaceAdapter().ownsDemoThread(th.ID) && len(th.Messages) >= 2
	})
	app.savePreferences()
	app.persistWG.Wait()
	if snap := eng.Snapshot(); len(snap.Threads) != 0 || len(snap.Repos) != 0 {
		t.Fatalf("demo turn entered Engine state: %+v %+v", snap.Threads, snap.Repos)
	}
	data, err := os.ReadFile(app.PrefsPath)
	if err == nil && (strings.Contains(string(data), th.ID) || strings.Contains(string(data), "repo-1")) {
		t.Fatalf("demo fixture leaked into persisted preferences: %s", data)
	}
	threads, err := filepath.Glob(filepath.Join(filepath.Dir(app.PrefsPath), "threads", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(threads) != 0 {
		t.Fatalf("demo fixture wrote transcript files: %v", threads)
	}
}
