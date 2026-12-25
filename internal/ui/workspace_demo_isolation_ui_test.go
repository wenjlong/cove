package coveui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cove/internal/agent"
	"cove/internal/core"

	"github.com/egoist/mygo"
)

func seedSyntheticDemoWorkspace(app *App, repoID, repoName, threadID, threadTitle, prompt, reply string) {
	demo := newDemoWorkspaceAdapter()
	demo.seedRepo(core.Repo{ID: repoID, Name: repoName, Path: "/synthetic/" + repoID, BaseBranch: "main"})
	demo.seedThread(core.Thread{
		ID: threadID, RepoID: repoID, RepoName: repoName, Title: threadTitle,
		Branch: "feat/synthetic-demo", BaseBranch: "main",
		WorktreePath: "/synthetic/" + repoID + "/.worktrees/demo",
		Provider:     string(ProviderClaude), Status: "ready",
		Messages: []core.Message{
			{ID: threadID + "-u", Role: "user", Text: prompt},
			{ID: threadID + "-a", Role: "assistant", Text: reply},
		},
	})
	app.wsMu.Lock()
	app.ws = newCompositeWorkspace(demo)
	app.wsMu.Unlock()
	app.sidecars = newSidecarStore()
	app.reconciledIndexRevision = 0
	app.reconcileWorkspaceInvalidation(true)
	app.resetChatPanes()
	app.selectThread(threadID)
}

func TestWorkspaceSyntheticDemoWorkspaceRendersThroughCompositeLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			seedSyntheticDemoWorkspace(app, "demo-repo", "Synthetic Demo Repo", "demo-th", "Synthetic Demo Thread", "Demo prompt", "Demo reply")
			frameUntil(t, tester, "synthetic demo workspace rendered", func() bool {
				return tester.HasText("Synthetic Demo Repo") && tester.HasText("Synthetic Demo Thread") &&
					tester.HasText("Demo prompt") && tester.HasText("Demo reply")
			})
			if !app.workspaceAdapter().ownsDemoRepo("demo-repo") || !app.workspaceAdapter().ownsDemoThread("demo-th") {
				t.Fatal("synthetic demo workspace did not route through demo adapter ownership")
			}
			if app.engineSnapshot() != nil {
				t.Fatalf("rendering synthetic demo workspace created Engine state: %+v", app.engineSnapshot().Snapshot())
			}
			th := app.activeThread()
			if th == nil || th.ID != "demo-th" {
				t.Fatalf("active demo thread = %+v", th)
			}
		})
	}
}

func TestWorkspaceUIDemoFixtureInteractionsStayInLocalAdapterLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			var notifications []mygo.NotificationOptions
			app.notifyFunc = func(opts mygo.NotificationOptions) {
				notifications = append(notifications, opts)
			}
			th := app.activeThread()
			if th == nil || !app.workspaceAdapter().ownsDemoThread(th.ID) {
				t.Fatalf("expected seeded demo fixture thread, got %+v", th)
			}

			// Rename, permission, and pin through typed semantic UI mutations.
			if updated, ok := app.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
				return ws.RenameThread(context.Background(), th.ID, "Demo rename")
			}); !ok || updated.CustomTitle != "Demo rename" {
				t.Fatalf("demo rename through seam = %+v, ok=%v", updated, ok)
			}
			applyThreadTitleView(th, mustThreadByID(t, app, th.ID))
			if !app.setThreadPermissionUI(th, string(agent.ModePlan)) {
				t.Fatal("demo permission mutation failed")
			}
			if updated, ok := app.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
				return ws.SetThreadPinned(context.Background(), th.ID, true)
			}); !ok || !updated.Pinned {
				t.Fatalf("demo pin mutation = %+v, ok=%v", updated, ok)
			} else {
				th.Pinned = updated.Pinned
				app.markThreadViewSynced(th.ID)
			}
			canonical, err := app.workspaceReader().ThreadByID(th.ID)
			if err != nil || canonical.CustomTitle != "Demo rename" || canonical.PermissionMode != agent.ModePlan || !canonical.Pinned {
				t.Fatalf("demo canonical after UI mutations = %+v, %v", canonical, err)
			}

			// Queue mutations route to the demo adapter only.
			if _, ok := app.addQueuedMessage(th, QueuedMessage{Text: "demo queued"}); !ok {
				t.Fatal("demo queue add failed")
			}
			canonical, err = app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.QueuedMessages) != 1 || canonical.QueuedMessages[0].Text != "demo queued" {
				t.Fatalf("demo canonical queue = %+v, %v", canonical.QueuedMessages, err)
			}

			// Sending a preview prompt stays local and commits to the demo adapter.
			before := len(th.Messages)
			tab := app.activeTab()
			tab.ComposerInput = "demo follow-up"
			app.Sync()
			tester.Frame()
			app.sendMessageInTab(app.focusedPane(), tab)
			app.Sync()
			tester.Frame()
			frameUntil(t, tester, "demo preview follow-up rendered", func() bool {
				return len(th.Messages) >= before+2 && tester.HasText("demo follow-up")
			})
			canonical, err = app.workspaceReader().ThreadByID(th.ID)
			if err != nil || len(canonical.Messages) < before+2 || canonical.Messages[len(canonical.Messages)-2].Text != "demo follow-up" {
				t.Fatalf("demo canonical transcript after send = %+v, %v", canonical.Messages, err)
			}

			// Resolve a seeded pending approval through the demo adapter.
			ap := th.pendingApproval()
			if ap == nil {
				t.Fatal("expected seeded pending demo approval")
			}
			if !app.resolveApproval(th, th.Messages[len(th.Messages)-1], ap, agent.ApprovalAllowOnce) {
				t.Fatal("demo approval resolution failed")
			}
			canonical, err = app.workspaceReader().ThreadByID(th.ID)
			if err != nil {
				t.Fatal(err)
			}
			approved := false
			for _, msg := range canonical.Messages {
				for _, saved := range msg.Approvals {
					if saved.Decision == "approved" {
						approved = true
					}
				}
			}
			if !approved {
				t.Fatalf("demo canonical approval history = %+v", canonical.Messages)
			}
			if pending := app.workspaceReader().PendingApprovals(th.ID); len(pending) != 0 {
				t.Fatalf("demo pending approvals remained: %+v", pending)
			}

			if eng := app.engineSnapshot(); eng != nil {
				snap := eng.Snapshot()
				if len(snap.Repos) != 0 || len(snap.Threads) != 0 {
					t.Fatalf("demo fixture entered Engine state: %+v", snap)
				}
			}
			if data, err := os.ReadFile(app.PrefsPath); err == nil {
				for _, token := range []string{th.ID, "repo-1", "Demo rename", "demo follow-up", "demo queued"} {
					if strings.Contains(string(data), token) {
						t.Fatalf("demo fixture leaked %q into persisted preferences: %s", token, data)
					}
				}
			}
			if len(notifications) != 0 {
				t.Fatalf("demo fixture emitted notifications: %+v", notifications)
			}
		})
	}
}

func mustThreadByID(t *testing.T, app *App, id string) core.Thread {
	t.Helper()
	th, err := app.workspaceReader().ThreadByID(id)
	if err != nil {
		t.Fatalf("ThreadByID(%s): %v", id, err)
	}
	return th
}

func TestWorkspaceUIDemoClearReconcilesTabsSelectionAndSidecarsLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			seedSyntheticDemoWorkspace(app, "demo-repo", "Synthetic Demo", "demo-th", "Synthetic Demo Thread", "Demo prompt", "Demo reply")
			tab := app.activeTab()
			tab.NewSessionMode = NewSessionExistingWorktree
			tab.TargetRepoID = "demo-repo"
			tab.TargetBranch = "feat/synthetic-demo"
			tab.TargetWorktreePath = "/synthetic/demo-repo/.worktrees/demo"
			app.sidecarStore().thread("demo-th").ManualUnread = true
			app.sidecarStore().message("demo-th", "demo-th-u").ComposerDraft = "draft"
			app.Sync()
			tester.Frame()

			app.clearDemoData()
			frameUntil(t, tester, "demo fixtures cleared through adapter reconciliation", func() bool {
				return len(app.repos()) == 0 && len(app.threads()) == 0
			})
			if app.workspaceAdapter().ownsDemoThread("demo-th") || app.workspaceAdapter().ownsDemoRepo("demo-repo") {
				t.Fatal("demo ownership remained after clearing")
			}
			if app.ActiveThreadID != "" || app.ActiveFileIdx != 0 {
				t.Fatalf("selection not reset: active=%q fileIdx=%d", app.ActiveThreadID, app.ActiveFileIdx)
			}
			if len(app.Panes) != 1 || len(app.Panes[0].Tabs) != 1 || app.Panes[0].Tabs[0].ThreadID != "" {
				t.Fatalf("demo tabs not replaced by a clean blank tab: %+v", app.Panes[0].Tabs)
			}
			if app.Panes[0].Tabs[0].TargetRepoID != "" || app.Panes[0].Tabs[0].TargetWorktreePath != "" {
				t.Fatalf("demo worktree target leaked: %+v", app.Panes[0].Tabs[0])
			}
			repos, threads, messages := app.sidecarStore().len()
			if repos != 0 || threads != 0 || messages != 0 {
				t.Fatalf("demo sidecars leaked after clear: repos=%d threads=%d messages=%d", repos, threads, messages)
			}
			if app.Engine != nil {
				if snap := app.Engine.Snapshot(); len(snap.Repos) != 0 || len(snap.Threads) != 0 {
					t.Fatalf("demo state entered Engine: %+v", snap)
				}
			}

			// The live workspace transition populates views, tabs, and sidecars cleanly.
			repo := seedThreadWorkspaceRepo(t, app, "real-repo", "Real Project")
			live := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "live-th", RepoID: repo.ID, RepoName: repo.Name, Title: "Live Thread",
				Branch: "feat/live", WorktreePath: filepath.Join(repo.Path, "live"), Workspace: "worktree",
				Status: "ready", Messages: []core.Message{{ID: "live-a", Role: "assistant", Text: "Live reply"}},
			})
			app.selectThread(live.ID)
			frameUntil(t, tester, "live workspace rendered after demo transition", func() bool {
				return tester.HasText("Real Project") && tester.HasText("Live Thread") && tester.HasText("Live reply")
			})
			if app.activeTab().ThreadID != "live-th" || len(app.threads()) != 1 || len(app.repos()) != 1 {
				t.Fatalf("live transition state wrong: tab=%q threads=%d repos=%d", app.activeTab().ThreadID, len(app.threads()), len(app.repos()))
			}
			if app.sidecarStore().thread("live-th") == nil {
				t.Fatal("live thread sidecar missing after transition")
			}
		})
	}
}
