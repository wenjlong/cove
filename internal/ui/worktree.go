package coveui

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"cove/internal/core"
	"cove/internal/git"
)

func threadWorktreeKey(t *Thread) string {
	return normalizeWorktreeKey(t.RepoID, t.WorktreePath, t.Branch)
}

func (a *App) isRemovingWorktree(t *Thread) bool {
	return t.isWorktree() && a.removingWorktrees[threadWorktreeKey(t)]
}

func (a *App) reconcileWorktrees(repoID string, paths map[string]string, listed []git.WorktreeInfo) bool {
	byBranch := make(map[string]string, len(listed))
	for _, wt := range listed {
		byBranch[wt.Branch] = wt.Path
	}
	changed := false
	missing := make(map[string][]*Thread)
	for _, th := range a.Threads {
		if th.RepoID != repoID || !th.isWorktree() || th.IsDemo || th.WorktreeCreating || a.isRemovingWorktree(th) {
			continue
		}
		path := expandHome(th.WorktreePath)
		resolved, checked := paths[path]
		if !checked {
			continue
		}
		// Repair moved checkouts before deciding whether a session has lost its directory.
		if resolved == "" || !filepath.IsAbs(path) {
			if next := byBranch[th.Branch]; next != "" {
				resolved = next
			}
		}
		gone := resolved == ""
		if !gone && resolved != path {
			th.WorktreePath = resolved
			if !th.IsDemo {
				v := resolved
				a.persistEngineThreadPatch(th, core.ThreadPatch{WorktreePath: &v})
			}
			changed = true
		}
		recovered := th.worktreeMissing && !gone
		th.worktreeMissing = gone
		if recovered {
			a.refreshThreadDiffsAsync(th, nil, false)
		}
		if gone && filepath.IsAbs(path) {
			key := threadWorktreeKey(th)
			missing[key] = append(missing[key], th)
		}
	}
	// Drop only empty placeholders from the index. Never prune conversation files on refresh.
	removed := make(map[*Thread]bool)
	for key, group := range missing {
		if slices.ContainsFunc(group, a.keepWorktreeSession) {
			continue
		}
		delete(a.WorktreeCardCollapsed, key)
		delete(a.WorktreeNames, key)
		for _, th := range group {
			removed[th] = true
			a.cleanupThreadState(th.ID, th.WorktreePath)
			a.removeThreadFromTabs(th.ID)
			if a.ActiveThreadID == th.ID {
				a.ActiveThreadID = ""
			}
		}
	}
	if len(removed) > 0 {
		var removedIDs []string
		for th := range removed {
			if !th.IsDemo {
				removedIDs = append(removedIDs, th.ID)
			}
		}
		a.Threads = slices.DeleteFunc(a.Threads, func(th *Thread) bool { return removed[th] })
		for _, id := range removedIDs {
			a.deleteEngineThreadRecord(id)
		}
	}
	return changed || len(removed) > 0
}

func (a *App) keepWorktreeSession(th *Thread) bool {
	if th.Status != StatusReady || th.RunHandle != nil || th.background != nil || th.Term != nil || th.termOpening ||
		th.AgentTerm != nil || th.cancelTUIStart != nil || th.tuiUsed || len(th.tasks) > 0 {
		return true
	}
	if th.SessionID != "" || th.Pinned || th.CustomTitle != "" || th.ExternalID != "" || th.goal != nil ||
		len(th.Messages) > 0 || len(th.Queue) > 0 || len(th.ReviewNotes) > 0 {
		return true
	}
	for _, pane := range a.Panes {
		for _, tab := range pane.Tabs {
			if tab.ThreadID == th.ID && (tab.Pinned || tab.ComposerInput != "" || tab.TrayInput != "" ||
				len(tab.Attachments) > 0 || len(tab.QuotedRefs) > 0) {
				return true
			}
		}
	}
	return false
}

func worktreeBase(t *Thread, repo *Repo) string {
	if t.BaseBranch != "" {
		return t.BaseBranch
	}
	return repo.BaseBranch
}

func (a *App) inspectWorktreeRemoval(t *Thread) {
	if t == nil || t.IsDemo {
		return
	}
	state := &a.ConfirmDelete
	state.Checking, state.Err = true, nil
	state.Inspection = git.WorktreeRemoval{}
	repo := a.repoByID(t.RepoID)
	if repo == nil {
		state.Checking, state.Err = false, core.ErrRepoNotFound
		return
	}
	root, path, base := repo.Path, t.WorktreePath, worktreeBase(t, repo)
	request := a.nextID("delete")
	state.request = request
	go func() {
		inspection, err := git.InspectWorktreeRemoval(context.Background(), root, path, base)
		a.runOnUI(func() {
			if a.ConfirmDelete.request != request {
				return
			}
			a.ConfirmDelete.Checking = false
			a.ConfirmDelete.Err = err
			a.ConfirmDelete.Inspection = inspection
			a.markOverlays()
		})
	}()
}

// deleteThreadByID starts Git work from the UI thread and delivers its result there.
func (a *App) deleteThreadByID(ctx context.Context, id string, discardIgnored bool, done func(git.WorktreeRemoval, error)) {
	t := a.threadByID(id)
	if err := ctx.Err(); err != nil {
		done(git.WorktreeRemoval{}, err)
		return
	}
	if t == nil {
		done(git.WorktreeRemoval{}, core.ErrThreadNotFound)
		return
	}
	if t.IsDemo || !t.isWorktree() {
		remove := func() {
			a.forgetWorktree(id)
			done(git.WorktreeRemoval{}, nil)
		}
		if !a.stopBackgroundBefore(remove, t) {
			remove()
		}
		return
	}
	repo := a.repoByID(t.RepoID)
	if repo == nil {
		done(git.WorktreeRemoval{}, core.ErrRepoNotFound)
		return
	}
	key := threadWorktreeKey(t)
	if a.removingWorktrees[key] {
		done(git.WorktreeRemoval{}, core.ErrWorktreeBusy)
		return
	}
	for _, sibling := range a.Threads {
		if !sibling.isWorktree() || threadWorktreeKey(sibling) != key {
			continue
		}
		if busy, _ := threadActiveRun(sibling); busy || sibling.WorktreeCreating {
			done(git.WorktreeRemoval{}, core.ErrWorktreeBusy)
			return
		}
	}
	if a.removingWorktrees == nil {
		a.removingWorktrees = make(map[string]bool)
	}
	a.removingWorktrees[key] = true
	root, path, base := repo.Path, t.WorktreePath, worktreeBase(t, repo)
	remove := git.RemoveWorktree
	if discardIgnored {
		remove = git.RemoveWorktreeIncludingIgnored
	}
	go func() {
		// Finish reconciling desktop state even if a remote caller disconnects.
		result, err := remove(context.WithoutCancel(ctx), root, path, base)
		a.runOnUI(func() {
			delete(a.removingWorktrees, key)
			// Keep sibling sessions and their history until Git removes the checkout.
			if err == nil && a.threadByID(id) == nil {
				for _, sibling := range a.Threads {
					if sibling.isWorktree() && threadWorktreeKey(sibling) == key {
						id = sibling.ID
						break
					}
				}
			}
			if err == nil {
				a.forgetWorktree(id)
			}
			done(result, err)
		})
	}()
}

func (a *App) confirmWorktreeRemoval(discardIgnored bool) {
	state := &a.ConfirmDelete
	if !state.Open || state.Removing {
		return
	}
	id, request := state.ThreadID, state.request
	state.Removing = true
	a.markOverlays()
	a.deleteThreadByID(context.Background(), id, discardIgnored, func(result git.WorktreeRemoval, err error) {
		if a.ConfirmDelete.ThreadID == id && a.ConfirmDelete.request == request {
			a.ConfirmDelete.Removing = false
			a.ConfirmDelete.Err = err
			a.ConfirmDelete.Open = err != nil && a.ConfirmDelete.Open
		}
		if err == nil && result.PreserveBranch {
			a.toast(a.tf("confirm.worktreeBranchKept", map[string]any{"branch": result.Branch}))
		}
		a.Sync()
	})
}

func (a *App) worktreeRemovalError(err error) string {
	switch {
	case errors.Is(err, core.ErrWorktreeBusy):
		return a.t("confirm.worktreeBusy")
	case errors.Is(err, git.ErrWorktreeDirty):
		return a.t("confirm.worktreeChanged")
	case errors.Is(err, git.ErrDetachedWorktree):
		return a.t("confirm.worktreeDetached")
	default:
		return a.tf("confirm.worktreeError", map[string]any{"error": err.Error()})
	}
}
