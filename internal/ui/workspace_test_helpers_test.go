package coveui

import (
	"context"
	"testing"

	"cove/internal/core"
)

// setTestRepos replaces the rendered workspace repositories through the
// workspace seam (Demo Fixture adapter for demos, Engine adapter for real IDs).
// Tests should never poke private projection fields directly.
func setTestRepos(t *testing.T, app *App, repos ...Repo) {
	t.Helper()
	seedTestRepos(t, app, true, repos...)
}

func appendTestRepos(t *testing.T, app *App, repos ...Repo) {
	t.Helper()
	seedTestRepos(t, app, false, repos...)
}

func seedTestRepos(t *testing.T, app *App, replace bool, repos ...Repo) {
	t.Helper()
	if app == nil {
		t.Fatal("nil app")
	}
	ws := app.workspaceAdapter()
	ctx := context.Background()
	if replace {
		for _, existing := range ws.Repos() {
			if err := ws.RemoveRepo(ctx, existing.ID); err != nil {
				t.Fatalf("RemoveRepo(%s): %v", existing.ID, err)
			}
		}
	}
	var demos, reals []Repo
	for _, repo := range repos {
		if repo.IsDemo {
			demos = append(demos, repo)
		} else {
			reals = append(reals, repo)
		}
	}
	for _, repo := range demos {
		record := engineRepoRecord(repo)
		if ws.engineAvailable() {
			ws.demo.seedRepo(record)
		} else if _, err := ws.UpsertRepo(ctx, record); err != nil {
			t.Fatalf("UpsertRepo(%s): %v", repo.ID, err)
		}
	}
	for _, repo := range reals {
		if app.ensureEngine() == nil {
			t.Fatal("workspace engine unavailable")
		}
		if _, err := ws.adoptRealRepo(ctx, engineRepoRecord(repo)); err != nil {
			t.Fatalf("adoptRealRepo(%s): %v", repo.ID, err)
		}
	}
	app.reconcileWorkspaceInvalidation(true)
}

func requireRepo(t *testing.T, app *App, id string) *Repo {
	t.Helper()
	repo := app.repoByID(id)
	if repo == nil {
		t.Fatalf("repo %q not found in workspace", id)
	}
	return repo
}

func updateTestRepo(t *testing.T, app *App, id string, update func(*core.Repo)) {
	t.Helper()
	ws := app.workspaceReader()
	record, err := ws.RepoByID(id)
	if err != nil {
		t.Fatalf("RepoByID(%s): %v", id, err)
	}
	update(&record)
	if _, err := app.upsertRepoCanonical(record); err != nil {
		t.Fatalf("upsertRepoCanonical(%s): %v", id, err)
	}
	app.reconcileWorkspaceInvalidation(true)
}

func promoteTestRepo(t *testing.T, app *App, repo Repo, update func(*core.Repo)) {
	t.Helper()
	record := engineRepoRecord(repo)
	if existing, err := app.workspaceReader().RepoByID(repo.ID); err == nil {
		record = existing
	}
	if update != nil {
		update(&record)
	}
	if app.ensureEngine() == nil {
		t.Fatal("workspace engine unavailable")
	}
	// Demo-Fixture threads belonging to a promoted repository must move to the
	// Engine adapter before the demo repository removal prunes them.
	ws := app.workspaceAdapter()
	ctx := context.Background()
	var migrate []*Thread
	for _, th := range app.threads() {
		if th != nil && th.RepoID == repo.ID && th.IsDemo {
			migrate = append(migrate, th)
		}
	}
	for _, th := range migrate {
		rec := engineThreadRecord(app, th)
		th.IsDemo = false
		if _, err := ws.adoptRealThread(ctx, rec); err != nil {
			t.Fatalf("adoptRealThread(%s): %v", th.ID, err)
		}
		app.installThreadView(th)
	}
	if _, err := ws.adoptRealRepo(ctx, record); err != nil {
		t.Fatalf("adoptRealRepo(%s): %v", repo.ID, err)
	}
	app.reconcileWorkspaceInvalidation(true)
}

func setTestRepoRemote(t *testing.T, app *App, id, host, slug string) {
	t.Helper()
	updateTestRepo(t, app, id, func(cr *core.Repo) {
		cr.RemoteHost = host
		cr.RemoteSlug = slug
	})
}

func promoteTestRepoReal(t *testing.T, app *App, id string) {
	t.Helper()
	repo := app.repoByID(id)
	if repo == nil {
		t.Fatalf("repo %q not found in workspace", id)
	}
	promoteTestRepo(t, app, *repo, nil)
}

func promoteTestRepoPath(t *testing.T, app *App, id, path string) {
	t.Helper()
	repo := app.repoByID(id)
	if repo == nil {
		t.Fatalf("repo %q not found in workspace", id)
	}
	promoteTestRepo(t, app, *repo, func(cr *core.Repo) {
		cr.Path = path
	})
}

func persistTestThread(t *testing.T, app *App, th *Thread) {
	t.Helper()
	if !app.persistEngineThreadTranscript(th) {
		t.Fatalf("persistEngineThreadTranscript(%s) failed", th.ID)
	}
}

// setTestThreads replaces the synthetic workspace threads through the workspace
// seam (Engine adapter for real IDs, Demo Fixture adapter for demos) and
// installs their ephemeral Sidecar views. Tests should never poke private
// projection fields directly.
func setTestThreads(app *App, threads ...*Thread) {
	if app == nil {
		return
	}
	ws := app.workspaceAdapter()
	ctx := context.Background()
	app.muteEngineEcho(func() {
		for _, id := range ws.ThreadIDs() {
			if ws.HasThread(id) {
				_ = ws.DeleteThread(ctx, id, false, false)
			}
		}
	})
	store := app.sidecarStore()
	for id := range store.threads {
		delete(store.threads, id)
		delete(store.messages, id)
	}
	seedTestThreadsOrdered(app, threads...)
	app.reconciledIndexRevision = ws.IndexRevision()
}

func appendTestThreads(app *App, threads ...*Thread) {
	if app == nil || len(threads) == 0 {
		return
	}
	seedTestThreadsOrdered(app, threads...)
	app.reconciledIndexRevision = app.workspaceAdapter().IndexRevision()
}

func prependTestThreads(app *App, threads ...*Thread) {
	if app == nil || len(threads) == 0 {
		return
	}
	// New threads are prepended by the workspace adapters in registration order,
	// so register in reverse to preserve the caller's visual order.
	reversed := make([]*Thread, len(threads))
	for i, th := range threads {
		reversed[len(threads)-1-i] = th
	}
	seedTestThreadsOrdered(app, reversed...)
	app.reconciledIndexRevision = app.workspaceAdapter().IndexRevision()
}

func clearTestThreads(app *App) {
	setTestThreads(app)
}

func seedTestThreadsOrdered(app *App, threads ...*Thread) {
	if app == nil {
		return
	}
	ws := app.workspaceAdapter()
	ctx := context.Background()
	for i := len(threads) - 1; i >= 0; i-- {
		th := threads[i]
		if th == nil {
			continue
		}
		if th.ID == "" {
			th.ID = app.nextID("th")
		}
		if !th.IsDemo {
			app.ensureEngine()
		}
		if !ws.HasThread(th.ID) {
			record := engineThreadRecord(app, th)
			if th.IsDemo {
				_, _ = ws.demo.RegisterThread(ctx, record)
			} else {
				_, _ = ws.adoptRealThread(ctx, record)
			}
		}
		app.installThreadView(th)
	}
}
