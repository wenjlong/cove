package coveui

import (
	"context"
	"strings"

	"cove/internal/core"
)

func (a *App) cloneHandoffFiles(th *Thread) []*DiffFile {
	if a.engineBackedThread(th) {
		return nil
	}
	src := th.Files
	// Only demo threads lack an asynchronous refresh. They still need
	// independent editor state when shown side by side.
	out := make([]*DiffFile, 0, len(src))
	for _, f := range src {
		if f == nil {
			continue
		}
		if f.PanelDiff != nil && f.PanelDiff.Old != nil && f.PanelDiff.New != nil {
			out = append(out, newDiffFile(f.Name, f.Path, f.ChangeKind, f.PanelDiff.Old.String(), f.PanelDiff.New.String()))
		} else {
			out = append(out, &DiffFile{Name: f.Name, Path: f.Path, ChangeKind: f.ChangeKind, Added: f.Added, Deleted: f.Deleted})
		}
	}
	return out
}

func (h *handoffInput) matches(t *Thread) bool {
	return t != nil && t.ID == h.sourceID && t.Provider == h.from && len(t.Messages) == h.messages
}

func (a *App) canStartHandoff(t *Thread, h *handoffInput) bool {
	if h == nil || !h.matches(t) || a.threadByID(t.ID) != t || h.target == t.Provider || !a.canSelectAgent(h.target) || a.isRemovingWorktree(t) {
		return false
	}
	for _, other := range a.threads() {
		if other != t && (!t.hasWorkspaceDir() || other.WorktreePath != t.WorktreePath) {
			continue
		}
		busy, _ := threadActiveRun(other)
		if other.AgentTerm != nil {
			select {
			case <-other.AgentTerm.Done():
			default:
				return false
			}
		}
		if busy || other.WorktreeCreating || other.Status != StatusReady || len(other.Queue) > 0 || other.cancelTUIStart != nil {
			return false
		}
	}
	return true
}

func (a *App) stageSwitch(tab *ChatTab, src *Thread, prov Provider, model, effort string) {
	h := a.makeHandoff(src, handoffContinue, prov, "", "", false)
	if tab.edit != nil || !a.canStartHandoff(src, h) {
		a.toast(a.t("handoff.busy"))
		return
	}
	h.model, h.effort = model, effort
	if prev := tab.pendingSwitch; prev != nil && prev.target == prov && prev.model == model {
		h.serviceTier = prev.serviceTier
	}
	tab.pendingSwitch = h
	a.closeModelPicker()
	a.markChat()
}

// The thread is Cove's timeline. The CLI session and its capabilities belong
// only to the previous provider and cannot be resumed by the receiving one.
func (a *App) switchAgent(t *Thread, h *handoffInput) bool {
	if t == nil || h == nil {
		return false
	}
	if !a.resetThreadAgentSession(t) {
		return false
	}
	selection := threadModelSelection{
		Provider:    string(h.target),
		ModelID:     h.model,
		ModelLabel:  a.composerModelLabel(h.target, h.model, h.effort, false),
		Effort:      h.effort,
		ServiceTier: h.serviceTier,
	}
	if updated, ok := a.commitThreadMutation(t, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadModel(context.Background(), t.ID, selection)
	}); !ok {
		return false
	} else {
		applyThreadModelView(t, updated)
		a.markThreadViewSynced(t.ID)
	}
	if updated, ok := a.commitThreadMutation(t, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadPermission(context.Background(), t.ID, string(h.mode))
	}); !ok {
		return false
	} else {
		applyThreadPermissionView(t, updated)
		a.markThreadViewSynced(t.ID)
	}
	return true
}

func (a *App) startHandoff(pane *ChatPane, src *Thread, h *handoffInput, text string) *Thread {
	if !a.canStartHandoff(src, h) || strings.TrimSpace(text) == "" {
		a.toast(a.t("handoff.busy"))
		return nil
	}
	target := a.handoffWorktreeToAgent(pane, src, h.target)
	if target == nil {
		return nil
	}
	if updated, ok := a.commitThreadMutation(target, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadHandoff(context.Background(), target.ID, threadHandoff{
			Source: src.ID, Goal: handoffClip(h.goal, 8000),
		})
	}); !ok {
		return nil
	} else {
		applyThreadHandoffView(target, updated)
		a.markThreadViewSynced(target.ID)
	}
	title := ""
	switch h.kind {
	case handoffReview:
		title = a.t("handoff.review") + " · " + src.displayTitle()
	case handoffVerify:
		title = a.t("handoff.verify") + " · " + src.displayTitle()
	}
	if title != "" {
		if updated, ok := a.commitThreadMutation(target, func(ws workspaceMutator) (core.Thread, error) {
			return ws.SetThreadGeneratedTitle(context.Background(), target.ID, title)
		}); !ok {
			return nil
		} else {
			applyThreadGeneratedTitleView(target, updated)
			a.markThreadViewSynced(target.ID)
		}
	}
	if updated, ok := a.commitThreadMutation(target, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadPermission(context.Background(), target.ID, string(h.mode))
	}); !ok {
		return nil
	} else {
		applyThreadPermissionView(target, updated)
		a.markThreadViewSynced(target.ID)
	}
	a.dispatchQueuedMessage(a.activeTab(), target, QueuedMessage{Text: text, handoff: h})
	a.Sync()
	return target
}

func (a *App) returnHandoff(pane *ChatPane, t *Thread, text string) {
	src := a.threadByID(t.HandoffSource)
	if src == nil || strings.TrimSpace(text) == "" {
		return
	}
	// Prefer the existing tab so split-pane drafts and attachments survive.
	for _, p := range a.Panes {
		for _, tab := range p.Tabs {
			if tab.ThreadID == src.ID {
				pane = p
				break
			}
		}
	}
	a.openThreadInPane(pane, src.ID)
	tab := a.activeTab()
	if tab.ComposerInput != "" {
		tab.ComposerInput += "\n\n"
	}
	tab.ComposerInput += providerDisplayName(t.Provider) + "\n" + strings.TrimSpace(text)
	a.Sync()
}
