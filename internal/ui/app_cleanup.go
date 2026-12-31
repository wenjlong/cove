package coveui

import (
	"context"
	"fmt"
	"strings"

	"cove/internal/core"
)

// deleteSessionOnly removes a single agent conversation inside a multi-session
// worktree without deleting the underlying Git worktree or branch on disk.
func (a *App) togglePinThread(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	next := !t.Pinned
	if updated, ok := a.commitThreadMutation(t, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadPinned(context.Background(), id, next)
	}); !ok {
		return
	} else {
		t.Pinned = updated.Pinned
	}
	if a.engineBackedThread(t) {
		a.savePreferences()
	}
	a.markSidebar()
}

func (a *App) cleanupThreadState(threadID, worktreePath string) {
	if a.PreviewThreadID == threadID {
		a.clearPreviewFile()
	}
	if sc := a.sidecarStore().lookupThread(threadID); sc != nil {
		sc.PreviewFile = nil
		sc.MDPreviewMode = nil
		sc.Files = nil
		sc.TerminalLogs = nil
	}
	if worktreePath != "" {
		for k := range a.modelCatalogs {
			if k.workDir == worktreePath {
				delete(a.modelCatalogs, k)
			}
		}
	}
}

func (a *App) cleanupRepoState(repoID string) {
	delete(a.LastBaseBranches, repoID)
	delete(a.overlaps.byRepo, repoID)
}

func (a *App) deleteSessionOnly(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	a.cancelThreadTurn(t)
	if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
		// Terminate any pooled persistent ACP worker for this session off the UI thread.
		go closer.CloseThread(t.ID)
	}
	a.deleteThreadsCanonical(id)
	a.ActiveFileIdx = 0
	if a.engineBackedThread(t) {
		a.savePreferences()
	}
}

func (a *App) forgetWorktree(id string) {
	t := a.threadByID(id)
	if t == nil {
		return
	}
	// Main-repo and quick-chat sessions do not own an isolated worktree; delete
	// only the single conversation without touching sibling sessions or disk files.
	if !t.isWorktree() {
		a.deleteSessionOnly(id)
		return
	}
	targetKey := threadWorktreeKey(t)
	engineBacked := a.engineBackedThread(t)

	// Deleting a worktree removes all sibling sessions sharing that worktree.
	var removedIDs []string
	for _, th := range a.threads() {
		if !th.isWorktree() || threadWorktreeKey(th) != targetKey {
			continue
		}
		a.cancelThreadTurn(th)
		if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
			go closer.CloseThread(th.ID)
		}
		removedIDs = append(removedIDs, th.ID)
	}
	a.deleteWorktreeSidecar(targetKey)
	if len(removedIDs) > 0 {
		a.deleteThreadsCanonical(removedIDs...)
	}
	a.ActiveFileIdx = 0
	if engineBacked {
		a.savePreferences()
	}
}

// removeRepo unregisters a repository from Cove's sidebar and closes its open
// session tabs without deleting any files or Git worktrees on disk.
func (a *App) removeRepo(repoID string) {
	repo := a.repoByID(repoID)
	if repo == nil {
		return
	}
	repoName := repo.Name
	engineBacked := a.engineBackedRepo(*repo)

	var removedIDs []string
	for _, th := range a.threads() {
		if th.RepoID != repoID {
			continue
		}
		a.cancelThreadTurn(th)
		if closer, ok := a.Runner.(interface{ CloseThread(string) }); ok {
			go closer.CloseThread(th.ID)
		}
		removedIDs = append(removedIDs, th.ID)
	}
	if len(removedIDs) > 0 {
		a.deleteThreadsCanonical(removedIDs...)
	}
	a.cleanupRepoState(repoID)
	_ = a.workspaceMutator().RemoveRepo(context.Background(), repoID)
	a.reconcileWorkspaceInvalidation(true)
	if len(a.threads()) > 0 && a.threadByID(a.ActiveThreadID) == nil {
		a.ActiveThreadID = a.threads()[0].ID
	} else if len(a.threads()) == 0 {
		a.ActiveThreadID = ""
	}
	a.ActiveFileIdx = 0
	if engineBacked {
		a.savePreferences()
	}
	_ = repoName
}

var coveCodenames = []string{
	"swift-harbor", "calm-reef", "coral-bay", "silver-tide",
	"cobalt-cove", "amber-wave", "clear-inlet", "pine-fjord",
	"bright-pier", "mist-shoal", "cedar-brook", "north-wind",
}

func (a *App) nextCodenameSlug() string {
	used := map[string]bool{}
	for _, th := range a.threads() {
		used[th.shortBranch()] = true
		used[th.Branch] = true
	}
	for i := 0; i < len(coveCodenames); i++ {
		cand := coveCodenames[(a.seq+i)%len(coveCodenames)]
		if !used[cand] && !used["feat/"+cand] {
			return cand
		}
	}
	return fmt.Sprintf("cove-%d", a.seq+1)
}

func (a *App) branchSlugForPrompt(prompt string) string {
	if s := slugifyBranchRaw(prompt); s != "" {
		return s
	}
	return a.nextCodenameSlug()
}

func slugifyBranch(s string) string {
	if out := slugifyBranchRaw(s); out != "" {
		return out
	}
	return coveCodenames[0]
}

func slugifyBranchRaw(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 22 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func sanitizePkg(slug string) string {
	var b strings.Builder
	for _, r := range slug {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "task"
	}
	return b.String()
}

func promptTitle(text string) string {
	return truncateRunes(strings.Join(strings.Fields(text), " "), 44)
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}

// tooltipText keeps hover tooltips compact and legible when backing fields
// span multiple paragraphs.
func tooltipText(s string) string {
	return truncateTooltip(s, 200, 6)
}

func truncateTooltip(text string, maxRunes, maxLines int) string {
	text = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if text == "" {
		return ""
	}
	truncated := false
	if maxLines > 0 {
		lines := strings.Split(text, "\n")
		if len(lines) > maxLines {
			text = strings.TrimRight(strings.Join(lines[:maxLines], "\n"), " \t\n")
			truncated = true
		}
	}
	if maxRunes > 0 {
		if r := []rune(text); len(r) > maxRunes {
			text = strings.TrimRight(string(r[:maxRunes]), " \t\n")
			truncated = true
		}
	}
	if truncated {
		return strings.TrimSuffix(text, "…") + "…"
	}
	return text
}
