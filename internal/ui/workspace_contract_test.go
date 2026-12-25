package coveui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cove/internal/agent"
	"cove/internal/core"
)

type workspaceContract interface {
	workspaceReader
	workspaceMutator
}

func TestWorkspaceAdapterContract(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(t *testing.T) (workspaceContract, func())
	}{
		{name: "engine", build: func(t *testing.T) (workspaceContract, func()) {
			eng, err := core.NewEngine(core.Options{
				PrefsPath:             filepath.Join(t.TempDir(), "preferences.json"),
				DisableHookServer:     true,
				DisableStartupRefresh: true,
				DisableDefaultRunner:  true,
			})
			if err != nil {
				t.Fatalf("NewEngine: %v", err)
			}
			adapter := &engineWorkspaceAdapter{engine: eng}
			return adapter, func() { _ = eng.Close() }
		}},
		{name: "demo", build: func(t *testing.T) (workspaceContract, func()) {
			return newDemoWorkspaceAdapter(), func() {}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, cleanup := tc.build(t)
			defer cleanup()
			ctx := context.Background()

			// Ordered repository index and ordered thread index.
			repoA := core.Repo{ID: "repo-a", Name: "acme/a", Path: filepath.Join(t.TempDir(), "a"), BaseBranch: "main"}
			repoB := core.Repo{ID: "repo-b", Name: "acme/b", Path: filepath.Join(t.TempDir(), "b"), BaseBranch: "main"}
			if _, err := ws.UpsertRepo(ctx, repoA); err != nil {
				t.Fatalf("UpsertRepo A: %v", err)
			}
			if _, err := ws.UpsertRepo(ctx, repoB); err != nil {
				t.Fatalf("UpsertRepo B: %v", err)
			}
			repos := ws.Repos()
			if len(repos) != 2 || repos[0].ID != "repo-a" || repos[1].ID != "repo-b" {
				t.Fatalf("repo order = %+v", repos)
			}
			repoRead, err := ws.RepoByID("repo-a")
			if err != nil || repoRead.Name != "acme/a" {
				t.Fatalf("RepoByID A = %+v, %v", repoRead, err)
			}
			if _, err := ws.RepoByID("missing"); !errors.Is(err, core.ErrRepoNotFound) {
				t.Fatalf("missing repo error = %v", err)
			}
			repoRev := ws.RepoRevision("repo-a")
			renamedRepo, err := ws.RenameRepo(ctx, "repo-a", "acme/a-renamed")
			if err != nil || renamedRepo.Name != "acme/a-renamed" {
				t.Fatalf("RenameRepo = %+v, %v", renamedRepo, err)
			}
			if pulled, err := ws.RepoByID("repo-a"); err != nil || pulled.Name != "acme/a-renamed" {
				t.Fatalf("pull after repo rename = %+v, %v", pulled, err)
			}
			if ws.RepoRevision("repo-a") == repoRev {
				t.Fatal("repo revision did not change after rename")
			}
			if _, err := ws.RenameRepo(ctx, "missing", "x"); !errors.Is(err, core.ErrRepoNotFound) {
				t.Fatalf("rename missing repo error = %v", err)
			}
			if _, err := ws.RenameRepo(ctx, "repo-a", "acme/a"); err != nil {
				t.Fatalf("restore repo name: %v", err)
			}
			revBeforeReorder := ws.IndexRevision()
			if err := ws.ReorderRepo(ctx, "repo-b", 0); err != nil {
				t.Fatalf("ReorderRepo: %v", err)
			}
			if got := ws.Repos(); len(got) != 2 || got[0].ID != "repo-b" || got[1].ID != "repo-a" {
				t.Fatalf("repo order after reorder = %+v", got)
			}
			if ws.IndexRevision() == revBeforeReorder {
				t.Fatal("index revision did not change after repo reorder")
			}
			if err := ws.ReorderRepo(ctx, "repo-b", 1); err != nil {
				t.Fatalf("restore repo order: %v", err)
			}
			if err := ws.ReorderRepo(ctx, "missing", 0); !errors.Is(err, core.ErrRepoNotFound) {
				t.Fatalf("reorder missing repo error = %v", err)
			}
			indexRev := ws.IndexRevision()
			if _, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-c", Name: "acme/c", Path: filepath.Join(t.TempDir(), "c")}); err != nil {
				t.Fatalf("UpsertRepo C: %v", err)
			}
			if ws.IndexRevision() == indexRev {
				t.Fatal("index revision did not change after repo creation")
			}

			thA := core.Thread{ID: "thread-a", RepoID: "repo-a", RepoName: "acme/a", Title: "Generated A", Branch: "feat/a", Status: "ready"}
			thB := core.Thread{ID: "thread-b", RepoID: "repo-b", RepoName: "acme/b", Title: "Generated B", Branch: "feat/b", Status: "ready"}
			if _, err := ws.RegisterThread(ctx, thA); err != nil {
				t.Fatalf("RegisterThread A: %v", err)
			}
			if _, err := ws.RegisterThread(ctx, thB); err != nil {
				t.Fatalf("RegisterThread B: %v", err)
			}
			ids := ws.ThreadIDs()
			if len(ids) != 2 || ids[0] != "thread-b" || ids[1] != "thread-a" {
				t.Fatalf("thread order = %v", ids)
			}
			got, err := ws.ThreadByID("thread-a")
			if err != nil || got.Title != "Generated A" || got.CustomTitle != "" {
				t.Fatalf("ThreadByID A = %+v, %v", got, err)
			}

			// Commit-then-publish: return value and immediate pull match; per-thread
			// revision and index revision change where applicable.
			beforeThreadRev := ws.ThreadRevision("thread-a")
			renamed, err := ws.RenameThread(ctx, "thread-a", "Custom A")
			if err != nil {
				t.Fatalf("RenameThread: %v", err)
			}
			if renamed.Title != "Generated A" || renamed.CustomTitle != "Custom A" {
				t.Fatalf("rename result split titles = %+v", renamed)
			}
			pulled, err := ws.ThreadByID("thread-a")
			if err != nil || pulled.Title != "Generated A" || pulled.CustomTitle != "Custom A" {
				t.Fatalf("pull after rename = %+v, %v", pulled, err)
			}
			if ws.ThreadRevision("thread-a") == beforeThreadRev {
				t.Fatal("thread revision did not change after rename")
			}
			cleared, err := ws.RenameThread(ctx, "thread-a", "")
			if err != nil || cleared.Title != "Generated A" || cleared.CustomTitle != "" {
				t.Fatalf("clear custom title = %+v, %v", cleared, err)
			}

			// Typed semantic edits persist through the adapter and return canonical values.
			updated, err := ws.SetThreadModel(ctx, "thread-a", threadModelSelection{
				ModelID: "model-x", ModelLabel: "Model X", Effort: "high", ServiceTier: "priority",
			})
			if err != nil || updated.ModelID != "model-x" || updated.Model != "Model X" || updated.Effort != "high" || updated.ServiceTier != "priority" {
				t.Fatalf("SetThreadModel = %+v, %v", updated, err)
			}
			unread, err := ws.SetThreadUnread(ctx, "thread-a", true)
			if err != nil || !unread.Unread {
				t.Fatalf("SetThreadUnread = %+v, %v", unread, err)
			}
			pinned, err := ws.SetThreadPinned(ctx, "thread-a", true)
			if err != nil || !pinned.Pinned {
				t.Fatalf("SetThreadPinned = %+v, %v", pinned, err)
			}
			perm, err := ws.SetThreadPermission(ctx, "thread-a", string(agent.ModePlan))
			if err != nil || perm.PermissionMode != agent.ModePlan {
				t.Fatalf("SetThreadPermission = %+v, %v", perm, err)
			}

			// Error cases keep committed state unchanged.
			if _, err := ws.ThreadByID("missing"); !errors.Is(err, core.ErrThreadNotFound) {
				t.Fatalf("missing thread error = %v", err)
			}
			if _, err := ws.RenameThread(ctx, "missing", "x"); !errors.Is(err, core.ErrThreadNotFound) {
				t.Fatalf("rename missing error = %v", err)
			}
			if err := ws.DeleteThread(ctx, "missing", false, false); !errors.Is(err, core.ErrThreadNotFound) {
				t.Fatalf("delete missing error = %v", err)
			}

			// Deletion updates the ordered index and index revision.
			revBeforeDelete := ws.IndexRevision()
			if err := ws.DeleteThread(ctx, "thread-b", false, false); err != nil {
				t.Fatalf("DeleteThread: %v", err)
			}
			if ws.IndexRevision() == revBeforeDelete {
				t.Fatal("index revision did not change after thread deletion")
			}
			if got := ws.ThreadIDs(); len(got) != 1 || got[0] != "thread-a" {
				t.Fatalf("thread index after delete = %v", got)
			}

			beforeRepoDelete := ws.IndexRevision()
			if err := ws.RemoveRepo(ctx, "repo-c"); err != nil {
				t.Fatalf("RemoveRepo: %v", err)
			}
			if ws.IndexRevision() == beforeRepoDelete {
				t.Fatal("index revision did not change after repo removal")
			}
			if len(ws.Repos()) != 2 {
				t.Fatalf("repo count after remove = %d", len(ws.Repos()))
			}

			// Queue clear is a single canonical operation and keeps the thread intact.
			if err := ws.ReplaceThreadQueue("thread-a", []core.Message{
				{ID: "q-1", Role: "user", Text: "first"},
				{ID: "q-2", Role: "user", Text: "second"},
			}); err != nil {
				t.Fatalf("ReplaceThreadQueue: %v", err)
			}
			if ok, err := ws.ClearQueue(ctx, "thread-a"); err != nil || !ok {
				t.Fatalf("ClearQueue = (%v, %v)", ok, err)
			}
			if queued, err := ws.ThreadByID("thread-a"); err != nil || len(queued.QueuedMessages) != 0 {
				t.Fatalf("queued messages after ClearQueue = %+v, %v", queued.QueuedMessages, err)
			}
		})
	}
}

func TestCompositeWorkspaceRoutesByIDOwnershipAndKeepsDemoLocal(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	eng, err := core.NewEngine(core.Options{
		PrefsPath:             prefsPath,
		DisableHookServer:     true,
		DisableStartupRefresh: true,
		DisableDefaultRunner:  true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	demo := newDemoWorkspaceAdapter()
	demo.seedRepo(core.Repo{ID: "demo-repo", Name: "Demo Repo", Path: "/demo"})
	demo.seedThread(core.Thread{ID: "demo-thread", RepoID: "demo-repo", Title: "Demo Thread", Status: "ready"})
	composite := newCompositeWorkspace(demo)
	composite.setEngine(eng)
	ctx := context.Background()

	realRepo, err := composite.UpsertRepo(ctx, core.Repo{ID: "real-repo", Name: "Real Repo", Path: filepath.Join(t.TempDir(), "real"), BaseBranch: "main"})
	if err != nil || realRepo.ID != "real-repo" {
		t.Fatalf("real UpsertRepo = %+v, %v", realRepo, err)
	}
	demoRepo, err := composite.UpsertRepo(ctx, core.Repo{ID: "demo-repo", Name: "Demo Renamed", Path: "/demo"})
	if err != nil || demoRepo.Name != "Demo Renamed" {
		t.Fatalf("demo UpsertRepo = %+v, %v", demoRepo, err)
	}
	if _, err := composite.RegisterThread(ctx, core.Thread{ID: "real-thread", RepoID: "real-repo", Title: "Real Thread", Status: "ready"}); err != nil {
		t.Fatalf("real RegisterThread: %v", err)
	}
	if _, err := composite.ThreadByID("demo-thread"); err != nil {
		t.Fatalf("demo thread not readable through composite: %v", err)
	}
	if _, err := composite.RenameThread(ctx, "demo-thread", "Demo Custom"); err != nil {
		t.Fatalf("demo rename: %v", err)
	}
	if renamed, err := composite.RenameRepo(ctx, "demo-repo", "Demo Renamed"); err != nil || renamed.Name != "Demo Renamed" {
		t.Fatalf("demo repo rename = %+v, %v", renamed, err)
	}
	if renamed, err := composite.RenameRepo(ctx, "real-repo", "Real Renamed"); err != nil || renamed.Name != "Real Renamed" {
		t.Fatalf("real repo rename = %+v, %v", renamed, err)
	}
	if err := composite.ReorderRepo(ctx, "real-repo", 0); err != nil {
		t.Fatalf("real repo reorder: %v", err)
	}
	if err := composite.ReorderRepo(ctx, "demo-repo", 0); err != nil {
		t.Fatalf("demo repo reorder: %v", err)
	}
	if _, err := composite.RenameThread(ctx, "real-thread", "Real Custom"); err != nil {
		t.Fatalf("real rename: %v", err)
	}

	// Composite order is canonical Engine order followed by Demo Fixtures.
	repos := composite.Repos()
	if len(repos) != 2 || repos[0].ID != "real-repo" || repos[1].ID != "demo-repo" {
		t.Fatalf("composite repos = %+v", repos)
	}
	if repos[0].Name != "Real Renamed" || repos[1].Name != "Demo Renamed" {
		t.Fatalf("composite repo names = %+v", repos)
	}
	ids := composite.ThreadIDs()
	if len(ids) != 2 || ids[0] != "real-thread" || ids[1] != "demo-thread" {
		t.Fatalf("composite thread ids = %v", ids)
	}
	if !composite.ownsDemoRepo("demo-repo") || composite.ownsDemoRepo("real-repo") {
		t.Fatal("repo ownership routing is wrong")
	}
	if !composite.ownsDemoThread("demo-thread") || composite.ownsDemoThread("real-thread") {
		t.Fatal("thread ownership routing is wrong")
	}

	// Demo values never entered the Engine or persisted workspace state.
	if _, err := eng.ThreadByID("demo-thread"); !errors.Is(err, core.ErrThreadNotFound) {
		t.Fatalf("demo thread entered Engine: %v", err)
	}
	for _, repo := range eng.Repos() {
		if repo.ID == "demo-repo" || repo.Name == "Demo Renamed" {
			t.Fatalf("demo repo entered Engine: %+v", repo)
		}
	}
	raw, err := os.ReadFile(prefsPath)
	if err == nil {
		text := string(raw)
		if strings.Contains(text, "demo-thread") || strings.Contains(text, "demo-repo") || strings.Contains(text, "Demo Renamed") {
			t.Fatalf("demo fixture leaked into persisted preferences: %s", text)
		}
	}

	// Removing a demo repo routes to the demo adapter and leaves Engine state intact.
	if err := composite.RemoveRepo(ctx, "demo-repo"); err != nil {
		t.Fatalf("demo RemoveRepo: %v", err)
	}
	if ids := composite.ThreadIDs(); len(ids) != 1 || ids[0] != "real-thread" {
		t.Fatalf("composite thread ids after demo removal = %v", ids)
	}
	if len(eng.Repos()) != 1 || eng.Repos()[0].ID != "real-repo" {
		t.Fatalf("real engine repo changed after demo removal: %+v", eng.Repos())
	}
}

func TestCompositeWorkspaceRoutesNewIDsToDemoWhenEngineUnavailable(t *testing.T) {
	composite := newCompositeWorkspace(newDemoWorkspaceAdapter())
	ctx := context.Background()
	repo, err := composite.UpsertRepo(ctx, core.Repo{ID: "demo-new-repo", Name: "New Demo", Path: "/demo"})
	if err != nil || repo.ID != "demo-new-repo" {
		t.Fatalf("demo UpsertRepo = %+v, %v", repo, err)
	}
	th, err := composite.RegisterThread(ctx, core.Thread{ID: "demo-new-thread", RepoID: repo.ID, Title: "New Demo Thread", Status: "ready"})
	if err != nil || th.ID != "demo-new-thread" {
		t.Fatalf("demo RegisterThread = %+v, %v", th, err)
	}
	if !composite.ownsDemoRepo(repo.ID) || !composite.ownsDemoThread(th.ID) {
		t.Fatal("new demo IDs did not route to the Demo Fixture adapter")
	}
	if _, err := composite.ThreadByID(th.ID); err != nil {
		t.Fatalf("new demo thread not readable: %v", err)
	}
}

func TestSidecarStorePrunesVanishedWorkspaceIDs(t *testing.T) {
	demo := newDemoWorkspaceAdapter()
	demo.seedRepo(core.Repo{ID: "repo-1", Name: "One"})
	demo.seedRepo(core.Repo{ID: "repo-2", Name: "Two"})
	demo.seedThread(core.Thread{ID: "th-1", RepoID: "repo-1", Title: "One", Status: "ready"})
	demo.seedThread(core.Thread{ID: "th-2", RepoID: "repo-2", Title: "Two", Status: "ready"})
	store := newSidecarStore()
	store.repo("repo-1")
	store.repo("repo-2")
	store.thread("th-1").ManualUnread = true
	store.thread("th-2")
	store.message("th-1", "msg-1").ComposerDraft = "keep me"
	store.message("th-1", "msg-gone").ComposerDraft = "prune me"
	store.message("th-2", "msg-2").ComposerDraft = "prune with thread"

	if err := demo.DeleteThread(context.Background(), "th-2", false, false); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	if err := demo.RemoveRepo(context.Background(), "repo-2"); err != nil {
		t.Fatalf("RemoveRepo: %v", err)
	}
	if err := demo.ReplaceThreadTranscript("th-1", []core.Message{{ID: "msg-1", Role: "assistant"}}); err != nil {
		t.Fatalf("ReplaceThreadTranscript: %v", err)
	}
	result := store.reconcile(demo)
	if len(result.Threads) != 1 || result.Threads[0] != "th-2" {
		t.Fatalf("pruned threads = %v", result.Threads)
	}
	if len(result.Repos) != 1 || result.Repos[0] != "repo-2" {
		t.Fatalf("pruned repos = %v", result.Repos)
	}
	repos, threads, messages := store.len()
	if repos != 1 || threads != 1 || messages != 1 {
		t.Fatalf("sidecar counts = repos %d threads %d messages %d", repos, threads, messages)
	}
	if store.thread("th-1").ManualUnread != true {
		t.Fatal("surviving thread sidecar lost state")
	}
	if got := store.message("th-1", "msg-1").ComposerDraft; got != "keep me" {
		t.Fatalf("surviving message sidecar draft = %q", got)
	}
	if got := fallbackSelection("th-2", []string{"th-1", "th-3"}); got != "th-1" {
		t.Fatalf("selection fallback = %q", got)
	}
}
