package coveui

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"cove/internal/agent"
	"cove/internal/config"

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
	h := agent.NewRunHandle(nil, make(chan struct{}))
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

func TestTUIToChatSyncIncrementalAndIdempotent(t *testing.T) {
	for _, dark := range []bool{false, true} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			app, tester := newHeadlessApp(dark, "en")
			runner := &trackingCloseRunner{}
			app.Runner = runner

			th := app.activeThread()
			th.IsDemo = false
			th.Provider = ProviderClaude
			th.SessionID = "mock-session-sync-1"
			th.Status = StatusReady
			origReply := &Message{
				ID:           "msg-orig-a1",
				Text:         "Initial reply from Chat.",
				WorkDuration: "3s",
				Usage:        &MessageUsage{TotalTokens: 120},
			}
			th.Messages = []*Message{
				{ID: "msg-orig-u1", IsUser: true, Text: "Initial prompt from Chat"},
				origReply,
			}

			var mu sync.Mutex
			snapshot := agent.SessionTranscript{
				SessionID: th.SessionID,
				Turns: []agent.SessionTurn{
					{IsUser: true, Text: "Initial prompt from Chat"},
					{IsUser: false, Text: "Initial reply from Chat."},
					{IsUser: true, Text: "Follow-up sent inside TUI"},
					{
						IsUser:   false,
						Text:     "Completed inside TUI.",
						Thinking: []string{"Checking project tests."},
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
			app.loadSessionTranscript = func(_ context.Context, req agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
				if req.SessionID != "mock-session-sync-1" || req.Provider != agent.ProviderClaude {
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
	th := app.activeThread()
	th.IsDemo = false
	th.SessionID = "mock-growing-1"
	th.Messages = nil
	th.Status = StatusReady

	callCount := 0
	app.loadSessionTranscript = func(_ context.Context, _ agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
		callCount++
		if callCount == 1 {
			return agent.SessionTranscript{
				SessionID: "mock-growing-1",
				Turns: []agent.SessionTurn{
					{IsUser: true, Text: "Run diagnostics"},
					{IsUser: false, Text: "Running checks..."},
				},
			}, nil
		}
		return agent.SessionTranscript{
			SessionID: "mock-growing-1",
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
	th := app.activeThread()
	th.IsDemo = false
	th.Provider = ProviderCodex
	th.SessionID = ""
	th.Branch = "feat/fresh-tui"
	th.Title = th.shortBranch()
	th.Messages = nil
	th.Status = StatusReady

	var gotReq agent.SessionHistoryRequest
	app.loadSessionTranscript = func(_ context.Context, req agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
		gotReq = req
		return agent.SessionTranscript{
			SessionID: "codex-discovered-9",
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
	runner := &trackingCloseRunner{}
	app.Runner = runner

	th, tab := app.activeThread(), app.activeTab()
	th.IsDemo = false
	th.Workspace = WorkspaceQuick
	th.WorktreePath = ""
	th.SessionID = "mock-cancel-sync"
	th.Messages = nil
	th.Status = StatusReady

	started := make(chan struct{})
	release := make(chan struct{})
	cancelledCh := make(chan bool, 1)
	app.loadSessionTranscript = func(ctx context.Context, _ agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
		close(started)
		<-release
		cancelledCh <- ctx.Err() != nil
		return agent.SessionTranscript{
			SessionID: "mock-cancel-sync",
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
	close(release)
	cancelled := <-cancelledCh
	tester.Frame()

	if !cancelled {
		t.Fatal("expected starting a new Chat turn to cancel the in-flight TUI sync")
	}
	if len(th.Messages) != 2 || th.Messages[0].Text != "Live chat message" {
		t.Fatalf("stale TUI sync overwrote active Chat turn: %+v", th.Messages)
	}
}

func TestTUIStopHookTriggersSyncWhenViewingChat(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	th := app.activeThread()
	th.IsDemo = false
	th.Provider = ProviderClaude
	th.SessionID = ""
	th.Messages = nil
	th.Status = StatusReady
	th.tuiUsed = true
	th.agentTermToken = "mock-tok-1"

	app.loadSessionTranscript = func(_ context.Context, req agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
		if req.SessionID != "sess-from-stop-hook" {
			return agent.SessionTranscript{}, nil
		}
		return agent.SessionTranscript{
			SessionID: req.SessionID,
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

func TestUpdateSyncedAssistantMessageUpdatesLateToolDetailAndPreservesOpenState(t *testing.T) {
	app, _ := newHeadlessApp(false, "en")
	msg := &Message{
		ID:        "msg-tui-a-1",
		Text:      "Checking status",
		tuiSynced: true,
		Reasoning: &ReasoningBlock{ID: "rs-1", Steps: []string{"Inspecting"}, Open: true},
		Tools: &ToolCallGroup{
			ID:   "tg-1",
			Open: true,
			Items: []*ToolCallItem{
				{ID: "rs-item-1", Kind: "reasoning", Detail: "Inspecting"},
				{ID: "tc-1", Kind: "command", Label: "Run tests", Detail: "", Open: true},
			},
		},
	}

	updated := app.updateSyncedAssistantMessage(msg, agent.SessionTurn{
		Text:     "Checking status",
		Thinking: []string{"Inspecting"},
		Tools: []agent.SessionToolCall{
			{ID: "tc-1", Kind: "command", Label: "Run tests", Detail: "FAIL: mock error", Failed: true},
		},
	})
	if !updated {
		t.Fatal("expected late tool Detail/Failed update to refresh synced assistant message")
	}
	if !msg.Tools.Open || !msg.Reasoning.Open {
		t.Fatalf("expected expanded disclosure state preserved, got tools.Open=%v reasoning.Open=%v", msg.Tools.Open, msg.Reasoning.Open)
	}
	var found *ToolCallItem
	for _, it := range msg.Tools.Items {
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
	th := app.activeThread()
	tab := app.activeTab()
	th.IsDemo = false
	th.Provider = ProviderClaude
	th.SessionID = "sess-existing"
	th.Messages = []*Message{
		{ID: "m-1", IsUser: true, Text: "Initial prompt"},
		{ID: "m-2", IsUser: false, Text: "Initial reply"},
	}
	th.Status = StatusReady
	th.tuiUsed = true
	th.agentTermToken = "mock-tok-bg"
	tab.ForceScrollBottom = false

	app.loadSessionTranscript = func(_ context.Context, req agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
		return agent.SessionTranscript{
			SessionID: req.SessionID,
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
	for _, r := range app.repos() {
		promoteTestRepoReal(t, app, r.ID)
	}

	th := app.activeThread()
	th.IsDemo = false
	th.WorktreePath = t.TempDir()
	th.Provider = ProviderAntigravity
	th.Branch = "feat/mock-update"
	th.Title = th.shortBranch()
	th.SessionID = ""
	th.Messages = nil
	th.Status = StatusReady

	app.loadSessionTranscript = func(_ context.Context, req agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
		if req.Provider != agent.ProviderAntigravity || req.DiscoveredAfter.IsZero() {
			t.Errorf("unexpected close-time sync request: %+v", req)
		}
		return agent.SessionTranscript{
			SessionID: "agy-discovered-on-close",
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
	app.ApplyPreferences(prefsPath, saved)
	th := app.threadByID("th-crashed-tui")
	if th == nil || !th.tuiUsed || th.tuiStartedAt.IsZero() {
		t.Fatalf("expected persisted TUIStartedAt restored on startup, got %+v", th)
	}

	app.loadSessionTranscript = func(_ context.Context, req agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
		if req.DiscoveredAfter.IsZero() {
			t.Errorf("expected persisted DiscoveredAfter passed on startup recovery")
		}
		return agent.SessionTranscript{
			SessionID: "agy-crash-recovered",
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
	th := app.activeThread()
	th.IsDemo = false
	th.WorktreePath = t.TempDir()
	th.Provider = ProviderAntigravity
	th.SessionID = ""
	th.Messages = nil
	th.Status = StatusReady

	app.loadSessionTranscript = func(_ context.Context, req agent.SessionHistoryRequest) (agent.SessionTranscript, error) {
		if req.SessionID != "ses-linked-42" {
			return agent.SessionTranscript{}, nil
		}
		return agent.SessionTranscript{
			SessionID: req.SessionID,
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
