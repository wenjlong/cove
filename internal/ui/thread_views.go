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

// engineCallbackThread resolves a rendered thread view for Engine lifecycle
// callbacks. On headless fallbacks the callback can run on an Engine goroutine,
// so it only reads an already-rendered Sidecar view instead of composing or
// mutating Sidecar state off the UI thread.
func (a *App) engineCallbackThread(id string) *Thread {
	if a == nil || id == "" {
		return nil
	}
	if a.deferSignalSync.Load() {
		if a.sidecars == nil {
			return nil
		}
		sc := a.sidecars.lookupThread(id)
		if sc == nil {
			return nil
		}
		return sc.view
	}
	return a.threadByID(id)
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
		sc.syncFromView(sc.view)
		return sc.view
	}
	return a.syncThreadView(id, false)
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
	if sc.view != nil {
		// Capture direct ephemeral view changes before canonical fields refresh.
		sc.syncFromView(sc.view)
	}
	if !force && sc.view != nil {
		// Message revisions can advance with the thread revision; pull only the
		// changed header/messages by ID. No whole-workspace transcript clone.
	}
	header, err := reader.ThreadHeaderByID(id)
	if err != nil {
		return nil
	}
	th := applyEngineThreadHeader(sc.view, header)
	sc.syncFromView(th)
	a.syncThreadMessages(id, sc, th, force)
	sc.syncFromView(th)
	sc.view = th
	sc.revision = rev
	return th
}

// syncThreadMessages composes the transient transcript view from canonical
// per-message reads and message Sidecars. Unchanged message revisions are
// skipped, reusing the existing *Message pointer, slice backing array, and
// all Sidecar-owned ephemeral state.
func (a *App) syncThreadMessages(threadID string, sc *ThreadSidecar, th *Thread, force bool) {
	if a == nil || sc == nil || th == nil {
		return
	}
	reader := a.workspaceReader()
	store := a.sidecarStore()
	ids := reader.ThreadMessageIDs(threadID)
	prev := th.Messages
	if th.runningMessage != nil && th.runningMessage.ID != "" {
		sc.RunningMessageID = th.runningMessage.ID
	}
	prevByID := make(map[string]*Message, len(prev))
	for _, m := range prev {
		if m != nil && m.ID != "" {
			prevByID[m.ID] = m
		}
	}
	reuseSlice := len(prev) == len(ids)
	if reuseSlice {
		for i, id := range ids {
			if prev[i] == nil || (id != "" && prev[i].ID != id) {
				reuseSlice = false
				break
			}
		}
	}
	var out []*Message
	if reuseSlice {
		out = prev
	} else {
		out = make([]*Message, len(ids))
	}
	for i, id := range ids {
		var prevMsg *Message
		if reuseSlice {
			prevMsg = prev[i]
		} else if id != "" {
			prevMsg = prevByID[id]
		}
		scMsg := store.message(threadID, id)
		if !force && prevMsg != nil && scMsg != nil && scMsg.loaded && scMsg.revision == reader.MessageRevision(threadID, id) {
			scMsg.syncFromView(prevMsg)
			if prevMsg.sidecar != scMsg {
				prevMsg.sidecar = scMsg
			}
			out[i] = prevMsg
			continue
		}
		src, err := reader.ThreadMessageByID(threadID, id)
		if err != nil {
			if reuseSlice {
				// A message vanished mid-sync; rebuild the slice without it.
				out[i] = nil
			}
			continue
		}
		view := prevMsg
		if view == nil {
			view = &Message{ID: id}
		}
		if scMsg != nil {
			scMsg.syncFromView(view)
			view.sidecar = scMsg
		}
		applyEngineMessageView(view, src)
		if scMsg != nil {
			scMsg.revision = reader.MessageRevision(threadID, id)
			scMsg.loaded = true
			scMsg.applyToView(view)
			view.sidecar = scMsg
		}
		out[i] = view
	}
	if !reuseSlice || slices.Contains(out, nil) {
		clean := make([]*Message, 0, len(out))
		for _, m := range out {
			if m != nil {
				clean = append(clean, m)
			}
		}
		out = clean
	}
	if th.Provider == ProviderCodex {
		for _, m := range out {
			migrateCodexDirectives(m)
		}
	}
	th.Messages = out
	applyThreadPendingApprovals(th, reader.PendingApprovals(threadID))
	store.pruneThreadMessageIDs(threadID, ids)

	// The running message pointer is ephemeral Sidecar state keyed by thread ID.
	var running *Message
	for i := len(out) - 1; i >= 0; i-- {
		if m := out[i]; m != nil && m.ThinkingLive {
			running = m
			break
		}
	}
	th.runningMessage = running
	if running != nil {
		sc.RunningMessageID = running.ID
	} else {
		sc.RunningMessageID = ""
	}
}

// installThreadView attaches an ephemeral UI thread view to its Sidecar. The
// view already reflects its canonical record at the current per-thread
// revision; later canonical changes refresh it on invalidation.
func (a *App) installThreadView(th *Thread) *Thread {
	if a == nil || th == nil || th.ID == "" {
		return th
	}
	store := a.sidecarStore()
	sc := store.thread(th.ID)
	sc.view = th
	sc.revision = a.workspaceReader().ThreadRevision(th.ID)
	sc.syncFromView(th)
	for _, m := range th.Messages {
		if m == nil || m.ID == "" {
			continue
		}
		msgSC := store.message(th.ID, m.ID)
		msgSC.syncFromView(m)
		msgSC.applyToView(m)
		msgSC.revision = a.workspaceReader().MessageRevision(th.ID, m.ID)
		msgSC.loaded = true
		m.sidecar = msgSC
	}
	if th.runningMessage != nil && th.runningMessage.ID != "" {
		sc.RunningMessageID = th.runningMessage.ID
	}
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
	if !ws.HasThread(th.ID) {
		attachEngine := !ws.ownsDemoRepo(th.RepoID) && (th.RepoID != "" || a.Runner != nil || a.usingBackgroundClient() || ws.engineAvailable())
		if ws.ownsDemoRepo(th.RepoID) && ws.engineOwnsThreadForWorktree(th.RepoID, th.WorktreePath) {
			attachEngine = true
		}
		if attachEngine {
			a.ensureEngine()
		}
		record := engineThreadRecord(a, th)
		if _, err := ws.RegisterThread(context.Background(), record); err != nil && attachEngine {
			_, _ = ws.adoptRealThread(context.Background(), record)
		}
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
