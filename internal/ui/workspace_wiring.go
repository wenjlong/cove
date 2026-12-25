package coveui

import (
	"slices"
	"strings"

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
		a.ws = newCompositeWorkspace(demoWorkspaceFromViews(nil, nil))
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

func (a *App) nav() *navigationSidecar {
	if a == nil {
		return newNavigationSidecar()
	}
	store := a.sidecarStore()
	if a.navigationSidecar == nil {
		a.navigationSidecar = store.nav()
	}
	if store.navigation != a.navigationSidecar {
		store.navigation = a.navigationSidecar
	}
	return a.navigationSidecar
}

func (a *App) sidecarStore() *sidecarStore {
	if a == nil {
		return newSidecarStore()
	}
	if a.sidecars == nil {
		a.sidecars = newSidecarStore()
	}
	if a.navigationSidecar == nil {
		a.navigationSidecar = a.sidecars.nav()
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
		demo.seedRepo(core.Repo{
			ID:             repo.ID,
			Name:           repo.Name,
			Path:           repo.Path,
			BaseBranch:     repo.BaseBranch,
			CurrentBranch:  repo.CurrentBranch,
			DetachedHead:   repo.DetachedHead,
			Branches:       slices.Clone(repo.Branches),
			NonGit:         repo.NonGit,
			SubRepos:       slices.Clone(repo.SubRepos),
			RemoteHost:     repo.RemoteHost,
			RemoteSlug:     repo.RemoteSlug,
			AvatarPath:     repo.AvatarPath,
			Pinned:         repo.Pinned,
			ExternalSource: repo.ExternalSource,
			ExternalID:     repo.ExternalID,
		})
		repoNameByID[repo.ID] = repo.Name
	}
	for _, th := range threads {
		if th == nil || !th.IsDemo {
			continue
		}
		record := initialThreadRecord(nil, th, true)
		if record.RepoName == "" {
			record.RepoName = repoNameByID[th.RepoID]
		}
		record.ReviewNotes = slices.Clone(th.ReviewNotes)
		demo.seedThread(record)
		for _, msg := range th.Messages {
			if msg == nil || msg.ID == "" {
				continue
			}
			for _, card := range msg.Approvals {
				if card == nil || card.State != ApprovalPending {
					continue
				}
				id := card.ID
				if id == "" {
					id = th.ID + "-" + msg.ID + "-approval"
				}
				demo.seedPendingApproval(core.Approval{
					ID:             id,
					HookApprovalID: card.HookApprovalID,
					ThreadID:       th.ID,
					MessageID:      msg.ID,
					ToolID:         card.ToolID,
					Command:        card.Headline,
					Provider:       string(th.Provider),
				})
			}
		}
	}
	return demo
}

// reconcileWorkspaceInvalidation prunes Sidecars and rendered thread navigation
// whenever the canonical workspace index materially changes. It runs on the UI
// thread and is index-driven rather than event-kind-specific. Thread views
// themselves are composed lazily from per-ID workspace reads plus Thread
// Sidecars, so vanished IDs simply stop resolving.
func (a *App) reconcileWorkspaceInvalidation(force bool) sidecarPruneResult {
	if a == nil {
		return sidecarPruneResult{}
	}
	ws := a.workspaceAdapter()
	rev := ws.IndexRevision()
	if !force && rev == a.reconciledIndexRevision {
		return sidecarPruneResult{}
	}
	if a.reconcilingWorkspace {
		return sidecarPruneResult{}
	}
	a.reconcilingWorkspace = true
	defer func() { a.reconcilingWorkspace = false }()
	// Mark reconciled before any tab closes call Sync so nested reconciliation
	// does not repeat the same index transition.
	a.reconciledIndexRevision = rev

	reader := a.workspaceReader()
	aliveRepos := make(map[string]bool)
	for _, repo := range reader.Repos() {
		if repo.ID != "" {
			aliveRepos[repo.ID] = true
		}
	}
	aliveThreadIDs := reader.ThreadIDs()
	aliveThreads := make(map[string]bool, len(aliveThreadIDs))
	for _, id := range aliveThreadIDs {
		if id != "" {
			aliveThreads[id] = true
		}
	}

	var vanishedRepos []string
	for id := range a.knownRepoIDs {
		if !aliveRepos[id] {
			vanishedRepos = append(vanishedRepos, id)
		}
	}
	a.knownRepoIDs = aliveRepos
	var vanishedThreads []string
	for id := range a.knownThreadIDs {
		if !aliveThreads[id] {
			vanishedThreads = append(vanishedThreads, id)
		}
	}
	a.knownThreadIDs = aliveThreads

	// Clean up per-thread UI-only state on vanished views; the Sidecar store
	// reconciliation below closes terminals, cancels TUI contexts, and prunes
	// sidecars purely from index membership.
	store := a.sidecarStore()
	for _, sc := range store.threadViews() {
		if sc == nil || sc.view == nil || aliveThreads[sc.view.ID] {
			continue
		}
		a.cleanupThreadState(sc.view.ID, sc.view.WorktreePath)
	}

	result := store.reconcile(reader)
	removedThreads := make(map[string]bool, len(result.Threads)+len(vanishedThreads))
	for _, id := range result.Threads {
		removedThreads[id] = true
	}
	for _, id := range vanishedThreads {
		removedThreads[id] = true
	}
	removedRepos := make(map[string]bool, len(vanishedRepos)+len(result.Repos))
	for _, id := range vanishedRepos {
		removedRepos[id] = true
	}
	for _, id := range result.Repos {
		removedRepos[id] = true
	}

	if len(removedRepos) > 0 {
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
		for id := range removedThreads {
			a.cleanupThreadState(id, "")
			a.removeThreadFromTabs(id)
		}
		// Fall back active thread selection using canonical index order.
		a.ActiveThreadID = fallbackSelection(a.ActiveThreadID, aliveThreadIDs)
		a.ActiveFileIdx = 0
		a.pruneNavHistory(aliveThreads)
		if a.ActiveThreadID == "" {
			a.syncActiveThreadFromFocus()
		}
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
	return result
}

// pruneNavHistory removes vanished thread IDs from ephemeral navigation history
// while preserving page entries and clamping the cursor.
func (a *App) pruneNavHistory(alive map[string]bool) {
	if a == nil || a.navigationSidecar == nil || len(a.NavHistory) == 0 {
		return
	}
	oldIdx := a.NavIdx
	newIdx := 0
	filtered := a.NavHistory[:0]
	for i, entry := range a.NavHistory {
		if strings.HasPrefix(entry, navPagePrefix) || alive[entry] {
			if i <= oldIdx {
				newIdx = len(filtered)
			}
			filtered = append(filtered, entry)
		}
	}
	a.NavHistory = filtered
	if len(a.NavHistory) == 0 {
		a.NavIdx = 0
		return
	}
	if newIdx >= len(a.NavHistory) {
		newIdx = len(a.NavHistory) - 1
	}
	if newIdx < 0 {
		newIdx = 0
	}
	a.NavIdx = newIdx
}
