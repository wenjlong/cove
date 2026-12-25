package coveui

import (
	"context"
	"strings"
	"sync"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
)

func (th *Thread) cancelPendingTUISync() {
	if th == nil {
		return
	}
	th.tuiSyncSeq++
	if th.cancelTUISync != nil {
		th.cancelTUISync()
		th.cancelTUISync = nil
	}
	th.syncEphemeralSidecar()
}

func (a *App) closeThreadAgentWorker(threadID string) {
	if threadID == "" || a.Runner == nil {
		return
	}
	type threadCloser interface {
		CloseThread(string)
	}
	if closer, ok := a.Runner.(threadCloser); ok {
		// Run off the UI thread because closing a warm ACP worker may wait up
		// to 1.5s for stdout EOF before killing the subprocess.
		go closer.CloseThread(threadID)
	}
}

// syncThreadFromTUIAsync loads any turns created inside the interactive TUI
// CLI session on a background goroutine and commits them through the typed
// Engine TUI sync operation on the UI thread.
func (a *App) syncThreadFromTUIAsync(th *Thread, scrollToBottom bool) {
	if th == nil || !a.engineBackedThread(th) || a.loadSessionTranscript == nil {
		return
	}
	if busy, _ := threadActiveRun(th); busy {
		return
	}
	if !th.tuiUsed && th.AgentTerm == nil && th.AgentTermCmd == "" {
		return
	}
	if strings.TrimSpace(th.SessionID) == "" && th.tuiStartedAt.IsZero() {
		return
	}

	th.cancelPendingTUISync()
	ctx, cancel := context.WithCancel(a.lifecycleContext())
	th.cancelTUISync = cancel
	th.syncEphemeralSidecar()
	seq := th.tuiSyncSeq

	provider := agent.Provider(th.Provider)
	req := agent.SessionHistoryRequest{
		Provider:     provider,
		WorktreePath: a.effectiveWorkDir(th),
		SessionID:    th.SessionID,
		CLI:          a.CLIStatus[provider],
	}
	if req.SessionID == "" {
		req.DiscoveredAfter = th.tuiStartedAt
	}
	loader := a.loadSessionTranscript

	a.tuiSyncWG.Add(1)
	go func() {
		defer a.tuiSyncWG.Done()
		tr, err := loader(ctx, req)
		canceled := ctx.Err() != nil
		cancel()
		if canceled {
			return
		}
		a.postOnUI(func() {
			if th.tuiSyncSeq != seq || a.threadByID(th.ID) != th {
				return
			}
			th.cancelTUISync = nil
			th.syncEphemeralSidecar()
			if busy, _ := threadActiveRun(th); busy {
				return
			}
			if err != nil {
				return
			}
			changed, sessionBound, titleChanged := a.applySyncedTranscript(th, tr, scrollToBottom)
			if !changed {
				if sessionBound {
					bumpSig(th.sessionRev)
					a.markTabs()
				}
				if sessionBound || titleChanged {
					a.savePreferences()
				}
				return
			}
			if sessionBound {
				bumpSig(th.sessionRev)
			}
			if sessionBound || titleChanged {
				a.markTabs()
			}
			a.syncThreadTurn(th)
			bumpSig(a.sig.chatRev)
			if a.engineBackedThread(th) {
				a.savePreferences()
			}
		})
	}()
}

// applySyncedTranscript commits a captured CLI transcript through the typed
// Engine TUI sync operation. The Engine owns session binding, transcript
// alignment, title upgrade, and recovery metadata; the UI only updates
// ephemeral scroll/recovery state and renders the committed canonical value.
func (a *App) applySyncedTranscript(th *Thread, tr agent.SessionTranscript, scrollToBottom bool) (changed, sessionBound, titleChanged bool) {
	if th == nil {
		return false, false, false
	}
	tuiClosed := th.AgentTerm == nil && th.cancelTUIStart == nil
	clearRecovery := tuiClosed && (strings.TrimSpace(th.SessionID) != "" || strings.TrimSpace(tr.SessionID) != "")
	tui := ""
	if !clearRecovery && !th.tuiStartedAt.IsZero() && (th.tuiUsed || th.AgentTerm != nil || th.cancelTUIStart != nil) {
		tui = th.tuiStartedAt.UTC().Format(time.RFC3339Nano)
	}
	hadMessages := len(th.Messages) > 0
	var result core.TUISyncResult
	var err error
	a.muteEngineEcho(func() {
		result, err = a.workspaceMutator().SyncTUISession(context.Background(), th.ID, core.TUISyncInput{
			SessionID:       tr.SessionID,
			Turns:           tr.Turns,
			TUIStartedAt:    tui,
			CacheGeneration: th.cacheGeneration,
		})
	})
	if err != nil {
		a.reportMutationFailure(th, err)
		return false, false, false
	}
	changed = result.TranscriptChanged
	sessionBound = result.SessionBound
	titleChanged = result.TitleChanged
	if changed || sessionBound || titleChanged {
		a.reloadThreadFromEngine(th.ID)
	}
	if sessionBound {
		th.goalUnsupported, th.resumeOnQuota = false, false
		th.goalFallback = ""
		th.SessionMode = ""
	}
	if clearRecovery && strings.TrimSpace(th.SessionID) != "" {
		th.tuiUsed = false
		th.tuiStartedAt = time.Time{}
		th.syncEphemeralSidecar()
	}
	if changed && (scrollToBottom || !hadMessages) {
		for _, p := range a.Panes {
			for _, pt := range p.Tabs {
				if pt.ThreadID == th.ID && pt.ViewMode == 0 {
					pt.ForceScrollBottom = true
				}
			}
		}
	}
	return changed, sessionBound, titleChanged
}

// syncPendingTUIThreadsOnStartup recovers any threads that were left in TUI
// mode across an abrupt crash or update restart.
func (a *App) syncPendingTUIThreadsOnStartup() {
	if a.loadSessionTranscript == nil {
		return
	}
	for _, th := range a.threads() {
		if th == nil || !a.engineBackedThread(th) || !th.tuiUsed || th.AgentTerm != nil || th.cancelTUIStart != nil {
			continue
		}
		a.syncThreadFromTUIAsync(th, false)
	}
}

const (
	tuiCloseFlushTimeout = 400 * time.Millisecond
	tuiCloseSyncTimeout  = 2 * time.Second
)

// syncTUIThreadsBeforeClose synchronously captures SessionIDs and merges turns
// for threads with active or unsynced TUI sessions before App.Close persists
// preferences (e.g. during in-app update & restart or normal quit).
func (a *App) syncTUIThreadsBeforeClose(threads []*Thread, releases []<-chan struct{}) {
	if len(threads) == 0 || a.loadSessionTranscript == nil {
		return
	}
	if len(releases) > 0 {
		flushTimer := time.NewTimer(tuiCloseFlushTimeout)
		for _, done := range releases {
			select {
			case <-done:
			case <-flushTimer.C:
				goto syncNow
			}
		}
		flushTimer.Stop()
	}

syncNow:
	ctx, cancel := context.WithTimeout(context.Background(), tuiCloseSyncTimeout)
	defer cancel()

	type syncResult struct {
		th  *Thread
		tr  agent.SessionTranscript
		err error
	}
	loader := a.loadSessionTranscript
	results := make([]syncResult, len(threads))
	var wg sync.WaitGroup
	for i, th := range threads {
		if th == nil || !a.engineBackedThread(th) {
			continue
		}
		if strings.TrimSpace(th.SessionID) == "" && th.tuiStartedAt.IsZero() {
			continue
		}
		provider := agent.Provider(th.Provider)
		req := agent.SessionHistoryRequest{
			Provider:     provider,
			WorktreePath: a.effectiveWorkDir(th),
			SessionID:    th.SessionID,
			CLI:          a.CLIStatus[provider],
		}
		if req.SessionID == "" {
			req.DiscoveredAfter = th.tuiStartedAt
		}
		wg.Add(1)
		go func(idx int, thread *Thread, r agent.SessionHistoryRequest) {
			defer wg.Done()
			tr, err := loader(ctx, r)
			results[idx] = syncResult{th: thread, tr: tr, err: err}
		}(i, th, req)
	}
	wg.Wait()

	for _, res := range results {
		if res.th == nil || res.err != nil {
			continue
		}
		a.applySyncedTranscript(res.th, res.tr, false)
	}
}
