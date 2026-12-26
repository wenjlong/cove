package coveui

import (
	"context"
	"path/filepath"
	"testing"

	"cove/internal/core"
)

func TestWorkspaceUISelfAuthoredEditRendersLiveCanonicalLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()
			repo := seedThreadWorkspaceRepo(t, app, "repo-live-edit", "Live Edit Project")
			th := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-live-edit", RepoID: repo.ID, RepoName: repo.Name,
				Title: "Generated title", Branch: "feat/live-edit",
				WorktreePath: filepath.Join(repo.Path, "live-edit"), Workspace: "worktree", Status: "ready",
				Messages: []core.Message{
					{ID: "live-u1", Role: "user", Text: "Original prompt"},
					{ID: "live-a1", Role: "assistant", Text: "Original answer"},
				},
			})
			app.selectThread(th.ID)
			frameUntil(t, tester, "seeded thread rendered", func() bool {
				return tester.HasText("Original answer") && tester.HasText("Generated title")
			})
			view := app.threadByID(th.ID)
			unchangedMsg := view.Messages[1]

			// A self-authored UI mutation publishes only after commit; the live
			// invalidation pulls canonical values without any explicit re-render
			// or echo suppression.
			updated, ok := app.commitThreadMutation(view, func(ws workspaceMutator) (core.Thread, error) {
				return ws.RenameThread(context.Background(), th.ID, "Self authored title")
			})
			if !ok || updated.CustomTitle != "Self authored title" {
				t.Fatalf("rename mutation = %+v ok=%v", updated, ok)
			}
			frameUntil(t, tester, "self-authored title rendered live", func() bool {
				cur := app.threadByID(th.ID)
				return cur != nil && cur.CustomTitle == "Self authored title" &&
					app.tabTitle("en", app.activeTab()) == "Self authored title" &&
					tester.HasText("Self authored title")
			})
			if got := app.threadByID(th.ID).Messages[1]; got != unchangedMsg {
				t.Fatal("live invalidation rebuilt an unchanged transcript message")
			}

			// A concurrent external generated-title change must not replace the
			// custom title, and must become visible when the custom title clears.
			if _, err := app.workspaceMutator().SetThreadGeneratedTitle(context.Background(), th.ID, "External generated title"); err != nil {
				t.Fatalf("SetThreadGeneratedTitle: %v", err)
			}
			frameUntil(t, tester, "external generated title projected under custom title", func() bool {
				cur := app.threadByID(th.ID)
				return cur != nil && cur.Title == "External generated title" &&
					cur.displayTitle() == "Self authored title" &&
					app.tabTitle("en", app.activeTab()) == "Self authored title"
			})
			if _, ok := app.commitThreadMutation(view, func(ws workspaceMutator) (core.Thread, error) {
				return ws.RenameThread(context.Background(), th.ID, "")
			}); !ok {
				t.Fatal("clear custom title mutation failed")
			}
			frameUntil(t, tester, "generated title restored live", func() bool {
				cur := app.threadByID(th.ID)
				return cur != nil && cur.displayTitle() == "External generated title" &&
					app.tabTitle("en", app.activeTab()) == "External generated title" &&
					tester.HasText("External generated title")
			})
		})
	}
}

func TestWorkspaceUIPreviewHookUsesCanonicalDemoSeamLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"light", false}, {"dark", true}} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, "en")
			defer app.Close()
			frameUntil(t, tester, "initial workspace rendered", func() bool {
				return len(app.threads()) >= 2 && tester.HasText(app.t("sidebar.newQuickChat"))
			})
			var target *Thread
			for _, th := range app.threads() {
				if th.ID != app.ActiveThreadID {
					target = th
					break
				}
			}
			if target == nil {
				t.Fatal("expected a non-active demo thread")
			}
			app.simulateBackgroundHook()
			frameUntil(t, tester, "preview hook committed canonically", func() bool {
				pending := app.workspaceReader().PendingApprovals(target.ID)
				return len(pending) == 1 && target.Status == StatusWaiting &&
					target.pendingApproval() != nil
			})
			app.selectThread(target.ID)
			frameUntil(t, tester, "preview approval rendered", func() bool {
				return tester.HasText(app.t("reply.hookPushPrompt")) &&
					tester.HasText(app.t("chat.approveToolLabel"))
			})
			if err := tester.Click(app.t("chat.approveToolLabel")); err != nil {
				t.Fatalf("approve preview hook: %v", err)
			}
			frameUntil(t, tester, "preview approval resolved canonically", func() bool {
				return len(app.workspaceReader().PendingApprovals(target.ID)) == 0 &&
					target.Status == StatusReady
			})
		})
	}
}
