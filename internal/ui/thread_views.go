package coveui

import (
	"context"
	"slices"

	"cove/internal/core"
)

// threads composes transient desktop thread views in canonical workspace order.
// Each view combines the per-ID workspace read plus the thread's Sidecar-owned
// ephemeral UI state. No canonical thread list is stored on App.
func (a *App) threads() []*Thread {
	if a == nil {
		return nil
	}
	ids := a.workspaceReader().ThreadIDs()
	if len(ids) == 0 {
		return nil
	}
	out := make([]*Thread, 0, len(ids))
	for _, id := range ids {
		if th := a.threadByID(id); th != nil {
			out = append(out, th)
		}
	}
	return out
}

// threadByID returns the transient view for one canonical thread ID, lazily
// creating its Sidecar view on first access. Revision-driven refreshes happen
// at invalidation/render points (or explicit event rendering), never mid-handler
// before pending UI mutations have been committed through the workspace seam.
func (a *App) threadByID(id string) *Thread {
	if a == nil || id == "" {
		return nil
	}
	reader := a.workspaceReader()
	if !reader.HasThread(id) {
		return nil
	}
	sc := a.sidecarStore().thread(id)
	if sc == nil {
		return nil
	}
	if sc.view != nil {
		return sc.view
	}
	return a.syncThreadView(id, true)
}

func (a *App) syncThreadView(id string, force bool) *Thread {
	if a == nil || id == "" {
		return nil
	}
	reader := a.workspaceReader()
	if !reader.HasThread(id) {
		return nil
	}
	store := a.sidecarStore()
	sc := store.thread(id)
	if sc == nil {
		return nil
	}
	rev := reader.ThreadRevision(id)
	if !force && sc.view != nil && sc.revision == rev {
		return sc.view
	}
	src, err := reader.ThreadByID(id)
	if err != nil {
		return nil
	}
	th := applyEngineThreadView(sc.view, src)
	th.IsDemo = a.workspaceAdapter().ownsDemoThread(id)
	sc.view = th
	sc.revision = rev
	store.pruneThreadMessages(id, src.Messages)
	return th
}

// installThreadView attaches an ephemeral UI thread view to its Sidecar. The
// view already reflects its canonical record at the current per-thread
// revision; later canonical changes refresh it on invalidation.
func (a *App) installThreadView(th *Thread) *Thread {
	if a == nil || th == nil || th.ID == "" {
		return th
	}
	sc := a.sidecarStore().thread(th.ID)
	sc.view = th
	sc.revision = a.workspaceReader().ThreadRevision(th.ID)
	return th
}

// publishNewThread registers a newly created thread in its owning workspace
// adapter (Demo Fixture adapter for demo IDs, Workspace Engine otherwise) and
// attaches its transient UI view to the thread Sidecar.
func (a *App) publishNewThread(th *Thread) *Thread {
	if a == nil || th == nil || th.ID == "" {
		return th
	}
	ws := a.workspaceAdapter()
	if th.IsDemo {
		if !ws.HasThread(th.ID) {
			_, _ = ws.demo.RegisterThread(context.Background(), engineThreadRecord(a, th))
		}
	} else {
		_, _ = a.ensureEngineThread(th)
	}
	return a.installThreadView(th)
}

// deleteThreadsCanonical removes thread IDs through the workspace mutation
// seam (routing each ID to its owning adapter) without echoing Engine events
// back to the caller, then reconciles Sidecars, tabs, and selection.
func (a *App) deleteThreadsCanonical(ids ...string) {
	if a == nil || len(ids) == 0 {
		return
	}
	ws := a.workspaceAdapter()
	ctx := context.Background()
	a.muteEngineEcho(func() {
		for _, id := range ids {
			if id == "" || !ws.HasThread(id) {
				continue
			}
			_ = ws.DeleteThread(ctx, id, false, false)
		}
	})
	a.reconcileWorkspaceInvalidation(true)
}

// markThreadViewSynced records that the Sidecar view already reflects the
// canonical mutation at the current per-thread revision, so the next render
// does not redundantly re-pull the whole thread transcript.
func (a *App) markThreadViewSynced(id string) {
	if a == nil || id == "" {
		return
	}
	if sc := a.sidecarStore().thread(id); sc != nil {
		sc.revision = a.workspaceReader().ThreadRevision(id)
	}
}

// syncThreadViewRevisions refreshes only views whose canonical revision moved,
// keeping unchanged sidebar/tab/chat state stable.
func (a *App) syncThreadViewRevisions() {
	if a == nil {
		return
	}
	reader := a.workspaceReader()
	for _, id := range reader.ThreadIDs() {
		a.syncThreadView(id, false)
	}
}

// removeThreadView drops one Sidecar-owned thread view when it vanished.
func (a *App) removeThreadView(id string) {
	if a == nil || id == "" {
		return
	}
	if store := a.sidecarStore(); store != nil {
		store.deleteThread(id)
	}
}

func threadDisplayTitle(c core.Thread) string {
	if c.CustomTitle != "" {
		return c.CustomTitle
	}
	return c.Title
}

func (a *App) threadCanonicalTitle(id string) (generated, custom, display string, ok bool) {
	th := a.threadByID(id)
	if th == nil {
		return "", "", "", false
	}
	return th.Title, th.CustomTitle, th.displayTitle(), true
}

func (a *App) canonicalThreadIDs() []string {
	return slices.Clone(a.workspaceReader().ThreadIDs())
}
