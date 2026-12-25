package coveui

import (
	"slices"

	"cove/internal/core"
)

// workspaceAdapter lazily creates the UI workspace seam and keeps its Engine
// adapter pointing at the App's canonical *core.Engine. It is safe to call
// from background goroutines because lazy initialization and Engine attachment
// are synchronized.
func (a *App) workspaceAdapter() *compositeWorkspace {
	if a == nil {
		return newCompositeWorkspace(nil)
	}
	a.wsMu.Lock()
	if a.ws == nil {
		a.ws = newCompositeWorkspace(demoWorkspaceFromViews(nil, a.Threads))
	}
	ws := a.ws
	a.wsMu.Unlock()
	if eng := a.engineSnapshot(); eng != nil {
		ws.setEngine(eng)
	}
	return ws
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
	aliveRepos := make(map[string]bool)
	for _, repo := range reader.Repos() {
		if repo.ID != "" {
			aliveRepos[repo.ID] = true
		}
	}
	var vanishedRepos []string
	for id := range a.knownRepoIDs {
		if !aliveRepos[id] {
			vanishedRepos = append(vanishedRepos, id)
		}
	}
	a.knownRepoIDs = aliveRepos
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
	removedRepos := make(map[string]bool, len(vanishedRepos)+len(result.Repos))
	for _, id := range vanishedRepos {
		removedRepos[id] = true
	}
	for _, id := range result.Repos {
		removedRepos[id] = true
	}
	// A repository disappearing from the workspace index also removes its
	// sessions from desktop views, tabs, and selection.
	if len(removedRepos) > 0 {
		for _, th := range a.Threads {
			if th != nil && removedRepos[th.RepoID] {
				removedThreads[th.ID] = true
				if th.Term != nil {
					th.Term.Close()
					th.Term = nil
				}
				th.closeAgentTUI()
				a.cleanupThreadState(th.ID, th.WorktreePath)
				a.removeThreadFromTabs(th.ID)
			}
		}
		for id := range removedRepos {
			a.cleanupRepoState(id)
			if a.repoMenu.id == id {
				a.closeRepoMenu()
			}
			if a.NewWorktree.Open && a.NewWorktree.RepoID == id {
				a.NewWorktree.Open = false
				a.NewWorktree.BranchDropOpen = false
				a.NewWorktree.AgentDropOpen = false
			}
		}
		for _, p := range a.Panes {
			if p == nil {
				continue
			}
			for _, tab := range p.Tabs {
				if tab != nil && removedRepos[tab.TargetRepoID] {
					tab.clearWorktreeTarget()
				}
			}
		}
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
	// Fall back repository selection in every open blank tab when its selected
	// ID vanished or the canonical order changed.
	for _, p := range a.Panes {
		if p == nil {
			continue
		}
		for _, tab := range p.Tabs {
			if tab != nil {
				a.repoForTab(tab)
			}
		}
	}
	if tab := a.activeTab(); tab != nil {
		if repo, ok := a.repoForTab(tab); ok {
			a.setActiveRepoSelection(repo.ID)
		} else {
			a.setActiveRepoSelection("")
		}
	}
	a.reconciledIndexRevision = rev
	return result
}
