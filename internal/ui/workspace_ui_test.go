package coveui

import (
	"context"
	"path/filepath"
	"testing"

	"cove/internal/core"
)

func TestWorkspaceUIRenameDerivesDisplayTitleAndClearsBackToGenerated(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	app.ensureEngine()
	ws := app.workspaceMutator()
	ctx := context.Background()
	repo, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-real", Name: "Real", Path: t.TempDir(), BaseBranch: "main"})
	if err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	th, err := ws.RegisterThread(ctx, core.Thread{
		ID: "th-real-1", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Generated title", Branch: "feat/title", Workspace: "quick", Status: "ready",
	})
	if err != nil {
		t.Fatalf("RegisterThread: %v", err)
	}
	app.renderReposFromWorkspace()
	app.renderThreadsFromEngine()
	app.ActiveThreadID = th.ID
	tester.Frame()

	if _, err := ws.RenameThread(ctx, th.ID, "Custom title"); err != nil {
		t.Fatalf("RenameThread custom: %v", err)
	}
	frameUntil(t, tester, "custom title rendered", func() bool {
		cur := app.threadByID(th.ID)
		return cur != nil && cur.CustomTitle == "Custom title" && cur.Title == "Generated title" && cur.displayTitle() == "Custom title"
	})

	if _, err := ws.RenameThread(ctx, th.ID, ""); err != nil {
		t.Fatalf("RenameThread clear: %v", err)
	}
	frameUntil(t, tester, "generated title restored", func() bool {
		cur := app.threadByID(th.ID)
		return cur != nil && cur.CustomTitle == "" && cur.Title == "Generated title" && cur.displayTitle() == "Generated title"
	})
}

func TestWorkspaceUIDeletionPrunesSidecarsAndFallsBackSelection(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	app.ensureEngine()
	ws := app.workspaceMutator()
	ctx := context.Background()
	repo, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-real", Name: "Real", Path: t.TempDir(), BaseBranch: "main"})
	if err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	th1, err := ws.RegisterThread(ctx, core.Thread{ID: "th-delete", RepoID: repo.ID, RepoName: repo.Name, Title: "Delete me", Branch: "feat/delete", Workspace: "quick", Status: "ready"})
	if err != nil {
		t.Fatalf("RegisterThread delete: %v", err)
	}
	th2, err := ws.RegisterThread(ctx, core.Thread{ID: "th-keep", RepoID: repo.ID, RepoName: repo.Name, Title: "Keep me", Branch: "feat/keep", Workspace: "quick", Status: "ready"})
	if err != nil {
		t.Fatalf("RegisterThread keep: %v", err)
	}
	app.renderReposFromWorkspace()
	app.renderThreadsFromEngine()
	app.ActiveThreadID = th1.ID
	app.selectThread(th1.ID)
	app.sidecarStore().thread(th1.ID).ManualUnread = true
	app.sidecarStore().message(th1.ID, "msg-1").ComposerDraft = "orphan draft"
	app.sidecarStore().thread(th2.ID)
	tester.Frame()

	if err := ws.DeleteThread(ctx, th1.ID, false, false); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	frameUntil(t, tester, "deleted thread reconciled", func() bool {
		return app.threadByID(th1.ID) == nil && app.ActiveThreadID == th2.ID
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
}

func TestWorkspaceUIMessageEditPrunesOrphanedMessageSidecar(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	app.ensureEngine()
	ws := app.workspaceMutator()
	ctx := context.Background()
	repo, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-real", Name: "Real", Path: t.TempDir(), BaseBranch: "main"})
	if err != nil {
		t.Fatalf("UpsertRepo: %v", err)
	}
	th, err := ws.RegisterThread(ctx, core.Thread{
		ID: "th-message-edit", RepoID: repo.ID, RepoName: repo.Name,
		Title: "Message edit", Branch: "feat/edit", Workspace: "quick", Status: "ready",
		Messages: []core.Message{
			{ID: "msg-keep", Role: "user", Text: "keep"},
			{ID: "msg-remove", Role: "assistant", Text: "remove"},
		},
	})
	if err != nil {
		t.Fatalf("RegisterThread: %v", err)
	}
	app.renderReposFromWorkspace()
	app.renderThreadsFromEngine()
	app.sidecarStore().message(th.ID, "msg-keep").ComposerDraft = "keep draft"
	app.sidecarStore().message(th.ID, "msg-remove").ComposerDraft = "orphan draft"
	tester.Frame()

	if err := ws.ReplaceThreadTranscript(th.ID, []core.Message{{ID: "msg-keep", Role: "user", Text: "keep"}}); err != nil {
		t.Fatalf("ReplaceThreadTranscript: %v", err)
	}
	frameUntil(t, tester, "orphaned message sidecar pruned", func() bool {
		_, gone := app.sidecarStore().messages[th.ID]["msg-remove"]
		return !gone && app.sidecarStore().messages[th.ID]["msg-keep"] != nil
	})
	if got := app.sidecarStore().message(th.ID, "msg-keep").ComposerDraft; got != "keep draft" {
		t.Fatalf("surviving message sidecar draft = %q", got)
	}
}

func TestWorkspaceUIDemoFixturesClearCleanlyOnLiveTransition(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	if len(app.workspaceReader().Repos()) == 0 || len(app.workspaceReader().ThreadIDs()) == 0 {
		t.Fatal("new app did not expose demo fixtures through the workspace seam")
	}
	app.sidecarStore().thread(app.threads()[0].ID)
	app.clearDemoData()
	tester.Frame()
	if got := app.workspaceReader().Repos(); len(got) != 0 {
		t.Fatalf("demo repos remained after live transition: %+v", got)
	}
	if got := app.workspaceReader().ThreadIDs(); len(got) != 0 {
		t.Fatalf("demo threads remained after live transition: %+v", got)
	}
	if app.workspaceAdapter().ownsDemoThread("th-1") || app.workspaceAdapter().ownsDemoRepo("repo-1") {
		t.Fatal("demo ownership remained after live transition")
	}
	repos, threads, _ := app.sidecarStore().len()
	if repos != 0 || threads != 0 {
		t.Fatalf("demo sidecars leaked after clear: repos=%d threads=%d", repos, threads)
	}
	if app.Engine != nil {
		if snap := app.Engine.Snapshot(); len(snap.Repos) != 0 || len(snap.Threads) != 0 {
			t.Fatalf("demo fixtures entered Engine: %+v", snap)
		}
	}
}
