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
	if _, err := app.workspaceAdapter().adoptRealRepo(context.Background(), record); err != nil {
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
