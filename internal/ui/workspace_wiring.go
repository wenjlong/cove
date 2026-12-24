package coveui

import (
	"slices"

	"cove/internal/core"
)

// workspaceAdapter lazily creates the UI workspace seam and keeps its Engine
// adapter pointing at the App's canonical *core.Engine.
func (a *App) workspaceAdapter() *compositeWorkspace {
	if a == nil {
		return newCompositeWorkspace(nil)
	}
	if a.ws == nil {
		a.ws = newCompositeWorkspace(demoWorkspaceFromViews(a.Repos, a.Threads))
		if a.Engine != nil {
			a.ws.setEngine(a.Engine)
		}
	}
	return a.ws
}

func (a *App) workspaceMutator() workspaceMutator {
	return a.workspaceAdapter()
}

func (a *App) workspaceReader() workspaceReader {
	return a.workspaceAdapter()
}

func (a *App) sidecarStore() *sidecarStore {
	if a == nil {
		return newSidecarStore()
	}
	if a.sidecars == nil {
		a.sidecars = newSidecarStore()
	}
	return a.sidecars
}

// resetWorkspaceDemoFixtures rebuilds the UI-local Demo Fixture overlay from
// the current rendered views after preferences replace the initial seed data.
func (a *App) resetWorkspaceDemoFixtures() {
	if a == nil {
		return
	}
	ws := a.workspaceAdapter()
	ws.demo.replaceWith(demoWorkspaceFromViews(a.Repos, a.Threads))
	a.reconciledIndexRevision = ws.IndexRevision()
}

// demoWorkspaceFromViews promotes current UI Demo Fixtures into the UI-local
// Demo Fixture adapter. Demo values never enter *core.Engine, persistence, or
// remote sync.
func demoWorkspaceFromViews(repos []Repo, threads []*Thread) *demoWorkspaceAdapter {
	demo := newDemoWorkspaceAdapter()
	repoNameByID := make(map[string]string)
	for _, repo := range repos {
		if !repo.IsDemo {
			continue
		}
		demo.seedRepo(engineRepoRecord(repo))
		repoNameByID[repo.ID] = repo.Name
	}
	for _, th := range threads {
		if th == nil || !th.IsDemo {
			continue
		}
		record := engineThreadRecord(nil, th)
		if record.RepoName == "" {
			record.RepoName = repoNameByID[th.RepoID]
		}
		if len(th.Files) > 0 {
			record.Diffs = make([]core.DiffFile, 0, len(th.Files))
			for _, f := range th.Files {
				if f == nil {
					continue
				}
				record.Diffs = append(record.Diffs, core.DiffFile{
					ID: f.Path, Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind,
					Added: f.Added, Deleted: f.Deleted,
				})
			}
		}
		record.ReviewNotes = slices.Clone(th.ReviewNotes)
		demo.seedThread(record)
	}
	return demo
}

// reconcileWorkspaceInvalidation prunes Sidecars and rendered views whenever
// the canonical workspace index materially changes. It runs on the UI thread
// and is index-driven rather than event-kind-specific.
func (a *App) reconcileWorkspaceInvalidation(force bool) sidecarPruneResult {
	if a == nil {
		return sidecarPruneResult{}
	}
	ws := a.workspaceAdapter()
	rev := ws.IndexRevision()
	if !force && rev == a.reconciledIndexRevision {
		return sidecarPruneResult{}
	}
	reader := a.workspaceReader()
	for _, th := range a.Threads {
		if th == nil || th.ID == "" {
			continue
		}
		if _, err := reader.ThreadByID(th.ID); err == nil {
			a.sidecarStore().thread(th.ID)
		}
	}
	result := a.sidecarStore().reconcile(reader)
	removedThreads := make(map[string]bool, len(result.Threads))
	for _, id := range result.Threads {
		removedThreads[id] = true
	}
	if len(removedThreads) > 0 {
		for _, th := range a.Threads {
			if th == nil || !removedThreads[th.ID] {
				continue
			}
			if th.Term != nil {
				th.Term.Close()
				th.Term = nil
			}
			th.closeAgentTUI()
			a.cleanupThreadState(th.ID, th.WorktreePath)
			a.removeThreadFromTabs(th.ID)
		}
		a.Threads = slices.DeleteFunc(a.Threads, func(th *Thread) bool {
			return th != nil && removedThreads[th.ID]
		})
		alive := make([]string, 0, len(a.Threads))
		for _, th := range a.Threads {
			if th != nil {
				alive = append(alive, th.ID)
			}
		}
		a.ActiveThreadID = fallbackSelection(a.ActiveThreadID, alive)
		a.ActiveFileIdx = 0
	}
	if len(result.Repos) > 0 {
		removedRepos := make(map[string]bool, len(result.Repos))
		for _, id := range result.Repos {
			removedRepos[id] = true
			a.cleanupRepoState(id)
		}
		a.Repos = slices.DeleteFunc(a.Repos, func(r Repo) bool { return removedRepos[r.ID] })
	}
	a.reconciledIndexRevision = rev
	return result
}

// workspaceIndexRevisionForTest exposes the composite seam revision for
// deterministic invalidation tests.
func (a *App) workspaceIndexRevisionForTest() uint64 {
	if a == nil || a.ws == nil {
		return 0
	}
	return a.ws.IndexRevision()
}
