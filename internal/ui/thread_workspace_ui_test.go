package coveui

import (
	"context"
	"path/filepath"
	"testing"

	"cove/internal/components"
	"cove/internal/config"
	"cove/internal/core"
)

func seedThreadWorkspaceRepo(t *testing.T, app *App, id, name string) core.Repo {
	t.Helper()
	app.ensureEngine()
	repo, err := app.workspaceMutator().UpsertRepo(context.Background(), core.Repo{
		ID: id, Name: name, Path: filepath.Join(t.TempDir(), id), BaseBranch: "main",
	})
	if err != nil {
		t.Fatalf("UpsertRepo(%s): %v", id, err)
	}
	return repo
}

func seedThreadWorkspaceThread(t *testing.T, app *App, in core.Thread) core.Thread {
	t.Helper()
	app.ensureEngine()
	th, err := app.workspaceMutator().RegisterThread(context.Background(), in)
	if err != nil {
		t.Fatalf("RegisterThread(%s): %v", in.ID, err)
	}
	return th
}

func sidebarRowByKey(t *testing.T, app *App, dark bool, key string) sidebarRow {
	t.Helper()
	rows, _ := app.buildSidebarRows(components.NewPalette(dark))
	for _, row := range rows {
		if row.key == key {
			return row
		}
	}
	t.Fatalf("sidebar row %q not found; rows=%+v", key, rows)
	return sidebarRow{}
}

func TestWorkspaceUIThreadSidebarTabsPanesComposeFromCanonicalAndSidecars(t *testing.T) {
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
			repo := seedThreadWorkspaceRepo(t, app, "repo-threads", "Thread Project")
			thA := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-a", RepoID: repo.ID, RepoName: repo.Name,
				Title: "Generated alpha", Branch: "feat/alpha",
				WorktreePath: filepath.Join(repo.Path, "alpha"), Workspace: "worktree", Status: "ready",
			})
			seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-b", RepoID: repo.ID, RepoName: repo.Name,
				Title: "Generated beta", Branch: "feat/beta",
				WorktreePath: filepath.Join(repo.Path, "beta"), Workspace: "worktree", Status: "ready",
			})
			app.selectThread(thA.ID)
			frameUntil(t, tester, "seeded threads rendered", func() bool {
				return tester.HasText("Generated alpha") && tester.HasText("Generated beta")
			})
			// Thread views are composed lazily by canonical ID and sidecars own
			// thread-local ephemeral state.
			if got := app.threads(); len(got) != 2 || got[0].ID != "th-b" || got[1].ID != "th-a" {
				t.Fatalf("composed thread views = %+v", got)
			}
			if app.sidecarStore().thread(thA.ID) == nil {
				t.Fatal("rendering did not lazily create thread sidecar by ID")
			}
			nav := app.sidecarStore().nav()
			if nav == nil || nav.ActiveThreadID != thA.ID {
				t.Fatalf("navigation sidecar active thread = %+v, want %s", nav, thA.ID)
			}
			if len(nav.Panes) == 0 || len(nav.Panes[0].Tabs) == 0 {
				t.Fatal("navigation sidecar did not own open tabs and pane placement")
			}
			foundOpen := false
			for _, pane := range nav.Panes {
				for _, tab := range pane.Tabs {
					if tab.ThreadID == thA.ID {
						foundOpen = true
					}
				}
			}
			if !foundOpen {
				t.Fatal("open tab for active thread was not recorded in navigation sidecar")
			}

			// Rename through the canonical workspace seam: sidebar row and open
			// tab display titles derive from generated + custom title.
			if _, err := app.workspaceMutator().RenameThread(context.Background(), thA.ID, "Custom alpha"); err != nil {
				t.Fatalf("RenameThread custom: %v", err)
			}
			frameUntil(t, tester, "custom title rendered in sidebar and tab", func() bool {
				row := sidebarRowByKey(t, app, tc.dark, "sess-"+thA.ID)
				return row.title == "Custom alpha" && app.tabTitle("en", app.activeTab()) == "Custom alpha" &&
					tester.HasText("Custom alpha")
			})
			if _, err := app.workspaceMutator().RenameThread(context.Background(), thA.ID, ""); err != nil {
				t.Fatalf("RenameThread clear: %v", err)
			}
			frameUntil(t, tester, "generated title restored", func() bool {
				row := sidebarRowByKey(t, app, tc.dark, "sess-"+thA.ID)
				return row.title == "Generated alpha" && app.tabTitle("en", app.activeTab()) == "Generated alpha"
			})

			// Unread, pin, and status presentation derive only from canonical
			// values read through the workspace seam.
			if _, err := app.workspaceMutator().SetThreadUnread(context.Background(), thA.ID, true); err != nil {
				t.Fatalf("SetThreadUnread: %v", err)
			}
			if _, err := app.workspaceMutator().SetThreadPinned(context.Background(), thA.ID, true); err != nil {
				t.Fatalf("SetThreadPinned: %v", err)
			}
			statusWaiting := "waiting"
			if _, err := app.workspaceMutator().PatchThread(thA.ID, core.ThreadPatch{Status: &statusWaiting}); err != nil {
				t.Fatalf("PatchThread status: %v", err)
			}
			frameUntil(t, tester, "canonical unread pin status rendered", func() bool {
				row := sidebarRowByKey(t, app, tc.dark, "pin-"+thA.ID)
				return row.unread && row.pinned && row.status == StatusWaiting &&
					app.threadByID(thA.ID).Status == StatusWaiting
			})
		})
	}
}

func TestWorkspaceUIThreadDeletionPrunesSidecarsClosesTabsAndFallsBackSelection(t *testing.T) {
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
			repo := seedThreadWorkspaceRepo(t, app, "repo-delete", "Delete Project")
			th1 := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-delete", RepoID: repo.ID, RepoName: repo.Name,
				Title: "Delete thread", Branch: "feat/delete",
				WorktreePath: filepath.Join(repo.Path, "delete"), Workspace: "worktree", Status: "ready",
				Messages: []core.Message{{ID: "msg-delete", Role: "user", Text: "bye"}},
			})
			th2 := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-survive", RepoID: repo.ID, RepoName: repo.Name,
				Title: "Surviving thread", Branch: "feat/survive",
				WorktreePath: filepath.Join(repo.Path, "survive"), Workspace: "worktree", Status: "ready",
			})
			app.selectThread(th1.ID)
			frameUntil(t, tester, "both threads visible", func() bool {
				return tester.HasText("Delete thread") && tester.HasText("Surviving thread")
			})
			app.selectThread(th2.ID)
			app.selectThread(th1.ID)
			// Split panes so the deleted thread owns a tab/placement in a pane.
			app.splitFocusedPane()
			app.openThreadInPane(app.focusedPane(), th2.ID)
			app.selectThread(th1.ID)
			frameUntil(t, tester, "both tabs open", func() bool {
				tabs := 0
				for _, p := range app.sidecarStore().nav().Panes {
					for _, tab := range p.Tabs {
						if tab.ThreadID == th1.ID || tab.ThreadID == th2.ID {
							tabs++
						}
					}
				}
				return tabs >= 2
			})
			app.sidecarStore().thread(th1.ID).ManualUnread = true
			app.sidecarStore().message(th1.ID, "msg-delete").ComposerDraft = "orphan"
			tester.Frame()

			if err := app.workspaceMutator().DeleteThread(context.Background(), th1.ID, false, false); err != nil {
				t.Fatalf("DeleteThread: %v", err)
			}
			frameUntil(t, tester, "deleted thread closed and selection fell back", func() bool {
				if app.threadByID(th1.ID) != nil || tester.HasText("Delete thread") {
					return false
				}
				for _, p := range app.sidecarStore().nav().Panes {
					for _, tab := range p.Tabs {
						if tab.ThreadID == th1.ID {
							return false
						}
					}
				}
				return app.ActiveThreadID == th2.ID && app.sidecarStore().nav().ActiveThreadID == th2.ID
			})
			if _, ok := app.sidecarStore().threads[th1.ID]; ok {
				t.Fatal("deleted thread sidecar was not pruned")
			}
			if _, ok := app.sidecarStore().messages[th1.ID]; ok {
				t.Fatal("deleted thread message sidecars were not pruned")
			}
			if app.sidecarStore().threads[th2.ID] == nil {
				t.Fatal("surviving thread sidecar was pruned")
			}
			if row := sidebarRowByKey(t, app, tc.dark, "sess-"+th2.ID); row.active != true {
				t.Fatalf("surviving sidebar row active = %v", row.active)
			}
		})
	}
}

func TestWorkspaceUIRepoDeletionPrunesThreadSidecarsAndClosesTabs(t *testing.T) {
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
			repoA := seedThreadWorkspaceRepo(t, app, "repo-a", "Alpha Project")
			repoB := seedThreadWorkspaceRepo(t, app, "repo-b", "Beta Project")
			thA := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-a", RepoID: repoA.ID, RepoName: repoA.Name,
				Title: "Alpha thread", Branch: "feat/a",
				WorktreePath: filepath.Join(repoA.Path, "a"), Workspace: "worktree", Status: "ready",
			})
			thB := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-b", RepoID: repoB.ID, RepoName: repoB.Name,
				Title: "Beta thread", Branch: "feat/b",
				WorktreePath: filepath.Join(repoB.Path, "b"), Workspace: "worktree", Status: "ready",
			})
			app.selectThread(thA.ID)
			app.selectThread(thB.ID)
			app.selectThread(thA.ID)
			frameUntil(t, tester, "threads rendered", func() bool {
				return tester.HasText("Alpha thread") && tester.HasText("Beta thread")
			})
			app.sidecarStore().thread(thA.ID).ManualUnread = true
			tester.Frame()

			if err := app.workspaceMutator().RemoveRepo(context.Background(), repoA.ID); err != nil {
				t.Fatalf("RemoveRepo: %v", err)
			}
			frameUntil(t, tester, "removed repo threads pruned", func() bool {
				if app.threadByID(thA.ID) != nil || tester.HasText("Alpha thread") {
					return false
				}
				for _, p := range app.sidecarStore().nav().Panes {
					for _, tab := range p.Tabs {
						if tab.ThreadID == thA.ID {
							return false
						}
					}
				}
				return app.ActiveThreadID == thB.ID && app.sidecarStore().nav().ActiveThreadID == thB.ID
			})
			if _, ok := app.sidecarStore().threads[thA.ID]; ok {
				t.Fatal("thread sidecar from removed repo was not pruned")
			}
			if app.sidecarStore().threads[thB.ID] == nil {
				t.Fatal("surviving thread sidecar was pruned")
			}
		})
	}
}

func TestWorkspaceUIRestartShowsOnlyPersistedCanonicalThreadsWithoutGhosts(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{"light", false},
		{"dark", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefsPath := filepath.Join(t.TempDir(), "preferences.json")
			app, tester := newHeadlessApp(tc.dark, "en")
			app.PrefsPath = prefsPath
			app.clearDemoData()
			repo := seedThreadWorkspaceRepo(t, app, "repo-restart", "Restart Project")
			persisted := seedThreadWorkspaceThread(t, app, core.Thread{
				ID: "th-persisted", RepoID: repo.ID, RepoName: repo.Name,
				Title: "Persisted session", Branch: "feat/persisted",
				WorktreePath: filepath.Join(repo.Path, "persisted"), Workspace: "worktree", Status: "ready",
			})
			app.selectThread(persisted.ID)
			frameUntil(t, tester, "persisted thread rendered", func() bool {
				return tester.HasText("Persisted session")
			})
			// Ephemeral sidecar and navigation state that must not survive restart.
			app.sidecarStore().thread(persisted.ID).ManualUnread = true
			app.sidecarStore().message(persisted.ID, "ghost-msg").ComposerDraft = "ghost draft"
			app.setWorktreeName("ghost::worktree", "Ghost label")
			app.PrefsPath = prefsPath
			app.savePreferences()
			app.Close()

			loaded, err := config.Load(prefsPath)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			if len(loaded.Threads) != 1 || loaded.Threads[0].ID != persisted.ID {
				t.Fatalf("persisted canonical threads = %+v", loaded.Threads)
			}
			// Persisted layout referencing a deleted canonical thread must not
			// resurrect a transient tab on restart.
			ghostLayout := &config.SavedPane{
				Focused:   true,
				ActiveTab: 1,
				Tabs: []config.SavedTab{
					{ThreadID: persisted.ID},
					{ThreadID: "th-ghost"},
				},
			}
			loaded.ChatLayout = ghostLayout

			reloaded, rtester := newHeadlessApp(tc.dark, "en")
			defer reloaded.Close()
			reloaded.ApplyPreferences(prefsPath, loaded)
			frameUntil(t, rtester, "restart restored persisted thread only", func() bool {
				return rtester.HasText("Persisted session")
			})
			if got := reloaded.threads(); len(got) != 1 || got[0].ID != persisted.ID {
				t.Fatalf("restart threads = %+v", got)
			}
			if reloaded.threadByID("th-ghost") != nil || rtester.HasText("ghost") {
				t.Fatal("transient ghost thread restored on restart")
			}
			for _, pane := range reloaded.sidecarStore().nav().Panes {
				for _, tab := range pane.Tabs {
					if tab.ThreadID == "th-ghost" || tab.ThreadID == "" {
						t.Fatalf("restart restored non-canonical tab: %+v", tab)
					}
				}
			}
			if reloaded.sidecarStore().thread(persisted.ID).ManualUnread {
				t.Fatal("ephemeral manual unread leaked across restart")
			}
			if _, ok := reloaded.sidecarStore().messages[persisted.ID]["ghost-msg"]; ok {
				t.Fatal("ephemeral message draft leaked across restart")
			}
			if reloaded.worktreeName("ghost::worktree") != "" {
				t.Fatal("ephemeral worktree label leaked across restart")
			}
		})
	}
}
