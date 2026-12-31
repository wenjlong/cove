package coveui

import (
	"context"
	"testing"

	"cove/internal/core"
)

// setTestRepos replaces the rendered workspace repositories through the
// workspace seam with live Engine-backed repositories. Tests should never poke
// private projection fields directly.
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
	if len(repos) > 0 && app.ensureEngine() == nil {
		t.Fatal("workspace engine unavailable")
	}
	for _, repo := range repos {
		if _, err := ws.adoptRealRepo(ctx, fixtureRepoRecord(repo)); err != nil {
			t.Fatalf("adoptRealRepo(%s): %v", repo.ID, err)
		}
	}
	app.reconcileWorkspaceInvalidation(true)
}

// setTestDemoRepos replaces the rendered workspace repositories with synthetic
// Demo Fixture repositories owned only by the UI-local Demo Fixture adapter.
func setTestDemoRepos(t *testing.T, app *App, repos ...Repo) {
	t.Helper()
	if app == nil {
		t.Fatal("nil app")
	}
	ws := app.workspaceAdapter()
	ctx := context.Background()
	for _, existing := range ws.Repos() {
		if err := ws.RemoveRepo(ctx, existing.ID); err != nil {
			t.Fatalf("RemoveRepo(%s): %v", existing.ID, err)
		}
	}
	for _, repo := range repos {
		ws.demo.seedRepo(fixtureRepoRecord(repo))
	}
	app.reconcileWorkspaceInvalidation(true)
}

func appendTestDemoRepos(t *testing.T, app *App, repos ...Repo) {
	t.Helper()
	if app == nil {
		t.Fatal("nil app")
	}
	ws := app.workspaceAdapter()
	for _, repo := range repos {
		ws.demo.seedRepo(fixtureRepoRecord(repo))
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
	record := fixtureRepoRecord(repo)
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
		if th != nil && th.RepoID == repo.ID && ws.ownsDemoThread(th.ID) {
			migrate = append(migrate, th)
		}
	}
	for _, th := range migrate {
		rec := fixtureThreadRecord(app, th)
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

// seedThreadViewForTest re-registers a test thread fixture whose transcript was
// updated directly on the transient view before driving a UI-only fixture
// helper. It goes through the workspace seam's typed creation operation.
func (a *App) seedThreadViewForTest(th *Thread) {
	if a == nil || th == nil || th.ID == "" {
		return
	}
	ws := a.workspaceAdapter()
	ctx := context.Background()
	rec := fixtureThreadRecord(a, th)
	if ws.ownsDemoThread(th.ID) {
		if ws.demo != nil {
			ws.demo.seedThread(rec)
		}
	} else {
		a.ensureEngine()
		_ = ws.DeleteThread(ctx, th.ID, false, false)
		_, _ = ws.adoptRealThread(ctx, rec)
	}
	a.installThreadView(th)
}

func persistTestThread(t *testing.T, app *App, th *Thread) {
	t.Helper()
	if app == nil || th == nil || th.ID == "" {
		t.Fatal("persistTestThread: missing thread")
	}
	ws := app.workspaceAdapter()
	ctx := context.Background()
	if ws.ownsDemoThread(th.ID) {
		if ws.demo != nil {
			ws.demo.seedThread(fixtureThreadRecord(app, th))
		}
		app.installThreadView(th)
		return
	}
	if !ws.engineOwnsThread(th.ID) {
		app.ensureEngine()
	}
	var err error
	_ = ws.DeleteThread(ctx, th.ID, false, false)
	_, err = ws.adoptRealThread(ctx, fixtureThreadRecord(app, th))
	if err != nil {
		t.Fatalf("persistTestThread(%s): %v", th.ID, err)
	}
	app.installThreadView(th)
}

// promoteTestThread moves a rendered Demo Fixture thread view into the live
// Workspace Engine adapter so tests can exercise live transitions without
// poking private identity fields.
func promoteTestThread(app *App, th *Thread) {
	if app == nil || th == nil {
		return
	}
	app.ensureEngine()
	ws := app.workspaceAdapter()
	if ws.ownsDemoThread(th.ID) {
		_, _ = ws.adoptRealThread(context.Background(), fixtureThreadRecord(app, th))
	}
	app.installThreadView(th)
}

// refreshTestThreadRecord replaces an Engine-owned thread's canonical record
// from its current transient view after a test mutates view fields directly.
func refreshTestThreadRecord(app *App, th *Thread) {
	if app == nil || th == nil {
		return
	}
	app.ensureEngine()
	ws := app.workspaceAdapter()
	if !ws.ownsDemoThread(th.ID) {
		if eng := app.engineSnapshot(); eng != nil {
			_ = eng.DeleteThread(context.Background(), th.ID, false, false)
		}
		if _, err := ws.adoptRealThread(context.Background(), fixtureThreadRecord(app, th)); err != nil {
			_, _ = ws.RegisterThread(context.Background(), fixtureThreadRecord(app, th))
		}
		app.installThreadView(th)
		app.reconciledIndexRevision = ws.IndexRevision()
	}
}

func clearTestWorkspaceThreads(app *App) {
	if app == nil {
		return
	}
	ws := app.workspaceAdapter()
	ctx := context.Background()
	for _, id := range ws.ThreadIDs() {
		if ws.HasThread(id) {
			_ = ws.DeleteThread(ctx, id, false, false)
		}
	}
	store := app.sidecarStore()
	for id := range store.threads {
		delete(store.threads, id)
		delete(store.messages, id)
	}
	app.reconciledIndexRevision = ws.IndexRevision()
}

// setTestThreads replaces synthetic live workspace threads through the
// workspace seam (Engine adapter) and installs their ephemeral Sidecar views.
// Tests should never poke private projection fields directly.
func setTestThreads(app *App, threads ...*Thread) {
	if app == nil {
		return
	}
	clearTestWorkspaceThreads(app)
	seedTestThreadsOrdered(app, threads...)
	for _, th := range threads {
		app.refreshThreadGoalSupport(th)
	}
	app.reconciledIndexRevision = app.workspaceAdapter().IndexRevision()
}

// setTestDemoThreads replaces synthetic Demo Fixture threads owned only by the
// UI-local Demo Fixture adapter and renders them through the composite seam.
func setTestDemoThreads(app *App, threads ...*Thread) {
	if app == nil {
		return
	}
	clearTestWorkspaceThreads(app)
	seedTestDemoThreadsOrdered(app, threads...)
	app.reconciledIndexRevision = app.workspaceAdapter().IndexRevision()
}

func appendTestThreads(app *App, threads ...*Thread) {
	if app == nil || len(threads) == 0 {
		return
	}
	seedTestThreadsOrdered(app, threads...)
	for _, th := range threads {
		app.refreshThreadGoalSupport(th)
	}
	app.reconciledIndexRevision = app.workspaceAdapter().IndexRevision()
}

func appendTestDemoThreads(app *App, threads ...*Thread) {
	if app == nil || len(threads) == 0 {
		return
	}
	seedTestDemoThreadsOrdered(app, threads...)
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
	for _, th := range threads {
		app.refreshThreadGoalSupport(th)
	}
	app.reconciledIndexRevision = app.workspaceAdapter().IndexRevision()
}

func prependTestDemoThreads(app *App, threads ...*Thread) {
	if app == nil || len(threads) == 0 {
		return
	}
	reversed := make([]*Thread, len(threads))
	for i, th := range threads {
		reversed[len(threads)-1-i] = th
	}
	seedTestDemoThreadsOrdered(app, reversed...)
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
		app.ensureEngine()
		if !ws.HasThread(th.ID) {
			record := fixtureThreadRecord(app, th)
			if _, err := ws.adoptRealThread(ctx, record); err != nil {
				_, _ = ws.RegisterThread(ctx, record)
			}
		}
		app.installThreadView(th)
	}
}

func seedTestDemoThreadsOrdered(app *App, threads ...*Thread) {
	if app == nil {
		return
	}
	ws := app.workspaceAdapter()
	for i := len(threads) - 1; i >= 0; i-- {
		th := threads[i]
		if th == nil {
			continue
		}
		if th.ID == "" {
			th.ID = app.nextID("th")
		}
		record := fixtureThreadRecord(app, th)
		if !ws.HasThread(th.ID) {
			if _, err := ws.demo.RegisterThread(context.Background(), record); err != nil {
				ws.demo.seedThread(record)
			}
		}
		app.installThreadView(th)
	}
}
