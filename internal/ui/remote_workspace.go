package coveui

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/remote"

	"github.com/egoist/mygo/ui"
)

// Keep host data entirely out of App.Threads. Those objects are persisted,
// scanned for worktrees, offered to local terminals and served to paired devices.
type remoteWorkspace struct {
	app                              *App
	host                             remote.Host
	ctx                              context.Context
	cancel                           context.CancelFunc
	snapshot                         core.Snapshot
	details                          map[string]*core.Thread
	drafts                           map[string]*ui.Signal[string]
	quoted                           map[string][]string
	attachments                      map[string][]Attachment
	questions                        map[string]*QuestionCardState
	online, busy, started            bool
	problem                          string
	tabs                             []string
	active, second                   string
	split, diff                      bool
	hidden                           *ui.Signal[bool]
	files                            []core.DiffFile
	loadingDiff                      bool
	diffRequest                      int
	layout, content, status, changes *ui.Signal[int]
	query                            *ui.Signal[string]
	mode, filter                     *ui.Signal[int]
	folded                           map[string]bool
	sidebarRev                       *ui.Signal[int]
	repo, provider, model, branch    *ui.Signal[string]
	selectedWorktree                 *ui.Signal[string]
	catalog                          *ui.Signal[int]

	// Device identity, scopes, and multi-client control leases.
	me               remote.PublicDevice
	meLoaded         bool
	controllers      map[string]remote.ThreadController
	conflict         *remote.ControlConflictError
	conflictThreadID string
	conflictRetry    func()

	// Remote PTY terminals (keyed by threadID + ":" + kind).
	terminals   map[string]*remoteTerminalHandle
	terminalRev *ui.Signal[int]

	// Remote worktree list cache per repoID.
	worktrees   map[string][]core.WorktreeEntry
	worktreeRev *ui.Signal[int]

	// Remote workspace file browser & editor state per threadID.
	fileDir     map[string]string
	fileEntries map[string][]core.FileEntry
	openFile    map[string]*core.FileContent
	fileDraft   map[string]*ui.Signal[string]
	fileDirty   map[string]bool
	fileLoading bool
	fileRev     *ui.Signal[int]

	// Remote PR / CI state per threadID.
	prs       map[string]*core.PRDetails
	prLoading map[string]bool
	prLogs    map[string]string
	prRev     *ui.Signal[int]

	// Remote host settings, agents, quota, and device admin state.
	hostSettings  *core.HostSettings
	hostAgents    []core.HostAgentStatus
	hostQuota     []core.HostQuotaEntry
	hostDevices   []remote.PublicDevice
	hostAgentLog  string
	hostAgentBusy bool
	adminRev      *ui.Signal[int]

	// Cached decoded remote message images (bounded FIFO, decoded off the UI thread).
	imageCache   map[string]ui.ImageSource
	imageOrder   []string
	imageLoading map[string]bool
	imageRev     *ui.Signal[int]

	// Review-notes & disclosure signals isolated from streaming r.content deltas
	// so live assistant streaming never rebuilds DiffView or collapses disclosures.
	reviewRev   *ui.Signal[int]
	expanded    map[string]bool
	expandedRev *ui.Signal[int]

	// Slash command popup state per threadID.
	slashSel *ui.Signal[int]

	stream                  context.Context
	refreshing, dirty, full bool
	writeCount              int
	downloadingFiles        map[string]bool
	bots                    *remoteBotsState
	botsHost                *remoteBotHost
	botsUI                  *botsUIState
}

func (a *App) remoteWorkspace() *remoteWorkspace {
	if a.hosts.current == nil {
		return nil
	}
	return a.hosts.current.Peek()
}

func (a *App) remoteSession(hostURL string) *remoteWorkspace {
	if hostURL == "" {
		return nil
	}
	return a.hosts.sessions[hostURL]
}

func (a *App) remoteSessionForTab(tab *ChatTab) *remoteWorkspace {
	if tab == nil || tab.HostURL == "" {
		return nil
	}
	if rw := a.hosts.sessions[tab.HostURL]; rw != nil {
		return rw
	}
	for _, h := range a.hosts.saved {
		if h.URL == tab.HostURL {
			return a.ensureRemoteSession(h)
		}
	}
	return nil
}

func (a *App) focusedRemoteTab() (*remoteWorkspace, *ChatTab) {
	tab := a.activeTab()
	if tab == nil || tab.HostURL == "" {
		return nil, nil
	}
	return a.remoteSessionForTab(tab), tab
}

func (a *App) hasOpenTabsForHost(hostURL string) bool {
	if hostURL == "" {
		return false
	}
	for _, p := range a.Panes {
		for _, tab := range p.Tabs {
			if tab != nil && tab.HostURL == hostURL {
				return true
			}
		}
	}
	return false
}

// ensureRemoteSession starts or returns a live concurrent connection to host h
// without disconnecting other hosts that still have open tabs.
func (a *App) ensureRemoteSession(h remote.Host) *remoteWorkspace {
	r := a.hosts.sessions[h.URL]
	if r == nil || r.host != h {
		if r != nil && r.cancel != nil {
			r.closeAllTerminals()
			r.cancel()
		}
		r = &remoteWorkspace{
			app:              a,
			host:             h,
			hidden:           ui.NewSignal(false),
			filter:           ui.NewSignal(0),
			sidebarRev:       ui.NewSignal(0),
			folded:           map[string]bool{},
			details:          make(map[string]*core.Thread),
			drafts:           make(map[string]*ui.Signal[string]),
			quoted:           make(map[string][]string),
			attachments:      make(map[string][]Attachment),
			questions:        make(map[string]*QuestionCardState),
			downloadingFiles: make(map[string]bool),
			catalog:          ui.NewSignal(0),
			layout:           ui.NewSignal(0),
			content:          ui.NewSignal(0),
			status:           ui.NewSignal(0),
			changes:          ui.NewSignal(0),
			query:            ui.NewSignal(""),
			mode:             ui.NewSignal(0),
			repo:             ui.NewSignal(""),
			provider:         ui.NewSignal(""),
			model:            ui.NewSignal(""),
			branch:           ui.NewSignal(""),
			selectedWorktree: ui.NewSignal(""),
			controllers:      make(map[string]remote.ThreadController),
			terminals:        make(map[string]*remoteTerminalHandle),
			terminalRev:      ui.NewSignal(0),
			worktrees:        make(map[string][]core.WorktreeEntry),
			worktreeRev:      ui.NewSignal(0),
			fileDir:          make(map[string]string),
			fileEntries:      make(map[string][]core.FileEntry),
			openFile:         make(map[string]*core.FileContent),
			fileDraft:        make(map[string]*ui.Signal[string]),
			fileDirty:        make(map[string]bool),
			fileRev:          ui.NewSignal(0),
			prs:              make(map[string]*core.PRDetails),
			prLoading:        make(map[string]bool),
			prLogs:           make(map[string]string),
			prRev:            ui.NewSignal(0),
			adminRev:         ui.NewSignal(0),
			imageCache:       make(map[string]ui.ImageSource),
			imageLoading:     make(map[string]bool),
			imageRev:         ui.NewSignal(0),
			reviewRev:        ui.NewSignal(0),
			expanded:         make(map[string]bool),
			expandedRev:      ui.NewSignal(0),
			slashSel:         ui.NewSignal(0),
		}
		a.hosts.sessions[h.URL] = r
	}
	if r.ctx == nil || r.ctx.Err() != nil {
		r.problem = ""
		r.ctx, r.cancel = context.WithCancel(a.lifecycleContext())
		go r.connect(r.ctx, h)
		go r.connectBots(r.ctx, h)
	}
	return r
}

// pruneIdleRemoteSessions stops background SSE/WS loops for hosts that are
// neither selected in the sidebar nor referenced by any open cross-host tab.
func (a *App) pruneIdleRemoteSessions() {
	cur := a.remoteWorkspace()
	for url, rw := range a.hosts.sessions {
		if rw == nil {
			continue
		}
		if (cur != nil && cur.host.URL == url) || a.hasOpenTabsForHost(url) {
			continue
		}
		if rw.cancel != nil && rw.ctx != nil && rw.ctx.Err() == nil {
			rw.closeAllTerminals()
			rw.cancel()
			rw.online = false
			rw.busy = false
		}
	}
}

func (a *App) switchHost(h remote.Host) {
	a.closeTransientMenus()
	a.CommandPalette.Open = false
	if a.ShowSettings {
		// Closing settings clears unread badges in the workspace it reveals.
		defer a.closeSettings()
	}
	a.hosts.open.Set(false)
	prev := a.remoteWorkspace()
	if a.OnRemoteModeChanged != nil && (prev != nil) != (h.URL != "") {
		a.OnRemoteModeChanged(h.URL != "")
	}
	if h.URL == "" {
		a.hosts.current.Set(nil)
		// Drop untouched empty remote blank tabs when returning to local so idle hosts
		// disconnect cleanly, while preserving real remote thread tabs and drafted tabs.
		for _, p := range a.Panes {
			for i := len(p.Tabs) - 1; i >= 0; i-- {
				tab := p.Tabs[i]
				if tab == nil || tab.HostURL == "" || tab.ThreadID != "" || len(p.Tabs) <= 1 {
					continue
				}
				rw := a.hosts.sessions[tab.HostURL]
				if rw == nil || strings.TrimSpace(rw.draft("").Peek()) == "" {
					p.removeTab(i)
				}
			}
		}
		a.pruneIdleRemoteSessions()
		// Focus the previously active local tab (matching ActiveThreadID) if present,
		// falling back to any local tab while preserving open cross-host remote tabs.
		if p := a.focusedPane(); p != nil {
			if idx := p.threadTabIndex(a.ActiveThreadID); idx >= 0 {
				p.ActiveTab = idx
			} else if cur := p.currentTab(); cur != nil && cur.HostURL != "" {
				for i, tab := range p.Tabs {
					if tab != nil && tab.HostURL == "" {
						p.ActiveTab = i
						break
					}
				}
			}
		}
		a.syncActiveThreadFromFocus()
		a.clearAutoUnreadVisibleThreads()
		a.Sync()
		return
	}

	r := a.ensureRemoteSession(h)
	if a.activePage != "" && a.activePage != "bots" && a.activePage != "agents" && a.activePage != "inbox" {
		a.setActivePage("")
	}
	a.hosts.current.Set(r)
	a.pruneIdleRemoteSessions()

	// Ensure at least one tab for this host is active in the focused pane
	// while keeping local and other hosts' tabs open alongside it.
	if a.activePage == "" {
		p := a.focusedPane()
		if cur := p.currentTab(); cur == nil || cur.HostURL != h.URL {
			found := -1
			for i, tab := range p.Tabs {
				if tab != nil && tab.HostURL == h.URL {
					found = i
					break
				}
			}
			if found >= 0 {
				p.ActiveTab = found
				if p.Tabs[found].ThreadID != "" {
					r.onFocusThread(p.Tabs[found].ThreadID)
				}
			} else {
				targetID := r.active
				if targetID == "" && len(r.snapshot.Threads) > 0 {
					targetID = r.snapshot.Threads[0].ID
				}
				a.openRemoteTabInPane(p, h, targetID)
			}
		}
	}
	bumpSig(r.status)
	a.Sync()
}

func (r *remoteWorkspace) hasScope(scope string) bool {
	if scope == "" || scope == remote.ScopeWorkspace {
		return true
	}
	if !r.meLoaded {
		return true // Optimistic until AuthMe responds; server enforces authoritatively.
	}
	for _, s := range r.me.Scopes {
		if strings.EqualFold(s, scope) {
			return true
		}
	}
	return false
}

func (r *remoteWorkspace) threadTitle(id string) string {
	if id == "" {
		return ""
	}
	if th := r.details[id]; th != nil && th.Title != "" {
		return th.Title
	}
	for _, th := range r.snapshot.Threads {
		if th.ID == id {
			return th.Title
		}
	}
	return ""
}

func (r *remoteWorkspace) threadProvider(id string) Provider {
	if id == "" {
		return ""
	}
	if th := r.details[id]; th != nil && th.Provider != "" {
		return Provider(th.Provider)
	}
	for _, th := range r.snapshot.Threads {
		if th.ID == id {
			return Provider(th.Provider)
		}
	}
	return ""
}

func (r *remoteWorkspace) onFocusThread(id string) {
	if id == "" {
		return
	}
	r.active = id
	r.diffRequest++
	r.loadingDiff = false
	r.files = nil
	if r.app.ShowDiff {
		r.loadDiff()
	}
	r.refresh(false)
	// Clear unread badge on the host when user focuses an unread remote thread.
	for _, th := range r.snapshot.Threads {
		if th.ID == id && th.Unread {
			r.markThreadRead(id)
			break
		}
	}
}

func (r *remoteWorkspace) post(ctx context.Context, fn func()) {
	r.app.postOnUI(func() {
		// A previous connection can finish after switching away and back to the same host.
		if ctx.Err() == nil && r.ctx == ctx {
			fn()
		}
	})
}

func (r *remoteWorkspace) connect(ctx context.Context, h remote.Host) {
	delay := time.Second
	for ctx.Err() == nil {
		snap, err := h.Snapshot(ctx)
		if err == nil {
			delay = time.Second
			// Fetch device identity/scopes & active thread controllers alongside snapshot.
			go r.fetchMeta(ctx, h)
			stream, stop := context.WithCancel(ctx)
			r.post(ctx, func() {
				r.stream = stream
				r.refreshing, r.dirty, r.full = false, false, false
				r.online = true
				r.problem = ""
				r.applySnapshot(snap)
				r.refresh(false)
				if r.app.ShowDiff || r.diff {
					r.loadDiff()
				}
				bumpSig(r.status)
				r.app.markTabs()
				r.app.markSidebar()
			})
			err = h.Watch(stream, snap.EventSeq, func(kind string) {
				r.post(ctx, func() {
					if stream.Err() == nil {
						if kind == "control.changed" {
							go r.fetchControls(ctx, h)
						}
						if kind == "pr.updated" && r.active != "" {
							r.loadPR(r.active, false)
						}
						if kind == "settings.updated" {
							r.loadHostAdmin()
						}
						r.refresh(kind != "message.delta")
					}
				})
			})
			stop()
		}
		if ctx.Err() != nil {
			return
		}
		r.post(ctx, func() {
			r.online = false
			r.problem = r.app.t("hosts.reconnecting")
			if errors.Is(err, remote.ErrUnauthorized) {
				r.fail(err)
			}
			bumpSig(r.status)
			r.app.markSidebar()
		})
		if errors.Is(err, remote.ErrUnauthorized) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(15*time.Second, delay*2)
	}
}

func (r *remoteWorkspace) fetchMeta(ctx context.Context, h remote.Host) {
	if me, err := h.AuthMe(ctx); err == nil {
		r.post(ctx, func() {
			r.me = me.Device
			r.meLoaded = true
			bumpSig(r.status)
			bumpSig(r.adminRev)
		})
	}
	r.fetchControls(ctx, h)
}

func (r *remoteWorkspace) fetchControls(ctx context.Context, h remote.Host) {
	if ctrls, err := h.Controls(ctx); err == nil {
		r.post(ctx, func() {
			r.controllers = ctrls
			bumpSig(r.content)
			bumpSig(r.status)
		})
	}
}

// Coalesce SSE bursts without restarting the timer for every token. Only
// one fetch runs at a time, and a snapshot supersedes detail-only requests.
func (r *remoteWorkspace) refresh(full bool) {
	if !r.online {
		return
	}
	r.full = r.full || full
	if r.refreshing {
		r.dirty = true
		return
	}
	r.refreshing = true
	ctx, stream := r.ctx, r.stream
	time.AfterFunc(120*time.Millisecond, func() {
		if stream.Err() != nil {
			return
		}
		r.post(ctx, func() {
			if stream.Err() == nil {
				r.fetch(stream)
			}
		})
	})
}

func (r *remoteWorkspace) openThreadIDs() []string {
	seen := map[string]bool{}
	var ids []string
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for _, p := range r.app.Panes {
		if tab := p.currentTab(); tab != nil && tab.HostURL == r.host.URL {
			add(tab.ThreadID)
		}
	}
	add(r.active)
	add(r.second)
	return ids
}

func (r *remoteWorkspace) fetch(stream context.Context) {
	ids := r.openThreadIDs()
	h, ctx, full, writes := r.host, r.ctx, r.full, r.writeCount
	r.full, r.dirty = false, false
	go func() {
		var snap core.Snapshot
		var err error
		if full {
			snap, err = h.Snapshot(stream)
		}
		details := make(map[string]*core.Thread)
		for _, id := range ids {
			if id == "" || err != nil {
				continue
			}
			if full && !slices.ContainsFunc(snap.Threads, func(th core.Thread) bool { return th.ID == id }) {
				continue
			}
			th, e := h.Thread(stream, id)
			if e != nil {
				err = e
				break
			}
			details[id] = &th
		}
		r.post(ctx, func() {
			if stream.Err() != nil {
				return
			}
			r.refreshing = false
			// A snapshot taken before a successful creation must not close its new tab.
			if writes == r.writeCount {
				if err != nil {
					r.fail(err)
					bumpSig(r.status)
				} else {
					for id, th := range details {
						r.details[id] = th
					}
					if full {
						r.applySnapshot(snap)
						bumpSig(r.reviewRev)
					} else {
						bumpSig(r.content)
					}
				}
			}
			if r.dirty {
				r.refresh(r.full)
			}
		})
	}()
}

func (r *remoteWorkspace) applySnapshot(s core.Snapshot) {
	catalogChanged := !reflect.DeepEqual(r.snapshot.Repos, s.Repos) || !reflect.DeepEqual(r.snapshot.Agents, s.Agents)
	r.snapshot = s
	firstStart := !r.started
	if catalogChanged {
		bumpSig(r.catalog)
	}
	if !r.started {
		r.started = true
		if len(s.Threads) > 0 {
			r.active = s.Threads[0].ID
			// Populate an empty initial remote tab in the focused pane with the first thread.
			for _, p := range r.app.Panes {
				if tab := p.currentTab(); tab != nil && tab.HostURL == r.host.URL && tab.ThreadID == "" && r.draft("").Peek() == "" {
					tab.ThreadID = r.active
					r.app.markTabs()
					break
				}
			}
		}
		r.tabs = []string{r.active}
		bumpSig(r.layout)
	}
	if (catalogChanged || firstStart) && r.bots != nil {
		r.syncRemoteBotCreateProvider()
		bumpSig(r.bots.rev)
	}
	valid := func(id string) bool {
		return id == "" || slices.ContainsFunc(s.Threads, func(th core.Thread) bool { return th.ID == id })
	}
	// Close any cross-host tab whose thread was deleted on the host.
	for _, p := range r.app.Panes {
		for i := len(p.Tabs) - 1; i >= 0; i-- {
			tab := p.Tabs[i]
			if tab != nil && tab.HostURL == r.host.URL && tab.ThreadID != "" && !valid(tab.ThreadID) {
				tab.ThreadID = ""
				r.app.markTabs()
			}
		}
	}
	r.tabs = slices.DeleteFunc(r.tabs, func(id string) bool { return !valid(id) })
	if !valid(r.active) {
		r.active = ""
	}
	if !valid(r.second) {
		r.second = ""
		r.split = false
	}
	if r.repo.Peek() == "" && len(s.Repos) > 0 {
		r.repo.Set(repoLabel(s.Repos[0]))
		r.loadWorktrees(s.Repos[0].ID)
	}
	if r.provider.Peek() == "" {
		for _, ag := range s.Agents {
			if ag.Enabled && ag.Installed {
				r.provider.Set(ag.ID)
				break
			}
		}
	}
	bumpSig(r.sidebarRev)
	bumpSig(r.content)
	r.app.markTabs()
}

func repoLabel(repo core.Repo) string {
	if repo.Path != "" {
		return repo.Path
	}
	return repo.Name
}

func (r *remoteWorkspace) draft(id string) *ui.Signal[string] {
	if r.drafts[id] == nil {
		r.drafts[id] = ui.NewSignal("")
	}
	return r.drafts[id]
}

func (r *remoteWorkspace) selectTab(id string) {
	if !slices.Contains(r.tabs, id) {
		r.tabs = append(r.tabs, id)
	}
	r.active = id
	r.app.openRemoteTabInPane(r.app.focusedPane(), r.host, id)
	bumpSig(r.layout)
}

func (r *remoteWorkspace) closeTab(id string) {
	r.tabs = slices.DeleteFunc(r.tabs, func(v string) bool { return v == id })
	p := r.app.focusedPane()
	if idx := p.remoteTabIndex(r.host.URL, id); idx >= 0 {
		r.app.closeTab(p, idx)
	}
	bumpSig(r.layout)
}

func (r *remoteWorkspace) toggleSplit() {
	r.app.toggleSplitPane()
	r.app.markPanes()
	r.refresh(false)
}

func (r *remoteWorkspace) toggleDiff() {
	r.app.toggleDiffPanel()
	r.diff = r.app.ShowDiff
	if r.app.ShowDiff {
		r.loadDiff()
	}
	bumpSig(r.layout)
}

func (r *remoteWorkspace) loadDiff() {
	id := r.activeThreadID()
	if id == "" || !r.online {
		return
	}
	r.diffRequest++
	n, ctx, h := r.diffRequest, r.ctx, r.host
	r.loadingDiff = true
	bumpSig(r.changes)
	go func() {
		files, err := h.Diffs(ctx, id)
		r.post(ctx, func() {
			if r.diffRequest != n {
				return
			}
			r.loadingDiff = false
			if err != nil {
				r.fail(err)
				bumpSig(r.status)
			} else {
				r.files = files
			}
			bumpSig(r.changes)
		})
	}()
}

func (r *remoteWorkspace) activeThreadID() string {
	if tab := r.app.activeTab(); tab != nil && tab.HostURL == r.host.URL {
		return tab.ThreadID
	}
	return r.active
}

func (r *remoteWorkspace) fail(err error) {
	if errors.Is(err, remote.ErrUnauthorized) {
		r.closeAllTerminals()
		r.cancel()
		r.busy = false
		r.online = false
		r.problem = r.app.t("hosts.revoked")
		return
	}
	var ce *remote.ControlConflictError
	if errors.As(err, &ce) {
		r.conflict = ce
		r.problem = ce.Error()
		return
	}
	r.problem = err.Error()
}

func (r *remoteWorkspace) writable() bool {
	return r.online && !r.busy && r.ctx != nil && r.ctx.Err() == nil
}

// Never replay a mutation on reconnect. A lost response can mean a successful
// commit or a queued message. Keep the draft until the host acknowledges it.
func (r *remoteWorkspace) write(run func(context.Context) error, success func()) {
	r.writeWithConflictRetry(run, success, nil)
}

func (r *remoteWorkspace) writeWithConflictRetry(run func(context.Context) error, success func(), onForceRetry func()) {
	if !r.writable() {
		return
	}
	ctx := r.ctx
	r.busy = true
	r.problem = ""
	r.conflict = nil
	r.conflictRetry = nil
	bumpSig(r.status)
	go func() {
		err := run(ctx)
		r.post(ctx, func() {
			r.busy = false
			if err != nil {
				r.fail(err)
				var ce *remote.ControlConflictError
				if errors.As(err, &ce) && onForceRetry != nil {
					r.conflictThreadID = ce.Controller.ThreadID
					r.conflictRetry = onForceRetry
				}
			} else {
				r.writeCount++
				if success != nil {
					success()
				}
			}
			bumpSig(r.status)
			r.refresh(true)
		})
	}()
}

func (r *remoteWorkspace) takeThreadControl(threadID string) {
	if !r.writable() || threadID == "" {
		return
	}
	h := r.host
	retry := r.conflictRetry
	r.write(func(ctx context.Context) error {
		ctrl, err := h.TakeThreadControl(ctx, threadID)
		if err != nil {
			return err
		}
		r.post(ctx, func() {
			r.controllers[threadID] = ctrl
			r.conflict = nil
			r.conflictRetry = nil
		})
		return nil
	}, func() {
		if retry != nil {
			retry()
		}
	})
}

func (r *remoteWorkspace) send(id string) {
	r.sendWithForce(id, false)
}

func (r *remoteWorkspace) sendWithForce(id string, force bool) {
	draft := r.draft(id)
	raw := draft.Peek()
	text := strings.TrimSpace(raw)
	atts := r.attachments[id]
	if (text == "" && len(atts) == 0) || !r.writable() {
		return
	}
	h := r.host
	clearDraft := func() {
		if draft.Peek() == raw {
			draft.Set("")
		}
		delete(r.quoted, id)
		delete(r.attachments, id)
		bumpSig(r.content)
	}
	if id != "" {
		th := r.details[id]
		if th == nil {
			return
		}
		in := core.SendMessageInput{
			Text:           text,
			QuotedFiles:    slices.Clone(r.quoted[id]),
			PermissionMode: string(th.PermissionMode),
		}
		if len(atts) > 0 {
			var parts []struct {
				Name string
				Data []byte
			}
			for _, a := range atts {
				if data, err := readAttachmentBytes(a.Path); err == nil {
					parts = append(parts, struct {
						Name string
						Data []byte
					}{Name: a.Name, Data: data})
				}
			}
			r.writeWithConflictRetry(func(ctx context.Context) error {
				return h.SendAttachments(ctx, id, in, parts, force)
			}, clearDraft, func() { r.sendWithForce(id, true) })
			return
		}
		r.writeWithConflictRetry(func(ctx context.Context) error {
			return h.SendSoft(ctx, id, in, force)
		}, clearDraft, func() { r.sendWithForce(id, true) })
		return
	}
	in, ok := r.creation()
	if !ok {
		return
	}
	in.Prompt = text
	var th core.Thread
	r.write(func(ctx context.Context) error {
		var err error
		th, err = h.CreateThread(ctx, in)
		return err
	}, func() {
		clearDraft()
		if th.ID != "" {
			r.details[th.ID] = &th
			r.active = th.ID
			p := r.app.focusedPane()
			if cur := p.currentTab(); cur != nil && cur.HostURL == r.host.URL && cur.ThreadID == "" {
				cur.ThreadID = th.ID
				r.app.markTabs()
				r.onFocusThread(th.ID)
			} else {
				r.app.openRemoteTabInPane(p, r.host, th.ID)
			}
		}
	})
}

func (r *remoteWorkspace) creation() (core.CreateThreadInput, bool) {
	in := core.CreateThreadInput{Provider: r.provider.Peek()}
	switch NewSessionMode(r.mode.Peek()) {
	case NewSessionWorktree:
		in.WorkspaceMode = "worktree"
	case NewSessionExistingWorktree:
		in.WorkspaceMode = "existing"
		in.WorktreePath = strings.TrimSpace(r.selectedWorktree.Peek())
		if in.WorktreePath == "" {
			return in, false
		}
	case NewSessionMainRepo:
		in.WorkspaceMode = "main"
	case NewSessionQuick:
		in.WorkspaceMode = "quick"
	default:
		return in, false
	}
	if !slices.ContainsFunc(r.snapshot.Agents, func(ag core.AgentInfo) bool { return ag.ID == in.Provider && ag.Enabled && ag.Installed }) {
		return in, false
	}
	if model := r.model.Peek(); model != "" {
		in.ModelID = &model
	}
	if in.WorkspaceMode == "quick" {
		return in, true
	}
	for _, repo := range r.snapshot.Repos {
		if repoLabel(repo) == r.repo.Peek() {
			in.RepoName = repo.ID
			if in.RepoName == "" {
				in.RepoName = repo.Name
			}
			if repo.NonGit && (in.WorkspaceMode == "worktree" || in.WorkspaceMode == "existing") {
				return in, false
			}
			if in.WorkspaceMode == "worktree" {
				in.BaseBranch = strings.TrimSpace(r.branch.Peek())
			}
			return in, in.RepoName != ""
		}
	}
	return in, false
}

func (r *remoteWorkspace) markThreadRead(threadID string) {
	if !r.online || threadID == "" {
		return
	}
	h, ctx := r.host, r.ctx
	go func() {
		if err := h.SetUnread(ctx, threadID, false); err == nil {
			r.post(ctx, func() {
				for i := range r.snapshot.Threads {
					if r.snapshot.Threads[i].ID == threadID {
						r.snapshot.Threads[i].Unread = false
					}
				}
				bumpSig(r.sidebarRev)
			})
		}
	}()
}

func (r *remoteWorkspace) renameThread(threadID, title string) {
	if !r.writable() || threadID == "" {
		return
	}
	h := r.host
	r.write(func(ctx context.Context) error {
		updated, err := h.UpdateThread(ctx, threadID, core.UpdateThreadInput{CustomTitle: &title})
		if err != nil {
			return err
		}
		r.post(ctx, func() {
			r.details[threadID] = &updated
			r.app.markTabs()
		})
		return nil
	}, nil)
}

func (r *remoteWorkspace) togglePinThread(threadID string, pinned bool) {
	if !r.writable() || threadID == "" {
		return
	}
	h := r.host
	r.write(func(ctx context.Context) error {
		_, err := h.UpdateThread(ctx, threadID, core.UpdateThreadInput{Pinned: &pinned})
		return err
	}, nil)
}

func (r *remoteWorkspace) updateThreadModel(threadID, modelID, modelLabel, effort string) {
	if !r.writable() || threadID == "" {
		return
	}
	h := r.host
	r.write(func(ctx context.Context) error {
		updated, err := h.UpdateThread(ctx, threadID, core.UpdateThreadInput{
			ModelID:    modelID,
			ModelLabel: modelLabel,
			Effort:     effort,
		})
		if err != nil {
			return err
		}
		r.post(ctx, func() {
			r.details[threadID] = &updated
			bumpSig(r.content)
		})
		return nil
	}, nil)
}

func (r *remoteWorkspace) updateThreadPermissionMode(threadID, mode string) {
	if !r.writable() || threadID == "" {
		return
	}
	h := r.host
	r.write(func(ctx context.Context) error {
		updated, err := h.UpdateThread(ctx, threadID, core.UpdateThreadInput{PermissionMode: &mode})
		if err != nil {
			return err
		}
		r.post(ctx, func() {
			r.details[threadID] = &updated
			bumpSig(r.content)
		})
		return nil
	}, nil)
}

func (r *remoteWorkspace) loadWorktrees(repoID string) {
	if !r.online || repoID == "" {
		return
	}
	h, ctx := r.host, r.ctx
	go func() {
		list, err := h.ListWorktrees(ctx, repoID)
		if err != nil {
			return
		}
		r.post(ctx, func() {
			r.worktrees[repoID] = list
			if r.selectedWorktree.Peek() == "" && len(list) > 0 {
				r.selectedWorktree.Set(list[0].Path)
			}
			bumpSig(r.worktreeRev)
			bumpSig(r.catalog)
		})
	}()
}

func (r *remoteWorkspace) removeRepo(repoID string) {
	if !r.writable() || repoID == "" {
		return
	}
	h := r.host
	r.write(func(ctx context.Context) error {
		return h.RemoveRepo(ctx, repoID)
	}, nil)
}

func (r *remoteWorkspace) deleteThread(threadID string, removeWorktree, discardIgnored bool) {
	if !r.writable() || threadID == "" {
		return
	}
	h := r.host
	r.write(func(ctx context.Context) error {
		return h.DeleteThread(ctx, threadID, removeWorktree, discardIgnored)
	}, func() {
		r.closeThreadTerminals(threadID)
		delete(r.details, threadID)
		for _, p := range r.app.Panes {
			if idx := p.remoteTabIndex(r.host.URL, threadID); idx >= 0 {
				r.app.closeTab(p, idx)
			}
		}
	})
}

func (r *remoteWorkspace) addQuotedRef(threadID, ref string) {
	if ref == "" {
		return
	}
	if !slices.Contains(r.quoted[threadID], ref) {
		r.quoted[threadID] = append(r.quoted[threadID], ref)
		bumpSig(r.content)
	}
}

func (r *remoteWorkspace) removeQuotedRef(threadID, ref string) {
	r.quoted[threadID] = slices.DeleteFunc(r.quoted[threadID], func(v string) bool { return v == ref })
	bumpSig(r.content)
}

func (r *remoteWorkspace) upsertReviewNote(threadID string, note config.SavedReviewNote) {
	if !r.writable() || threadID == "" {
		return
	}
	h := r.host
	r.write(func(ctx context.Context) error {
		notes, err := h.UpsertReviewNote(ctx, threadID, note)
		if err != nil {
			return err
		}
		r.post(ctx, func() {
			if th := r.details[threadID]; th != nil {
				th.ReviewNotes = notes
			}
			bumpSig(r.reviewRev)
		})
		return nil
	}, nil)
}

func (r *remoteWorkspace) deleteReviewNote(threadID, noteID string) {
	if !r.writable() || threadID == "" {
		return
	}
	h := r.host
	r.write(func(ctx context.Context) error {
		notes, err := h.DeleteReviewNote(ctx, threadID, noteID)
		if err != nil {
			return err
		}
		r.post(ctx, func() {
			if th := r.details[threadID]; th != nil {
				th.ReviewNotes = notes
			}
			bumpSig(r.reviewRev)
		})
		return nil
	}, nil)
}

const maxRemoteImageCacheEntries = 64

func (r *remoteWorkspace) fetchMessageImage(threadID, msgID, imgID string) ui.ImageSource {
	key := threadID + "/" + msgID + "/" + imgID
	if src, ok := r.imageCache[key]; ok {
		return src
	}
	if r.imageLoading[key] || !r.online {
		return nil
	}
	r.imageLoading[key] = true
	h, ctx := r.host, r.ctx
	go func() {
		data, _, err := h.FetchImage(ctx, threadID, msgID, imgID, 640)
		var decoded ui.ImageSource
		if err == nil && len(data) > 0 {
			decoded, _ = ui.DecodeImage(data)
		}
		r.post(ctx, func() {
			delete(r.imageLoading, key)
			if decoded != nil {
				if _, exists := r.imageCache[key]; !exists {
					r.imageOrder = append(r.imageOrder, key)
					for len(r.imageOrder) > maxRemoteImageCacheEntries {
						oldest := r.imageOrder[0]
						r.imageOrder = r.imageOrder[1:]
						delete(r.imageCache, oldest)
					}
				}
				r.imageCache[key] = decoded
				bumpSig(r.imageRev)
			}
		})
	}()
	return nil
}
