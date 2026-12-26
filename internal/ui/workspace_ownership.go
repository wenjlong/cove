package coveui

// engineBackedThread reports whether a transient thread view belongs to the
// Workspace Engine (or is a newly created real thread that will be adopted).
// UI-local Demo Fixture threads are owned only by the Demo Fixture adapter.
func (a *App) engineBackedThread(th *Thread) bool {
	return a != nil && th != nil && a.workspaceAdapter().threadBackedByEngine(th.ID)
}

func (a *App) engineBackedThreadID(id string) bool {
	return a != nil && id != "" && a.workspaceAdapter().threadBackedByEngine(id)
}

// engineBackedRepo reports whether a repository view belongs to the Workspace
// Engine (or is a newly created real repository). Demo Fixture repositories are
// owned only by the UI-local Demo Fixture adapter and never touch disk, Git,
// persistence, or snapshots through those paths.
func (a *App) engineBackedRepo(r Repo) bool {
	return a != nil && a.workspaceAdapter().repoBackedByEngine(r.ID)
}

func (a *App) engineBackedRepoID(id string) bool {
	return a != nil && id != "" && a.workspaceAdapter().repoBackedByEngine(id)
}

// engineOwnsThreadID reports whether the Workspace Engine currently owns id.
func (a *App) engineOwnsThreadID(id string) bool {
	return a != nil && id != "" && a.workspaceAdapter().engineOwnsThread(id)
}

// engineOwnsRepoID reports whether the Workspace Engine currently owns id.
func (a *App) engineOwnsRepoID(id string) bool {
	return a != nil && id != "" && a.workspaceAdapter().engineOwnsRepo(id)
}
