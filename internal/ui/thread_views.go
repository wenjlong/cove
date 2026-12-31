package coveui

import (
	"context"
	"slices"
	"sync"

	"cove/internal/agent"
)

// threadViewCache stores composed transient thread views keyed by canonical
// thread ID and the revision they were composed from. It is derived UI state
// owned by the App/wiring (never a Sidecar): Sidecars carry only ephemeral
// interaction state, while this cache enables unchanged-revision reuse.
type threadViewCacheEntry struct {
	view     *Thread
	revision uint64
}

type threadViewCache struct {
	mu      sync.RWMutex
	entries map[string]threadViewCacheEntry
}

func (c *threadViewCache) get(id string) *Thread {
	if c == nil || id == "" {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.entries[id].view
}

func (c *threadViewCache) getEntry(id string) (*Thread, uint64) {
	if c == nil || id == "" {
		return nil, 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry := c.entries[id]
	return entry.view, entry.revision
}

func (c *threadViewCache) put(id string, view *Thread, revision uint64) {
	if c == nil || id == "" || view == nil {
		return
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]threadViewCacheEntry)
	}
	c.entries[id] = threadViewCacheEntry{view: view, revision: revision}
	c.mu.Unlock()
}

func (c *threadViewCache) revision(id string) uint64 {
	if c == nil || id == "" {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.entries[id].revision
}

func (c *threadViewCache) all() []*Thread {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]*Thread, 0, len(c.entries))
	for _, entry := range c.entries {
		if entry.view != nil {
			out = append(out, entry.view)
		}
	}
	return out
}

func (c *threadViewCache) prune(alive map[string]bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	for id := range c.entries {
		if !alive[id] {
			delete(c.entries, id)
		}
	}
	c.mu.Unlock()
}

func (c *threadViewCache) reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}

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
// so it only reads an already-composed view from the derived view cache
// instead of composing or mutating Sidecar state off the UI thread.
func (a *App) engineCallbackThread(id string) *Thread {
	if a == nil || id == "" {
		return nil
	}
	if a.deferSignalSync.Load() {
		return a.threadViews.get(id)
	}
	return a.threadByID(id)
}

// threadViewRevision returns the canonical revision the derived transient
// view cache last composed for threadID.
func (a *App) threadViewRevision(id string) uint64 {
	if a == nil {
		return 0
	}
	return a.threadViews.revision(id)
}

// threadByID returns the transient view for one canonical thread ID, lazily
// creating its Sidecar and derived view on first access. Revision-driven
// refreshes happen at invalidation/render points (or explicit event rendering),
// never mid-handler before pending UI mutations have been committed through
// the workspace seam.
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
	if view := a.threadViews.get(id); view != nil {
		sc.syncFromView(view)
		return view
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
	sc := a.sidecarStore().thread(id)
	if sc == nil {
		return nil
	}
	rev := reader.ThreadRevision(id)
	cached, cachedRev := a.threadViews.getEntry(id)
	if !force && cached != nil && cachedRev == rev {
		return cached
	}
	if cached != nil {
		// Capture direct ephemeral view changes before canonical fields refresh.
		sc.syncFromView(cached)
	}
	header, err := reader.ThreadHeaderByID(id)
	if err != nil {
		return nil
	}
	th := applyEngineThreadHeader(cached, header)
	a.refreshThreadGoalSupport(th)
	sc.syncFromView(th)
	a.syncThreadMessages(id, sc, th, force)
	sc.syncFromView(th)
	a.threadViews.put(id, th, rev)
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
	rev := a.workspaceReader().ThreadRevision(th.ID)
	a.threadViews.put(th.ID, th, rev)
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

// publishNewThread registers a newly created thread through the typed semantic
// workspace creation operation and attaches its transient UI view to the
// thread Sidecar. Routing between Engine and UI-local Demo Fixture storage is
// owned by the composite adapter, never this handler.
func (a *App) publishNewThread(th *Thread, in threadCreationInput) *Thread {
	if a == nil || th == nil || th.ID == "" {
		return th
	}
	ws := a.workspaceAdapter()
	if !ws.HasThread(th.ID) {
		if in.ID == "" {
			in.ID = th.ID
		}
		if in.RepoName == "" && in.RepoID != "" {
			if r := a.repoByID(in.RepoID); r != nil {
				in.RepoName = r.Name
			}
		}
		if in.Provider != "" && len(in.Permissions) == 0 {
			if catalog := a.modeCatalog(Provider(in.Provider), a.creationWorkDir(in)); catalog != nil && len(catalog.modes) > 0 {
				in.Permissions = convertPermissions(agent.WorkspacePermissions(agent.Provider(in.Provider), catalog.modes), a.t)
			}
		}
		in.PreferEngine = a.Runner != nil || a.usingBackgroundClient()
		_, _ = ws.CreateThread(context.Background(), in)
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
	for _, id := range ids {
		if id == "" || !ws.HasThread(id) {
			continue
		}
		_ = ws.DeleteThread(ctx, id, false, false)
	}
	a.reconcileWorkspaceInvalidation(true)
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
