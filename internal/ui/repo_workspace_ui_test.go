package coveui

import (
	"context"
	"path/filepath"
	"testing"

	"cove/internal/config"
	"cove/internal/core"
)

func TestWorkspaceUIRepoAddRenameReorderRemoveInLightAndDark(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dark   bool
		locale string
	}{
		{"light", false, "en"},
		{"dark", true, "zh-Hans"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, tester := newHeadlessApp(tc.dark, tc.locale)
			defer app.Close()
			app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
			app.clearDemoData()

			alphaDir := filepath.Join(t.TempDir(), "alpha")
			betaDir := filepath.Join(t.TempDir(), "beta")
			initSynthGitRepo(t, alphaDir, "main")
			initSynthGitRepo(t, betaDir, "main")

			alpha, err := app.AddLocalRepo(alphaDir)
			if err != nil {
				t.Fatalf("AddLocalRepo(alpha): %v", err)
			}
			beta, err := app.AddLocalRepo(betaDir)
			if err != nil {
				t.Fatalf("AddLocalRepo(beta): %v", err)
			}
			frameUntil(t, tester, "added repos rendered", func() bool {
				return tester.HasText(alpha.Name) && tester.HasText(beta.Name)
			})
			if got := app.repos(); len(got) != 2 || got[0].ID != beta.ID || got[1].ID != alpha.ID {
				t.Fatalf("newest-first canonical order = %+v", got)
			}
			canonical := app.ensureEngine().Repos()
			if len(canonical) != 2 || canonical[0].ID != beta.ID || canonical[1].ID != alpha.ID {
				t.Fatalf("engine repo order = %+v", canonical)
			}

			// Rename through the project context menu and modal.
			if err := tester.RightClick(alpha.Name); err != nil {
				t.Fatalf("open alpha menu: %v", err)
			}
			if err := tester.Click(app.t("menu.rename")); err != nil {
				t.Fatalf("click rename: %v", err)
			}
			app.sig.renameDraft.Set("Renamed alpha")
			if err := tester.Click(app.t("rename.save")); err != nil {
				t.Fatalf("save rename: %v", err)
			}
			frameUntil(t, tester, "renamed repo rendered", func() bool {
				repo, err := app.workspaceReader().RepoByID(alpha.ID)
				return err == nil && repo.Name == "Renamed alpha" && tester.HasText("Renamed alpha")
			})
			loaded, err := config.Load(app.PrefsPath)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			if len(loaded.Repos) != 2 || loaded.Repos[0].Name == "" {
				t.Fatalf("renamed repo not persisted: %+v", loaded.Repos)
			}
			foundRenamed := false
			for _, repo := range loaded.Repos {
				if repo.ID == alpha.ID && repo.Name == "Renamed alpha" {
					foundRenamed = true
				}
			}
			if !foundRenamed {
				t.Fatalf("persisted repos missing rename: %+v", loaded.Repos)
			}

			// Reorder alpha above beta through the context menu.
			if err := tester.RightClick("Renamed alpha"); err != nil {
				t.Fatalf("open renamed alpha menu: %v", err)
			}
			if err := tester.Click(app.t("sidebar.moveRepoUp")); err != nil {
				t.Fatalf("move project up: %v", err)
			}
			frameUntil(t, tester, "repo reordered", func() bool {
				repos := app.repos()
				return len(repos) == 2 && repos[0].ID == alpha.ID && repos[1].ID == beta.ID
			})
			alphaRect, okAlpha := tester.Find("Renamed alpha")
			betaRect, okBeta := tester.Find(beta.Name)
			if !okAlpha || !okBeta || alphaRect.Y >= betaRect.Y {
				t.Fatalf("expected renamed alpha above beta, got alpha=%+v beta=%+v", alphaRect, betaRect)
			}
			loaded, err = config.Load(app.PrefsPath)
			if err != nil {
				t.Fatalf("config.Load after reorder: %v", err)
			}
			if len(loaded.Repos) != 2 || loaded.Repos[0].ID != alpha.ID {
				t.Fatalf("reordered repo index not persisted: %+v", loaded.Repos)
			}

			// Collapse state lives in the repo Sidecar keyed by ID.
			if err := tester.Click("Renamed alpha"); err != nil {
				t.Fatalf("collapse alpha: %v", err)
			}
			if !app.repoCollapsed(alpha.ID) {
				t.Fatal("collapse state was not stored in repo Sidecar")
			}
			if err := tester.Click("Renamed alpha"); err != nil {
				t.Fatalf("expand alpha: %v", err)
			}

			// Select beta in a blank tab, then remove beta via the sidebar flow.
			blank := app.openBlankTab(app.focusedPane())
			app.selectTabRepo(blank, beta.ID)
			app.setWorktreeName("beta::"+beta.Path, "Keep only in memory")
			if err := tester.Click(app.tf("sidebar.removeRepo", map[string]any{"name": beta.Name})); err != nil {
				t.Fatalf("arm remove beta: %v", err)
			}
			if err := tester.Click(app.tf("sidebar.removeRepo", map[string]any{"name": beta.Name})); err != nil {
				t.Fatalf("confirm remove beta: %v", err)
			}
			frameUntil(t, tester, "removed repo gone from views", func() bool {
				return app.repoByID(beta.ID) == nil && !tester.HasText(beta.Name)
			})
			if _, ok := app.sidecarStore().repos[beta.ID]; ok {
				t.Fatal("vanished repo sidecar was not pruned")
			}
			if blank.NewRepoID != alpha.ID {
				t.Fatalf("blank tab repository selection fallback = %q, want %q", blank.NewRepoID, alpha.ID)
			}
			engine := app.ensureEngine()
			for _, repo := range engine.Repos() {
				if repo.ID == beta.ID {
					t.Fatalf("removed repo remained in engine: %+v", repo)
				}
			}
		})
	}
}

func TestWorkspaceUIRepoInvalidationPrunesSidecarsAndFallsBackSelection(t *testing.T) {
	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.PrefsPath = filepath.Join(t.TempDir(), "preferences.json")
	app.clearDemoData()
	app.ensureEngine()
	ws := app.workspaceMutator()
	ctx := context.Background()
	repoA, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-a", Name: "Alpha", Path: filepath.Join(t.TempDir(), "alpha"), BaseBranch: "main"})
	if err != nil {
		t.Fatalf("UpsertRepo A: %v", err)
	}
	repoB, err := ws.UpsertRepo(ctx, core.Repo{ID: "repo-b", Name: "Beta", Path: filepath.Join(t.TempDir(), "beta"), BaseBranch: "main"})
	if err != nil {
		t.Fatalf("UpsertRepo B: %v", err)
	}
	thA, err := ws.RegisterThread(ctx, core.Thread{
		ID: "th-a", RepoID: repoA.ID, RepoName: repoA.Name, Title: "Alpha task",
		Branch: "feat/a", WorktreePath: filepath.Join(repoA.Path, "wt"), Workspace: "worktree", Status: "ready",
	})
	if err != nil {
		t.Fatalf("RegisterThread A: %v", err)
	}
	thB, err := ws.RegisterThread(ctx, core.Thread{
		ID: "th-b", RepoID: repoB.ID, RepoName: repoB.Name, Title: "Beta task",
		Branch: "feat/b", WorktreePath: filepath.Join(repoB.Path, "wt"), Workspace: "worktree", Status: "ready",
	})
	if err != nil {
		t.Fatalf("RegisterThread B: %v", err)
	}
	app.renderThreadsFromEngine()
	tester.Frame()
	// Sidecars are created lazily on first render by repository ID.
	if app.sidecarStore().repo(repoA.ID) == nil || app.sidecarStore().repo(repoB.ID) == nil {
		t.Fatal("rendered repositories did not lazily create repo sidecars")
	}
	app.setRepoCollapsed(repoA.ID, true)
	app.setWorktreeCollapsed(worktreeGroupKey(app.threadByID(thA.ID)), true)
	app.setWorktreeName(worktreeGroupKey(app.threadByID(thA.ID)), "Alpha label")
	app.selectThread(thA.ID)
	blank := app.openBlankTab(app.focusedPane())
	app.selectTabRepo(blank, repoA.ID)
	app.NewWorktree = NewWorktreeModalState{Open: true, RepoID: repoA.ID, RepoName: repoA.Name}
	tester.Frame()

	if err := ws.RemoveRepo(ctx, repoA.ID); err != nil {
		t.Fatalf("RemoveRepo: %v", err)
	}
	frameUntil(t, tester, "repo invalidation reconciled", func() bool {
		return app.repoByID(repoA.ID) == nil && !tester.HasText(repoA.Name) && app.ActiveThreadID == thB.ID
	})
	if _, ok := app.sidecarStore().repos[repoA.ID]; ok {
		t.Fatal("vanished repo sidecar was not pruned")
	}
	if app.sidecarStore().repos[repoB.ID] == nil {
		t.Fatal("surviving repo sidecar was pruned")
	}
	if app.threadByID(thA.ID) != nil {
		t.Fatal("thread from vanished repo remained in rendered views")
	}
	if blank.NewRepoID != repoB.ID || blank.NewRepoIdx != 0 {
		t.Fatalf("repo selection fallback = %q/%d, want %q/0", blank.NewRepoID, blank.NewRepoIdx, repoB.ID)
	}
	if app.NewWorktree.Open {
		t.Fatal("new worktree modal stayed open for vanished repo")
	}
}

func TestWorkspaceUIRepoStartupHydratesThroughEngineWithoutDesktopSeedCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	repoPath := filepath.Join(t.TempDir(), "hydrated-repo")
	prefs := config.DefaultPreferences()
	prefs.Onboarded = true
	prefs.Locale = "en"
	prefs.Repos = []config.SavedRepo{
		{ID: "repo-hydrated", Name: "Hydrated project", Path: repoPath, BaseBranch: "main", Pinned: true, RemoteHost: "github.com", RemoteSlug: "acme/hydrated"},
	}
	prefs.Sidebar.CollapsedRepos = map[string]bool{"repo-hydrated": true}
	prefs.Sidebar.WorktreeNames = map[string]string{"repo-hydrated::x": "stale label"}
	prefs.Sidebar.CollapsedWorktrees = map[string]bool{"repo-hydrated::x": true}
	if err := config.SaveIndex(path, prefs); err != nil {
		t.Fatalf("SaveIndex: %v", err)
	}
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	app, tester := newHeadlessApp(false, "en")
	defer app.Close()
	app.ApplyPreferences(path, loaded)
	tester.Frame()

	if len(app.repos()) != 1 || app.repos()[0].ID != "repo-hydrated" || app.repos()[0].Name != "Hydrated project" {
		t.Fatalf("rendered repos = %+v", app.repos())
	}
	if !tester.HasText("Hydrated project") {
		t.Fatalf("hydrated repository not rendered; texts=%v", tester.Texts())
	}
	eng := app.ensureEngine()
	snap := eng.Repos()
	if len(snap) != 1 || snap[0].ID != "repo-hydrated" || snap[0].Pinned != true || snap[0].RemoteSlug != "acme/hydrated" {
		t.Fatalf("engine did not hydrate persisted repository: %+v", snap)
	}
	if _, err := app.workspaceReader().RepoByID("repo-hydrated"); err != nil {
		t.Fatalf("workspace seam cannot read hydrated repo: %v", err)
	}
	if app.repoCollapsed("repo-hydrated") {
		t.Fatal("ephemeral collapsed repo preference was restored from stale desktop state")
	}
	if app.worktreeName("repo-hydrated::x") != "" {
		t.Fatal("ephemeral worktree label was restored from stale desktop state")
	}
	for _, repo := range app.repos() {
		if !app.engineBackedRepo(repo) {
			t.Fatalf("demo fixture leaked alongside hydrated persisted repo: %+v", repo)
		}
	}
}
