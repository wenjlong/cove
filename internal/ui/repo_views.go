package coveui

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"cove/internal/core"
)

// repos composes transient repository views on demand from immutable Workspace
// Engine reads plus UI-thread repository Sidecars keyed by repository ID.
// Desktop UI never stores a persistent canonical repository list.
func (a *App) repos() []Repo {
	if a == nil {
		return nil
	}
	ws := a.workspaceAdapter()
	coreRepos := a.workspaceReader().Repos()
	out := make([]Repo, 0, len(coreRepos))
	for _, cr := range coreRepos {
		out = append(out, a.composeRepoView(cr, ws))
	}
	return out
}

func (a *App) composeRepoView(cr core.Repo, ws *compositeWorkspace) Repo {
	ui := Repo{
		ID:             cr.ID,
		Name:           cr.Name,
		Path:           cr.Path,
		BaseBranch:     cr.BaseBranch,
		CurrentBranch:  cr.CurrentBranch,
		DetachedHead:   cr.DetachedHead,
		Branches:       slices.Clone(cr.Branches),
		NonGit:         cr.NonGit,
		SubRepos:       slices.Clone(cr.SubRepos),
		RemoteHost:     cr.RemoteHost,
		RemoteSlug:     cr.RemoteSlug,
		AvatarPath:     cr.AvatarPath,
		Pinned:         cr.Pinned,
		ExternalSource: cr.ExternalSource,
		ExternalID:     cr.ExternalID,
	}
	// Lazily create the repository Sidecar on first compose by ID.
	a.sidecarStore().repo(cr.ID)
	return ui
}

func (a *App) repoByID(id string) *Repo {
	if a == nil || id == "" {
		return nil
	}
	cr, err := a.workspaceReader().RepoByID(id)
	if err != nil {
		return nil
	}
	view := a.composeRepoView(cr, a.workspaceAdapter())
	return &view
}

func (a *App) repoIndexByID(id string) int {
	for i, r := range a.repos() {
		if r.ID == id {
			return i
		}
	}
	return 0
}

func (a *App) repoCollapsed(id string) bool {
	if a == nil || id == "" {
		return false
	}
	sc := a.sidecarStore().repo(id)
	return sc != nil && sc.Collapsed
}

func (a *App) setRepoCollapsed(id string, collapsed bool) {
	if a == nil || id == "" {
		return
	}
	if sc := a.sidecarStore().repo(id); sc != nil {
		sc.Collapsed = collapsed
	}
}

func repoIDFromWorktreeKey(key string) string {
	id, _, _ := strings.Cut(key, "::")
	return id
}

func (a *App) worktreeCollapsed(key string) bool {
	if a == nil || key == "" {
		return false
	}
	sc := a.sidecarStore().repo(repoIDFromWorktreeKey(key))
	return sc != nil && sc.CollapsedWorktrees[key]
}

func (a *App) setWorktreeCollapsed(key string, collapsed bool) {
	if a == nil || key == "" {
		return
	}
	sc := a.sidecarStore().repo(repoIDFromWorktreeKey(key))
	if sc == nil {
		return
	}
	if !collapsed {
		delete(sc.CollapsedWorktrees, key)
		return
	}
	if sc.CollapsedWorktrees == nil {
		sc.CollapsedWorktrees = make(map[string]bool)
	}
	sc.CollapsedWorktrees[key] = true
}

func (a *App) worktreeName(key string) string {
	if a == nil || key == "" {
		return ""
	}
	sc := a.sidecarStore().repo(repoIDFromWorktreeKey(key))
	if sc == nil {
		return ""
	}
	return sc.WorktreeNames[key]
}

func (a *App) setWorktreeName(key, name string) {
	if a == nil || key == "" {
		return
	}
	sc := a.sidecarStore().repo(repoIDFromWorktreeKey(key))
	if sc == nil {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		delete(sc.WorktreeNames, key)
		return
	}
	if sc.WorktreeNames == nil {
		sc.WorktreeNames = make(map[string]string)
	}
	sc.WorktreeNames[key] = name
}

func (a *App) deleteWorktreeSidecar(key string) {
	if a == nil || key == "" {
		return
	}
	sc := a.sidecarStore().repo(repoIDFromWorktreeKey(key))
	if sc == nil {
		return
	}
	delete(sc.CollapsedWorktrees, key)
	delete(sc.WorktreeNames, key)
}

// repoForTab resolves a blank tab's selected repository by ID against the
// current workspace index, falling back safely when the selected ID vanished.
func (a *App) repoForTab(tab *ChatTab) (Repo, bool) {
	repos := a.repos()
	if len(repos) == 0 {
		if tab != nil {
			tab.NewRepoIdx = 0
			tab.NewRepoID = ""
		}
		return Repo{}, false
	}
	if tab == nil {
		return repos[0], true
	}
	if id := strings.TrimSpace(tab.NewRepoID); id != "" {
		for i, repo := range repos {
			if repo.ID == id {
				tab.NewRepoIdx = i
				return repo, true
			}
		}
		tab.NewRepoID = repos[0].ID
		tab.NewRepoIdx = 0
		return repos[0], true
	}
	if tab.NewRepoIdx >= 0 && tab.NewRepoIdx < len(repos) {
		tab.NewRepoID = repos[tab.NewRepoIdx].ID
		return repos[tab.NewRepoIdx], true
	}
	tab.NewRepoIdx = 0
	tab.NewRepoID = repos[0].ID
	return repos[0], true
}

func (a *App) selectTabRepo(tab *ChatTab, repoID string) {
	if tab == nil {
		return
	}
	tab.NewRepoID = repoID
	tab.NewRepoIdx = a.repoIndexByID(repoID)
	a.setActiveRepoSelection(repoID)
}

func (a *App) setActiveRepoSelection(repoID string) {
	if a == nil {
		return
	}
	for _, repo := range a.repos() {
		if sc := a.sidecarStore().repo(repo.ID); sc != nil {
			sc.Selected = repo.ID == repoID
		}
	}
}

// upsertRepoCanonical writes repository metadata through the workspace seam,
// ensuring real IDs are owned by the Workspace Engine and demo IDs stay local.
func (a *App) upsertRepoCanonical(cr core.Repo) (core.Repo, error) {
	if a == nil {
		return core.Repo{}, errWorkspaceUnavailable
	}
	if !a.workspaceAdapter().ownsDemoRepo(cr.ID) {
		if a.ensureEngine() == nil {
			return core.Repo{}, errWorkspaceUnavailable
		}
	}
	return a.workspaceMutator().UpsertRepo(context.Background(), cr)
}

func (a *App) renameRepo(repoID, name string) {
	cr, err := a.workspaceReader().RepoByID(repoID)
	if err != nil {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = filepath.Base(cr.Path)
	}
	if _, err := a.workspaceMutator().RenameRepo(context.Background(), repoID, name); err != nil {
		return
	}
	if a.engineBackedRepoID(repoID) {
		a.savePreferences()
	}
	a.markSidebar()
}

func (a *App) reorderRepo(repoID string, delta int) {
	repos := a.repos()
	from := -1
	for i, repo := range repos {
		if repo.ID == repoID {
			from = i
			break
		}
	}
	if from < 0 {
		return
	}
	to := from + delta
	if to < 0 || to >= len(repos) {
		return
	}
	if err := a.workspaceMutator().ReorderRepo(context.Background(), repoID, to); err != nil {
		return
	}
	if a.engineBackedRepoID(repoID) {
		a.savePreferences()
	}
	a.markSidebar()
}
