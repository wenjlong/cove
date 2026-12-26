package coveui

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/core"
)

func findSidebarRowByKey(rows []sidebarRow, key string) (sidebarRow, bool) {
	for _, row := range rows {
		if row.key == key {
			return row, true
		}
	}
	return sidebarRow{}, false
}

func seedStreamingWorkspace(t *testing.T, app *App) (active core.Thread, idle core.Thread, repoThread core.Thread) {
	t.Helper()
	ctx := context.Background()
	app.ensureEngine()
	ws := app.workspaceMutator()
	repo, err := ws.UpsertRepo(ctx, core.Repo{
		ID: "repo-stream", Name: "Stream Project",
		Path: t.TempDir(), BaseBranch: "main",
	})
	if err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	register := func(in core.Thread) core.Thread {
		out, err := ws.RegisterThread(ctx, in)
		if err != nil {
			t.Fatalf("RegisterThread(%s): %v", in.ID, err)
		}
		return out
	}
	repoThread = register(core.Thread{
		ID: "th-repo-stream", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Repository thread", Branch: "feat/repo-stream",
		WorktreePath: filepath.Join(repo.Path, "repo-stream"), Workspace: string(WorkspaceWorktree),
		Provider: string(ProviderClaude), Model: "Claude", ModelID: "mock-model",
		PermissionMode: agent.ModeAsk, Status: "ready",
		Messages: []core.Message{
			{ID: "repo-u1", Role: "user", Text: "Repository prompt"},
			{ID: "repo-a1", Role: "assistant", Text: "Repository answer"},
		},
	})
	active = register(core.Thread{
		ID: "th-stream-active", Title: "Streaming thread", Workspace: string(WorkspaceQuick),
		Provider: string(ProviderClaude), Model: "Claude", ModelID: "mock-model",
		PermissionMode: agent.ModeAsk, Status: "ready",
		Messages: []core.Message{
			{ID: "active-u1", Role: "user", Text: "First prompt"},
			{ID: "active-a1", Role: "assistant", Text: "First answer"},
			{ID: "active-u2", Role: "user", Text: "Second prompt"},
			{ID: "active-a2", Role: "assistant", Text: "Second answer"},
		},
	})
	idle = register(core.Thread{
		ID: "th-stream-idle", Title: "Idle thread", Workspace: string(WorkspaceQuick),
		Provider: string(ProviderCodex), Model: "Codex", ModelID: "mock-model",
		PermissionMode: agent.ModeAsk, Status: "ready",
		Messages: []core.Message{
			{ID: "idle-u1", Role: "user", Text: "Idle prompt"},
			{ID: "idle-a1", Role: "assistant", Text: "Idle answer"},
		},
	})
	app.reconcileWorkspaceInvalidation(true)
	return active, idle, repoThread
}

func TestWorkspaceStreamingSkipsUnchangedEntitiesAndSidebarRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()
			runner := newDesktopEngineRunner()
			app.Runner = runner

			active, idle, repoThread := seedStreamingWorkspace(t, app)
			app.selectThread(active.ID)
			frameUntil(t, tester, "stream workspace rendered", func() bool {
				return tester.HasText("Second answer") && tester.HasText("Idle thread")
			})

			viewActive := app.threadByID(active.ID)
			viewIdle := app.threadByID(idle.ID)
			viewRepo := app.threadByID(repoThread.ID)
			unchanged := viewActive.Messages[0]
			unchangedRevision := app.sidecarStore().message(active.ID, "active-u1").revision
			idleMsg := viewIdle.Messages[0]
			repoMsg := viewRepo.Messages[0]
			store := app.sidecarStore()
			idleThreadRev := app.threadViewRevision(idle.ID)
			idleMsgRev := store.message(idle.ID, "idle-u1").revision
			repoThreadRev := app.threadViewRevision(repoThread.ID)
			repoMsgRev := store.message(repoThread.ID, "repo-u1").revision

			pal := components.NewPalette(tc.dark)
			rowsBefore, _ := app.buildSidebarRows(pal)
			idleRowBefore, ok := findSidebarRowByKey(rowsBefore, "chat-"+idle.ID)
			if !ok {
				t.Fatalf("idle sidebar row missing: %+v", rowsBefore)
			}
			repoRowBefore, ok := findSidebarRowByKey(rowsBefore, "sess-"+repoThread.ID)
			if !ok {
				t.Fatalf("repo thread sidebar row missing: %+v", rowsBefore)
			}

			tab := app.activeTab()
			tab.ComposerInput = "Stream a live reply"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			turn := nextDesktopEngineTurn(t, tester, runner)

			frameUntil(t, tester, "stream placeholder created", func() bool {
				cur := app.threadByID(active.ID)
				return cur != nil && len(cur.Messages) == 6 && cur.Messages[5].ThinkingLive
			})
			viewActive = app.threadByID(active.ID)
			sliceAfterStart := viewActive.Messages
			runningMsg := viewActive.Messages[5]
			tab.ComposerInput = "draft survives stream"
			app.Sync()
			tester.Frame()
			if viewActive.Messages[0] != unchanged {
				t.Fatal("unchanged message was rebuilt when the turn started")
			}

			for _, delta := range []string{"alpha ", "beta ", "gamma ", "delta"} {
				turn.emitEvent(agent.Event{Kind: agent.EventText, Text: delta})
				frameUntil(t, tester, "streamed delta "+strings.TrimSpace(delta), func() bool {
					cur := app.threadByID(active.ID)
					return cur != nil && len(cur.Messages) == 6 &&
						cur.Messages[5] == runningMsg && strings.Contains(cur.Messages[5].Text, strings.TrimSpace(delta))
				})

				cur := app.threadByID(active.ID)
				if cur.Messages[0] != unchanged {
					t.Fatal("unchanged message pointer was rebuilt during live streaming")
				}
				if &cur.Messages[0] != &sliceAfterStart[0] {
					t.Fatal("whole transcript slice was cloned during live streaming")
				}
				if cur.Messages[5] != runningMsg {
					t.Fatal("running assistant message pointer was replaced during live streaming")
				}
				if got := store.message(active.ID, "active-u1").revision; got != unchangedRevision {
					t.Fatalf("unchanged message revision moved during streaming: %d -> %d", unchangedRevision, got)
				}
				if got := store.thread(active.ID).ComposerDraft; got != "draft survives stream" {
					t.Fatalf("thread sidecar draft changed during streaming: %q", got)
				}

				if app.threadByID(idle.ID) != viewIdle || app.threadByID(idle.ID).Messages[0] != idleMsg {
					t.Fatal("idle thread view was rebuilt while another thread streamed")
				}
				if app.threadByID(repoThread.ID) != viewRepo || app.threadByID(repoThread.ID).Messages[0] != repoMsg {
					t.Fatal("repository thread view was rebuilt while another thread streamed")
				}
				if app.threadViewRevision(idle.ID) != idleThreadRev ||
					store.message(idle.ID, "idle-u1").revision != idleMsgRev ||
					app.threadViewRevision(repoThread.ID) != repoThreadRev ||
					store.message(repoThread.ID, "repo-u1").revision != repoMsgRev {
					t.Fatal("unaffected thread or message sidecar revision moved during streaming")
				}

				rowsAfter, _ := app.buildSidebarRows(pal)
				idleRowAfter, ok := findSidebarRowByKey(rowsAfter, "chat-"+idle.ID)
				if !ok {
					t.Fatalf("idle sidebar row missing after delta: %+v", rowsAfter)
				}
				if idleRowAfter != idleRowBefore {
					t.Fatalf("unaffected sidebar row was rebuilt during streaming: before=%+v after=%+v", idleRowBefore, idleRowAfter)
				}
				if idleRowAfter.thread != viewIdle {
					t.Fatal("unaffected sidebar row lost its cached thread pointer")
				}
				repoRowAfter, ok := findSidebarRowByKey(rowsAfter, "sess-"+repoThread.ID)
				if !ok {
					t.Fatalf("repo sidebar row missing after delta: %+v", rowsAfter)
				}
				if repoRowAfter != repoRowBefore || repoRowAfter.thread != viewRepo {
					t.Fatal("unaffected repository sidebar row was rebuilt during streaming")
				}
			}

			turn.finish()
			frameUntil(t, tester, "streamed turn finished", func() bool {
				cur := app.threadByID(active.ID)
				return cur != nil && cur.Status == StatusReady && len(cur.Messages) == 6 &&
					!cur.Messages[5].ThinkingLive && cur.Messages[5].Text == "alpha beta gamma delta"
			})
			canonical, err := app.workspaceReader().ThreadByID(active.ID)
			if err != nil || len(canonical.Messages) != 6 || canonical.Messages[5].Text != "alpha beta gamma delta" {
				t.Fatalf("canonical streamed thread = %+v, %v", canonical, err)
			}
			rowsFinal, _ := app.buildSidebarRows(pal)
			idleRowFinal, ok := findSidebarRowByKey(rowsFinal, "chat-"+idle.ID)
			if !ok || idleRowFinal != idleRowBefore || idleRowFinal.thread != viewIdle {
				t.Fatal("idle sidebar row changed when the streamed turn finished")
			}
		})
	}
}

func TestWorkspaceConcurrentStreamingKeepsSidecarsUIThreadConfined(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	runner := newDesktopEngineRunner()
	app.Runner = runner

	active, idle, _ := seedStreamingWorkspace(t, app)
	app.selectThread(active.ID)
	frameUntil(t, tester, "concurrent workspace rendered", func() bool {
		return tester.HasText("Second answer")
	})
	store := app.sidecarStore()
	viewIdle := app.threadByID(idle.ID)
	idleMsg := viewIdle.Messages[0]
	idleThreadRev := app.threadViewRevision(idle.ID)
	idleMsgRev := store.message(idle.ID, "idle-u1").revision
	activeUnchanged := app.threadByID(active.ID).Messages[0]
	activeUnchangedRev := store.message(active.ID, "active-u1").revision
	activeDraftBefore := "concurrent draft"

	// Start two Engine turns concurrently through the UI seam.
	tabA := app.activeTab()
	tabA.ComposerInput = "turn A"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tabA)
	turnA := nextDesktopEngineTurn(t, tester, runner)

	app.selectThread(idle.ID)
	frameUntil(t, tester, "second stream thread active", func() bool {
		return app.activeTab().ThreadID == idle.ID
	})
	tabB := app.activeTab()
	tabB.ComposerInput = "turn B"
	app.Sync()
	tester.Frame()
	app.sendMessageInTab(app.focusedPane(), tabB)
	turnB := nextDesktopEngineTurn(t, tester, runner)

	frameUntil(t, tester, "both concurrent turns running", func() bool {
		a := app.threadByID(active.ID)
		b := app.threadByID(idle.ID)
		return a != nil && b != nil && len(a.Messages) == 6 && len(b.Messages) == 4 &&
			a.Messages[5].ThinkingLive && b.Messages[3].ThinkingLive
	})
	activeRunningID := app.threadByID(active.ID).Messages[5].ID
	idleRunningID := app.threadByID(idle.ID).Messages[3].ID
	activeViewBefore := app.threadByID(active.ID)
	activeMsgBefore := activeViewBefore.Messages[5]
	idleViewBefore := app.threadByID(idle.ID)
	idleMsgBefore := idleViewBefore.Messages[3]
	activeSliceBefore := activeViewBefore.Messages
	idleSliceBefore := idleViewBefore.Messages
	tabA.ComposerInput = activeDraftBefore
	app.Sync()
	tester.Frame()
	if got := store.thread(active.ID).ComposerDraft; got != activeDraftBefore {
		t.Fatalf("active draft not stored in sidecar: %q", got)
	}
	runningMsgRevBefore := store.message(active.ID, activeRunningID).revision

	// Emit concurrent deltas from background goroutines. Engine publishes
	// observer callbacks to the UI context, so no Sidecar state may change
	// before a tester frame drains the UI queue.
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for _, chunk := range []string{"one ", "two ", "three"} {
			turnA.emitEvent(agent.Event{Kind: agent.EventText, Text: chunk})
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for _, chunk := range []string{"uno ", "dos ", "tres"} {
			turnB.emitEvent(agent.Event{Kind: agent.EventText, Text: chunk})
		}
	}()
	close(start)
	wg.Wait()

	// Canonical Engine state is already committed for both threads.
	canonA, err := app.workspaceReader().ThreadByID(active.ID)
	if err != nil || len(canonA.Messages) != 6 || canonA.Messages[5].Text != "one two three" {
		t.Fatalf("canonical concurrent A = %+v, %v", canonA, err)
	}
	canonB, err := app.workspaceReader().ThreadByID(idle.ID)
	if err != nil || len(canonB.Messages) != 4 || canonB.Messages[3].Text != "uno dos tres" {
		t.Fatalf("canonical concurrent B = %+v, %v", canonB, err)
	}

	// Before a frame, the UI-thread-confined Sidecars and views are unchanged.
	if got := app.threadByID(active.ID).Messages[5].Text; got != "" {
		t.Fatalf("background stream mutated the active view before a UI frame: %q", got)
	}
	if got := app.threadByID(idle.ID).Messages[3].Text; got != "" {
		t.Fatalf("background stream mutated the idle view before a UI frame: %q", got)
	}
	if got := store.message(active.ID, activeRunningID).revision; got != runningMsgRevBefore {
		t.Fatalf("background stream mutated a Sidecar revision before a UI frame: %d -> %d", runningMsgRevBefore, got)
	}
	if got := store.message(active.ID, "active-u1").revision; got != activeUnchangedRev {
		t.Fatalf("background stream mutated an unchanged Sidecar revision before a UI frame: %d -> %d", activeUnchangedRev, got)
	}

	frameUntil(t, tester, "concurrent deltas projected on UI thread", func() bool {
		a := app.threadByID(active.ID)
		b := app.threadByID(idle.ID)
		return a != nil && b != nil && a.Messages[5].Text == "one two three" &&
			b.Messages[3].Text == "uno dos tres"
	})

	if app.threadByID(active.ID) != activeViewBefore || app.threadByID(active.ID).Messages[5] != activeMsgBefore {
		t.Fatal("concurrent update replaced the active running message view")
	}
	if app.threadByID(idle.ID) != idleViewBefore || app.threadByID(idle.ID).Messages[3] != idleMsgBefore {
		t.Fatal("concurrent update replaced the second running message view")
	}
	if &app.threadByID(active.ID).Messages[0] != &activeSliceBefore[0] {
		t.Fatal("active transcript slice was cloned during concurrent streaming")
	}
	if &app.threadByID(idle.ID).Messages[0] != &idleSliceBefore[0] {
		t.Fatal("second transcript slice was cloned during concurrent streaming")
	}
	if app.threadByID(active.ID).Messages[0] != activeUnchanged {
		t.Fatal("active unchanged message pointer was rebuilt during concurrent streaming")
	}
	if got := store.message(active.ID, "active-u1").revision; got != activeUnchangedRev {
		t.Fatalf("active unchanged message revision moved during concurrent streaming: %d -> %d", activeUnchangedRev, got)
	}
	if store.thread(active.ID).ComposerDraft != activeDraftBefore {
		t.Fatalf("active composer draft lost during concurrent streaming: %q", store.thread(active.ID).ComposerDraft)
	}
	if app.threadByID(idle.ID).Messages[0] != idleMsg || store.message(idle.ID, "idle-u1").revision != idleMsgRev {
		t.Fatal("unchanged message on the second thread was rebuilt during concurrent streaming")
	}
	if app.threadViewRevision(idle.ID) == idleThreadRev {
		t.Fatal("changed second thread sidecar revision did not advance after UI projection")
	}
	if got := store.thread(active.ID).RunningMessageID; got != activeRunningID {
		t.Fatalf("active running message sidecar pointer = %q, want %q", got, activeRunningID)
	}
	if got := store.thread(idle.ID).RunningMessageID; got != idleRunningID {
		t.Fatalf("second running message sidecar pointer = %q, want %q", got, idleRunningID)
	}

	var finishWG sync.WaitGroup
	finishWG.Add(2)
	go func() { defer finishWG.Done(); turnA.finish() }()
	go func() { defer finishWG.Done(); turnB.finish() }()
	finishWG.Wait()
	frameUntil(t, tester, "concurrent turns finished", func() bool {
		a := app.threadByID(active.ID)
		b := app.threadByID(idle.ID)
		return a != nil && b != nil && a.Status == StatusReady && b.Status == StatusReady &&
			store.thread(active.ID).RunningMessageID == "" && store.thread(idle.ID).RunningMessageID == ""
	})
	if store.thread(active.ID).ComposerDraft != activeDraftBefore {
		t.Fatal("concurrent completion corrupted the active composer draft")
	}
}
