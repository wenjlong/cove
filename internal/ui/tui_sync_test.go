package coveui

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/harness"

	"github.com/egoist/mygo/ui"
)

type trackingCloseRunner struct {
	mu      sync.Mutex
	closed  []string
	reqs    []agent.RunRequest
	handles []*agent.RunHandle
}

func (r *trackingCloseRunner) Start(_ context.Context, req agent.RunRequest, _ func(agent.Event)) (*agent.RunHandle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reqs = append(r.reqs, req)
	done := make(chan struct{})
	var once sync.Once
	h := agent.NewRunHandle(func() { once.Do(func() { close(done) }) }, done)
	r.handles = append(r.handles, h)
	return h, nil
}

func (r *trackingCloseRunner) CloseThread(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = append(r.closed, id)
}

func (r *trackingCloseRunner) closedIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.closed))
	copy(out, r.closed)
	return out
}

func clickModeSegment(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	el, ok := tester.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatalf("mode segment button %q not found", label)
	}
	tester.ClickAt(ui.Point{X: el.Bounds.X + el.Bounds.W/2, Y: el.Bounds.Y + el.Bounds.H/2})
}

func seedTUIThread(t *testing.T, app *App, in core.Thread) *Thread {
	t.Helper()
	app.ensureEngine()
	th, err := app.workspaceMutator().RegisterThread(context.Background(), in)
	if err != nil {
		t.Fatalf("RegisterThread(%s): %v", in.ID, err)
	}
	app.renderReposFromWorkspace()
	app.renderThreadsFromEngine()
	app.selectThread(th.ID)
	return app.threadByID(th.ID)
}

func TestTUIToChatSyncIncrementalAndIdempotent(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			app, tester := newHeadlessApp(dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()
			runner := &trackingCloseRunner{}
			app.Runner = runner

			repo := seedThreadWorkspaceRepo(t, app, "repo-tui-sync", "TUI Sync")
			th := seedTUIThread(t, app, core.Thread{
				ID: "th-tui-sync", RepoID: repo.ID, RepoName: repo.Name,
				Title: "feat/tui-sync", Branch: "feat/tui-sync",
				WorktreePath: filepath.Join(repo.Path, "tui-sync"), Workspace: "worktree",
				Provider: "claude", SessionID: "mock-session-sync-1", Status: "ready",
				Messages: []core.Message{
					{ID: "msg-orig-u1", Role: "user", Text: "Initial prompt from Chat"},
					{ID: "msg-orig-a1", Role: "assistant", Text: "Initial reply from Chat.", WorkDuration: "3s", Usage: &config.SavedUsage{TotalTokens: 120}},
				},
			})
			frameUntil(t, tester, "seeded TUI thread rendered", func() bool {
				return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
			})
			origReply := th.Messages[1]

			var mu sync.Mutex
			snapshot := harness.SessionTranscript{
				Ref: harness.SessionRef{ID: th.SessionID},
				Turns: []agent.SessionTurn{
					{IsUser: true, Text: "Initial prompt from Chat"},
					{IsUser: false, Text: "Initial reply from Chat."},
					{IsUser: true, Text: "Follow-up sent inside TUI"},
					{
						IsUser:    false,
						Text:      "Completed inside TUI.",
						Reasoning: []string{"Checking project tests."},
						Tools: []agent.SessionToolCall{{
							ID:     "tool-tui-1",
							Kind:   "command",
							Action: agent.ToolActionCommand,
							Target: "go test ./...",
							Label:  "go test ./...",
							Detail: "PASS",
						}},
					},
				},
			}
			app.loadSessionTranscript = func(_ context.Context, req tuiSessionRequest) (harness.SessionTranscript, error) {
				if req.SessionID != "mock-session-sync-1" || req.Harness != harness.ID(agent.ProviderClaude) {
					t.Errorf("unexpected history request: %+v", req)
				}
				mu.Lock()
				defer mu.Unlock()
				return snapshot, nil
			}
			app.Sync()
			tester.Frame()

			prevGen := th.cacheGeneration
			clickModeSegment(t, tester, "TUI")
			if app.activeTab().ViewMode != 1 {
				t.Fatalf("expected TUI ViewMode 1, got %d", app.activeTab().ViewMode)
			}
			if th.cacheGeneration == "" || th.cacheGeneration == prevGen {
				t.Fatalf("expected cacheGeneration to rotate on TUI launch, got %q", th.cacheGeneration)
			}
			// TUI entry closes the warm worker off the UI thread.
			frameUntil(t, tester, "close warm worker", func() bool { return len(runner.closedIDs()) > 0 })
			closed := runner.closedIDs()
			if len(closed) != 1 || closed[0] != th.ID {
				t.Fatalf("expected warm worker CloseThread(%q), got %v", th.ID, closed)
			}

			// Switch back to Chat and verify incremental merge.
			clickModeSegment(t, tester, "Chat")
			frameUntil(t, tester, "sync TUI turns into Chat", func() bool { return len(th.Messages) == 4 })

			if th.Messages[1] != origReply || th.Messages[1].WorkDuration != "3s" || th.Messages[1].Usage.TotalTokens != 120 {
				t.Fatalf("existing Chat message metadata was lost: %+v", th.Messages[1])
			}
			if !th.Messages[2].IsUser || th.Messages[2].Text != "Follow-up sent inside TUI" {
				t.Fatalf("synced user turn = %+v", th.Messages[2])
			}
			if th.Messages[3].IsUser || th.Messages[3].Text != "Completed inside TUI." {
				t.Fatalf("synced assistant turn = %+v", th.Messages[3])
			}
			if th.Messages[3].Reasoning == nil || len(th.Messages[3].Reasoning.Steps) != 1 {
				t.Fatalf("synced thinking missing: %+v", th.Messages[3].Reasoning)
			}
			if th.Messages[3].Tools == nil || len(th.Messages[3].Tools.Items) != 2 {
				t.Fatalf("expected reasoning + tool item in Tools group, got %+v", th.Messages[3].Tools)
			}
			tester.Frame()
			if !tester.HasText("Follow-up sent inside TUI") || !tester.HasText("Completed inside TUI.") {
				t.Fatal("synced TUI turns did not render in Chat view")
			}

			// Re-entering TUI and adding a third turn appends without duplicating prior turns.
			mu.Lock()
			snapshot.Turns = append(snapshot.Turns,
				agent.SessionTurn{IsUser: true, Text: "Third turn in TUI"},
				agent.SessionTurn{IsUser: false, Text: "Third reply in TUI."},
			)
			mu.Unlock()
			clickModeSegment(t, tester, "TUI")
			clickModeSegment(t, tester, "Chat")
			frameUntil(t, tester, "sync third turn", func() bool { return len(th.Messages) == 6 })
			if th.Messages[4].Text != "Third turn in TUI" || th.Messages[5].Text != "Third reply in TUI." {
				t.Fatalf("unexpected third turn messages: %+v %+v", th.Messages[4], th.Messages[5])
			}

			// Switching again with unchanged transcript is idempotent.
			clickModeSegment(t, tester, "TUI")
			clickModeSegment(t, tester, "Chat")
			tester.Frame()
			if len(th.Messages) != 6 {
				t.Fatalf("idempotent resync duplicated messages: got %d", len(th.Messages))
			}
		})
	}
}

func TestTUIToChatSyncUpdatesGrowingTailTurn(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-growing", "Growing")
	th := seedTUIThread(t, app, core.Thread{
		ID: "th-growing", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Growing", Branch: "feat/growing",
		WorktreePath: filepath.Join(repo.Path, "growing"), Workspace: "worktree",
		Provider: "claude", SessionID: "mock-growing-1", Status: "ready",
	})
	frameUntil(t, tester, "seeded growing thread rendered", func() bool {
		return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
	})

	callCount := 0
	app.loadSessionTranscript = func(_ context.Context, _ tuiSessionRequest) (harness.SessionTranscript, error) {
		callCount++
		if callCount == 1 {
			return harness.SessionTranscript{
				Ref: harness.SessionRef{ID: "mock-growing-1"},
				Turns: []agent.SessionTurn{
					{IsUser: true, Text: "Run diagnostics"},
					{IsUser: false, Text: "Running checks..."},
				},
			}, nil
		}
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: "mock-growing-1"},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Run diagnostics"},
				{
					IsUser: false,
					Text:   "Running checks...\n\nAll checks passed.",
					Tools: []agent.SessionToolCall{{
						ID:     "diag-1",
						Kind:   "command",
						Action: agent.ToolActionCommand,
						Target: "go vet ./...",
						Label:  "go vet ./...",
					}},
				},
			},
		}, nil
	}
	app.Sync()
	tester.Frame()

	clickModeSegment(t, tester, "TUI")
	clickModeSegment(t, tester, "Chat")
	frameUntil(t, tester, "initial partial sync", func() bool { return len(th.Messages) == 2 })

	clickModeSegment(t, tester, "TUI")
	clickModeSegment(t, tester, "Chat")
	frameUntil(t, tester, "updated tail turn", func() bool {
		return len(th.Messages) == 2 && th.Messages[1].Text == "Running checks...\n\nAll checks passed."
	})
	if th.Messages[1].Tools == nil || len(th.Messages[1].Tools.Items) != 1 {
		t.Fatalf("expected updated tail tools, got %+v", th.Messages[1].Tools)
	}
}

func TestTUIToChatSyncFreshSessionDiscoveryAndTitleUpgrade(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-fresh", "Fresh")
	th := seedTUIThread(t, app, core.Thread{
		ID: "th-fresh", RepoID: repo.ID, RepoName: repo.Name,
		Title: "fresh-tui", Branch: "feat/fresh-tui",
		WorktreePath: filepath.Join(repo.Path, "fresh"), Workspace: "worktree",
		Provider: "codex", SessionID: "", Status: "ready",
	})
	frameUntil(t, tester, "seeded fresh thread rendered", func() bool {
		return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
	})

	var gotReq tuiSessionRequest
	app.loadSessionTranscript = func(_ context.Context, req tuiSessionRequest) (harness.SessionTranscript, error) {
		gotReq = req
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: "codex-discovered-9"},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Implement health endpoint"},
				{IsUser: false, Text: "Added /healthz handler."},
			},
		}, nil
	}
	app.Sync()
	tester.Frame()

	clickModeSegment(t, tester, "TUI")
	clickModeSegment(t, tester, "Chat")
	frameUntil(t, tester, "discover fresh session", func() bool { return th.SessionID == "codex-discovered-9" && len(th.Messages) == 2 })

	if gotReq.DiscoveredAfter.IsZero() {
		t.Fatal("expected DiscoveredAfter to be populated for fresh TUI session")
	}
	if th.Title != "Implement health endpoint" {
		t.Fatalf("Title = %q, want upgraded prompt title", th.Title)
	}
}

func TestTUIToChatSyncCancelledByNewChatTurn(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	runner := &trackingCloseRunner{}
	app.Runner = runner

	th := seedTUIThread(t, app, core.Thread{
		ID: "th-cancel-sync", Title: "Cancel sync", Branch: "feat/cancel",
		Workspace: "quick", Provider: "claude", SessionID: "mock-cancel-sync", Status: "ready",
	})
	frameUntil(t, tester, "seeded cancel thread rendered", func() bool {
		return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
	})
	tab := app.activeTab()

	started := make(chan struct{})
	release := make(chan struct{})
	cancelledCh := make(chan bool, 1)
	var startOnce sync.Once
	app.loadSessionTranscript = func(ctx context.Context, _ tuiSessionRequest) (harness.SessionTranscript, error) {
		startOnce.Do(func() { close(started) })
		<-release
		select {
		case cancelledCh <- ctx.Err() != nil:
		default:
		}
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: "mock-cancel-sync"},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Stale TUI turn"},
				{IsUser: false, Text: "Stale TUI reply"},
			},
		}, nil
	}
	app.Sync()
	tester.Frame()

	clickModeSegment(t, tester, "TUI")
	clickModeSegment(t, tester, "Chat")
	<-started

	// User starts a new Chat turn before the async TUI sync completes.
	app.sendOrQueuePrompt(tab, th, "Live chat message", nil, nil)
	frameUntil(t, tester, "in-flight TUI sync cancelled by new Chat turn", func() bool {
		return th.cancelTUISync == nil
	})
	close(release)
	cancelled := <-cancelledCh
	tester.Frame()

	if !cancelled {
		t.Fatal("expected starting a new Chat turn to cancel the in-flight TUI sync")
	}
	if len(th.Messages) != 2 || th.Messages[0].Text != "Live chat message" {
		t.Fatalf("stale TUI sync overwrote active Chat turn: %+v", th.Messages)
	}
	if err := app.workspaceMutator().CancelThread(th.ID); err != nil {
		t.Fatalf("cancel active chat turn: %v", err)
	}
}

func TestTUIStopHookTriggersSyncWhenViewingChat(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-stop-hook", "Stop Hook")
	th := seedTUIThread(t, app, core.Thread{
		ID: "th-stop-hook", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Stop hook", Branch: "feat/stop-hook",
		WorktreePath: filepath.Join(repo.Path, "stop-hook"), Workspace: "worktree",
		Provider: "claude", SessionID: "", Status: "ready",
	})
	frameUntil(t, tester, "seeded stop-hook thread rendered", func() bool {
		return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
	})
	app.ensureAgentTUI(th, false)
	th.agentTermToken = "mock-tok-1"

	app.loadSessionTranscript = func(_ context.Context, req tuiSessionRequest) (harness.SessionTranscript, error) {
		if req.SessionID != "sess-from-stop-hook" {
			return harness.SessionTranscript{}, nil
		}
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: req.SessionID},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Prompt finished after switching to Chat"},
				{IsUser: false, Text: "Hook-triggered reply."},
			},
		}, nil
	}
	app.Sync()
	tester.Frame()

	app.handleHookEvent(agent.HookEvent{
		ThreadID:     th.ID,
		EventName:    "Stop",
		SessionID:    "sess-from-stop-hook",
		SessionToken: "mock-tok-1",
	})
	frameUntil(t, tester, "hook triggers TUI sync", func() bool {
		return th.SessionID == "sess-from-stop-hook" && len(th.Messages) == 2
	})
}

func TestTUIToChatSyncUpdatesLateToolDetailAndPreservesOpenState(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-open-state", "Open State")
	th := seedTUIThread(t, app, core.Thread{
		ID: "th-open-state", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Open state", Branch: "feat/open-state",
		WorktreePath: filepath.Join(repo.Path, "open-state"), Workspace: "worktree",
		Provider: "claude", SessionID: "mock-open-state", Status: "ready",
	})
	frameUntil(t, tester, "seeded open-state thread rendered", func() bool {
		return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
	})

	callCount := 0
	app.loadSessionTranscript = func(_ context.Context, _ tuiSessionRequest) (harness.SessionTranscript, error) {
		callCount++
		detail, failed := "", false
		if callCount > 1 {
			detail, failed = "FAIL: mock error", true
		}
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: "mock-open-state"},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Run diagnostics"},
				{
					IsUser:    false,
					Text:      "Checking status",
					Reasoning: []string{"Inspecting"},
					Tools: []agent.SessionToolCall{{
						ID: "tc-1", Kind: "command", Label: "Run tests", Detail: detail, Failed: failed,
					}},
				},
			},
		}, nil
	}
	app.Sync()
	tester.Frame()

	clickModeSegment(t, tester, "TUI")
	clickModeSegment(t, tester, "Chat")
	frameUntil(t, tester, "initial open-state sync", func() bool { return len(th.Messages) == 2 })
	msg := th.Messages[1]
	if msg.Tools == nil || msg.Reasoning == nil {
		t.Fatalf("expected tools and reasoning after initial sync: %+v", msg)
	}
	msg.Tools.Open = true
	msg.Reasoning.Open = true
	for _, it := range msg.Tools.Items {
		if it.ID == "tc-1" {
			it.Open = true
		}
	}

	clickModeSegment(t, tester, "TUI")
	clickModeSegment(t, tester, "Chat")
	frameUntil(t, tester, "late tool detail update", func() bool {
		if len(th.Messages) != 2 || th.Messages[1].Tools == nil {
			return false
		}
		for _, it := range th.Messages[1].Tools.Items {
			if it.ID == "tc-1" {
				return it.Detail == "FAIL: mock error" && it.Failed
			}
		}
		return false
	})
	updated := th.Messages[1]
	if !updated.Tools.Open || !updated.Reasoning.Open {
		t.Fatalf("expected expanded disclosure state preserved, got tools.Open=%v reasoning.Open=%v", updated.Tools.Open, updated.Reasoning.Open)
	}
	var found *ToolCallItem
	for _, it := range updated.Tools.Items {
		if it.ID == "tc-1" {
			found = it
		}
	}
	if found == nil || found.Detail != "FAIL: mock error" || !found.Failed || !found.Open {
		t.Fatalf("expected tool tc-1 updated with detail/failed and Open=true, got %+v", found)
	}
}

func TestTUIStopHookDoesNotForceScrollBottomOnExistingChat(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-bg-stop", "BG Stop")
	th := seedTUIThread(t, app, core.Thread{
		ID: "th-bg-stop", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Background stop", Branch: "feat/bg-stop",
		WorktreePath: filepath.Join(repo.Path, "bg-stop"), Workspace: "worktree",
		Provider: "claude", SessionID: "sess-existing", Status: "ready",
		Messages: []core.Message{
			{ID: "m-1", Role: "user", Text: "Initial prompt"},
			{ID: "m-2", Role: "assistant", Text: "Initial reply"},
		},
	})
	frameUntil(t, tester, "seeded background stop thread rendered", func() bool {
		return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
	})
	tab := app.activeTab()
	app.ensureAgentTUI(th, false)
	th.agentTermToken = "mock-tok-bg"
	tab.ForceScrollBottom = false

	app.loadSessionTranscript = func(_ context.Context, req tuiSessionRequest) (harness.SessionTranscript, error) {
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: req.SessionID},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Initial prompt"},
				{IsUser: false, Text: "Initial reply"},
				{IsUser: true, Text: "Follow-up from TUI"},
				{IsUser: false, Text: "Background reply."},
			},
		}, nil
	}
	app.Sync()
	tester.Frame()

	app.handleHookEvent(agent.HookEvent{
		ThreadID:     th.ID,
		EventName:    "Stop",
		SessionID:    "sess-existing",
		SessionToken: "mock-tok-bg",
	})
	frameUntil(t, tester, "background hook appends turns", func() bool {
		return len(th.Messages) == 4
	})
	if tab.ForceScrollBottom {
		t.Fatal("expected background Stop-hook sync not to force-scroll an existing Chat conversation to bottom")
	}
}

func TestAppCloseSyncsTUIAndPersistsAcrossRestart(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app := NewApp()
	app.DisableLiveTerminal()
	app.PrefsPath = prefsPath
	app.ShowOnboarding = false
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-close-sync", "Close Sync")
	worktree := t.TempDir()
	th := seedTUIThread(t, app, core.Thread{
		ID: "th-close-sync", RepoID: repo.ID, RepoName: repo.Name,
		Title: "mock-update", Branch: "feat/mock-update",
		WorktreePath: worktree, Workspace: "worktree",
		Provider: "antigravity", SessionID: "", Status: "ready",
	})

	app.loadSessionTranscript = func(_ context.Context, req tuiSessionRequest) (harness.SessionTranscript, error) {
		if req.Harness != harness.ID(agent.ProviderAntigravity) || req.DiscoveredAfter.IsZero() {
			t.Errorf("unexpected close-time sync request: %+v", req)
		}
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: "agy-discovered-on-close"},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Investigate update restart loss"},
				{IsUser: false, Text: "Recovered session before shutdown."},
			},
		}, nil
	}

	// Simulate starting a fresh TUI and immediately updating/restarting Cove
	// without ever clicking back to the Chat tab.
	app.ensureAgentTUI(th, false)
	app.Close()

	if th.SessionID != "agy-discovered-on-close" {
		t.Fatalf("Close did not capture TUI session ID: got %q", th.SessionID)
	}
	if len(th.Messages) != 2 {
		t.Fatalf("Close did not sync TUI turns: got %d", len(th.Messages))
	}

	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("load persisted prefs: %v", err)
	}
	reopened := NewApp()
	reopened.DisableLiveTerminal()
	reopened.ApplyPreferences(prefsPath, loaded)
	restored := reopened.threadByID(th.ID)
	if restored == nil {
		t.Fatalf("restored thread %q missing after restart", th.ID)
	}
	if restored.SessionID != "agy-discovered-on-close" {
		t.Fatalf("restored SessionID = %q", restored.SessionID)
	}
	if restored.Title != "Investigate update restart loss" {
		t.Fatalf("restored Title = %q", restored.Title)
	}
	if len(restored.Messages) != 2 || restored.Messages[1].Text != "Recovered session before shutdown." {
		t.Fatalf("restored Messages = %+v", restored.Messages)
	}
	if !restored.tuiStartedAt.IsZero() || restored.tuiUsed {
		t.Fatalf("expected clean TUI recovery flag cleared after close sync, got used=%v started=%v", restored.tuiUsed, restored.tuiStartedAt)
	}
}

func TestStartupRecoversCrashedTUISessionFromPersistedTimestamp(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	started := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Millisecond)
	saved := config.Preferences{
		Onboarded: true,
		Threads: []config.SavedThread{{
			ID:           "th-crashed-tui",
			Title:        "mock-crash",
			Branch:       "feat/mock-crash",
			WorktreePath: t.TempDir(),
			Workspace:    string(WorkspaceWorktree),
			Provider:     string(ProviderAntigravity),
			ModelLabel:   "Antigravity",
			TUIStartedAt: started.Format(time.RFC3339Nano),
		}},
	}
	if err := config.Save(prefsPath, saved); err != nil {
		t.Fatal(err)
	}

	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.ApplyPreferences(prefsPath, saved)
	th := app.threadByID("th-crashed-tui")
	if th == nil || !th.tuiUsed || th.tuiStartedAt.IsZero() {
		t.Fatalf("expected persisted TUIStartedAt restored on startup, got %+v", th)
	}

	app.loadSessionTranscript = func(_ context.Context, req tuiSessionRequest) (harness.SessionTranscript, error) {
		if req.DiscoveredAfter.IsZero() {
			t.Errorf("expected persisted DiscoveredAfter passed on startup recovery")
		}
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: "agy-crash-recovered"},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Work before abrupt restart"},
				{IsUser: false, Text: "Recovered automatically on startup."},
			},
		}, nil
	}
	app.syncPendingTUIThreadsOnStartup()
	frameUntil(t, tester, "startup recovers crashed TUI", func() bool {
		return th.SessionID == "agy-crash-recovered" && len(th.Messages) == 2
	})
	if th.Title != "Work before abrupt restart" {
		t.Fatalf("Title = %q", th.Title)
	}
}

func TestLinkSessionSyncsTranscriptIntoChat(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	repo := seedThreadWorkspaceRepo(t, app, "repo-link-session", "Link Session")
	th := seedTUIThread(t, app, core.Thread{
		ID: "th-link-session", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Linked thread", Branch: "feat/linked-thread",
		WorktreePath: t.TempDir(), Workspace: "worktree",
		Provider: "antigravity", SessionID: "", Status: "ready",
	})
	frameUntil(t, tester, "seeded link-session thread rendered", func() bool {
		return app.activeTab() != nil && app.activeTab().ThreadID == th.ID
	})

	app.loadSessionTranscript = func(_ context.Context, req tuiSessionRequest) (harness.SessionTranscript, error) {
		if req.SessionID != "ses-linked-42" {
			return harness.SessionTranscript{}, nil
		}
		return harness.SessionTranscript{
			Ref: harness.SessionRef{ID: req.SessionID},
			Turns: []agent.SessionTurn{
				{IsUser: true, Text: "Recovered linked prompt"},
				{IsUser: false, Text: "Recovered linked answer."},
			},
		}, nil
	}
	app.Sync()
	tester.Frame()

	clickModeSegment(t, tester, "TUI")
	if err := tester.Click("Link session"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(260 * time.Millisecond)
	tester.Type("ses-linked-42")
	tester.Key(0, ui.KeyEnter)
	frameUntil(t, tester, "linked session syncs into Chat", func() bool {
		return th.SessionID == "ses-linked-42" && len(th.Messages) == 2
	})
}
