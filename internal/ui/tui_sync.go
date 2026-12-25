package coveui

import (
	"context"
	"strings"
	"sync"
	"time"

	"cove/internal/agent"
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
// CLI session on a background goroutine and incrementally merges them into
// th.Messages on the UI thread.
func (a *App) syncThreadFromTUIAsync(th *Thread, scrollToBottom bool) {
	if th == nil || th.IsDemo || a.loadSessionTranscript == nil {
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
			if !th.IsDemo {
				a.persistEngineTUIState(th)
				a.savePreferences()
			}
		})
	}()
}

// applySyncedTranscript binds a newly discovered SessionID, merges turns into
// th.Messages, upgrades placeholder branch titles, and clears persisted TUI
// recovery state once the TUI is closed and its session has been captured.
func (a *App) applySyncedTranscript(th *Thread, tr agent.SessionTranscript, scrollToBottom bool) (changed, sessionBound, titleChanged bool) {
	if tr.SessionID != "" && strings.TrimSpace(th.SessionID) == "" {
		a.setThreadSession(th, tr.SessionID)
		sessionBound = true
	}
	tuiClosed := th.AgentTerm == nil && th.cancelTUIStart == nil
	if len(tr.Turns) == 0 {
		if tuiClosed && strings.TrimSpace(th.SessionID) != "" {
			th.tuiUsed = false
			th.tuiStartedAt = time.Time{}
		}
		return false, sessionBound, false
	}
	hadMessages := len(th.Messages) > 0
	if !a.mergeSessionTranscript(th, tr) {
		if tuiClosed && strings.TrimSpace(th.SessionID) != "" {
			th.tuiUsed = false
			th.tuiStartedAt = time.Time{}
		}
		return false, sessionBound, false
	}
	if !hadMessages {
		for _, m := range th.Messages {
			if m.IsUser && strings.TrimSpace(m.Text) != "" {
				curTitle := strings.TrimSpace(th.Title)
				if curTitle == "" || strings.EqualFold(curTitle, th.Branch) || strings.EqualFold(curTitle, th.shortBranch()) {
					th.Title = promptTitle(m.Text)
					titleChanged = true
				}
				break
			}
		}
	}
	if scrollToBottom || !hadMessages {
		for _, p := range a.Panes {
			for _, pt := range p.Tabs {
				if pt.ThreadID == th.ID && pt.ViewMode == 0 {
					pt.ForceScrollBottom = true
				}
			}
		}
	}
	if tuiClosed && strings.TrimSpace(th.SessionID) != "" {
		th.tuiUsed = false
		th.tuiStartedAt = time.Time{}
	}
	return true, sessionBound, titleChanged
}

// syncPendingTUIThreadsOnStartup recovers any threads that were left in TUI
// mode across an abrupt crash or update restart.
func (a *App) syncPendingTUIThreadsOnStartup() {
	if a.loadSessionTranscript == nil {
		return
	}
	for _, th := range a.threads() {
		if th == nil || th.IsDemo || !th.tuiUsed || th.AgentTerm != nil || th.cancelTUIStart != nil {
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
		if th == nil || th.IsDemo {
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
		changed, sessionBound, titleChanged := a.applySyncedTranscript(res.th, res.tr, false)
		if !res.th.IsDemo && (changed || sessionBound || titleChanged) {
			a.persistEngineTUIState(res.th)
		}
	}
}

// mergeSessionTranscript incrementally aligns th.Messages with the CLI's
// transcript snapshot, preserving Cove-native metadata on existing turns,
// updating a trailing TUI-synced assistant turn if it grew, and appending
// any newly completed turns.
func (a *App) mergeSessionTranscript(th *Thread, tr agent.SessionTranscript) bool {
	if th == nil || len(tr.Turns) == 0 {
		return false
	}

	nextIdx, updatedTail := a.alignSessionTranscript(th.Messages, tr.Turns)
	changed := updatedTail
	for _, turn := range tr.Turns[nextIdx:] {
		msg := a.messageFromSessionTurn(turn)
		if msg == nil {
			continue
		}
		th.Messages = append(th.Messages, msg)
		changed = true
	}
	return changed
}

func (a *App) alignSessionTranscript(existing []*Message, incoming []agent.SessionTurn) (int, bool) {
	if len(existing) == 0 {
		return 0, false
	}
	j := 0
	updatedTail := false
	prevMatchedUser := false

	for i := 0; i < len(existing) && j < len(incoming); i++ {
		m := existing[i]
		if m == nil || isSyntheticHookMessage(m) {
			continue
		}
		if m.IsUser {
			prevMatchedUser = false
			// Find the matching user turn in incoming at or after j.
			match := findMatchingTurn(incoming, j, true, m.Text)
			if match >= 0 {
				j = match + 1
				prevMatchedUser = true
				continue
			}
			// Slash commands or attachment-expanded prompts can rewrite the user
			// text on disk while keeping the following assistant reply identical.
			if i+1 < len(existing) && existing[i+1] != nil && !existing[i+1].IsUser {
				if j+1 < len(incoming) && incoming[j].IsUser && !incoming[j+1].IsUser &&
					textsAlign(existing[i+1].Text, incoming[j+1].Text) {
					j++
					prevMatchedUser = true
					continue
				}
			}
			continue
		}

		// Assistant message alignment.
		if !incoming[j].IsUser {
			if i == len(existing)-1 && m.tuiSynced {
				if a.updateSyncedAssistantMessage(m, incoming[j]) {
					updatedTail = true
				}
				j++
				prevMatchedUser = false
				continue
			}
			// Pair the assistant reply that immediately follows an already-matched
			// user turn even if live streaming and on-disk transcripts differ slightly
			// in formatting, preventing duplicate assistant bubbles.
			if prevMatchedUser || textsAlign(m.Text, incoming[j].Text) || (strings.TrimSpace(m.Text) == "" && len(incoming[j].Tools) > 0) {
				j++
				prevMatchedUser = false
				continue
			}
		}
		prevMatchedUser = false
		if match := findMatchingTurn(incoming, j, false, m.Text); match >= 0 {
			if i == len(existing)-1 && m.tuiSynced {
				if a.updateSyncedAssistantMessage(m, incoming[match]) {
					updatedTail = true
				}
			}
			j = match + 1
		}
	}
	return j, updatedTail
}

func isSyntheticHookMessage(m *Message) bool {
	if m == nil || m.IsUser {
		return false
	}
	return len(m.Approvals) > 0 && m.Tools == nil && m.Reasoning == nil && strings.HasPrefix(m.ID, "msg-hook")
}

func findMatchingTurn(turns []agent.SessionTurn, start int, isUser bool, text string) int {
	for k := start; k < len(turns); k++ {
		if turns[k].IsUser != isUser {
			continue
		}
		if textsAlign(text, turns[k].Text) {
			return k
		}
	}
	return -1
}

func textsAlign(existingText, incomingText string) bool {
	a := normalizeSyncText(existingText)
	b := normalizeSyncText(incomingText)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	// Tolerate prompt decorations (attached file headers, quoted refs, handoff
	// notes) or trailing formatting differences when the shared core is distinct.
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	if len(short) >= 8 && strings.Contains(long, short) {
		return true
	}
	return false
}

func normalizeSyncText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Join(strings.Fields(s), " ")
}

func (a *App) messageFromSessionTurn(turn agent.SessionTurn) *Message {
	if turn.IsUser {
		text := strings.TrimSpace(turn.Text)
		if text == "" {
			return nil
		}
		return &Message{
			ID:        a.nextID("msg-tui-u"),
			IsUser:    true,
			Text:      text,
			tuiSynced: true,
		}
	}
	text := strings.TrimSpace(turn.Text)
	if text == "" && len(turn.Thinking) == 0 && len(turn.Tools) == 0 {
		return nil
	}
	msg := &Message{
		ID:               a.nextID("msg-tui-a"),
		IsUser:           false,
		Text:             text,
		Usage:            (*MessageUsage)(turn.Usage),
		activityComplete: true,
		tuiSynced:        true,
	}
	a.populateSyncedAssistantWork(msg, turn)
	return msg
}

func (a *App) updateSyncedAssistantMessage(msg *Message, turn agent.SessionTurn) bool {
	newText := strings.TrimSpace(turn.Text)
	var oldTools []*ToolCallItem
	if msg.Tools != nil {
		for _, it := range msg.Tools.Items {
			if it.Kind != "reasoning" {
				oldTools = append(oldTools, it)
			}
		}
	}
	var oldThinking []string
	if msg.Reasoning != nil {
		oldThinking = msg.Reasoning.Steps
	}
	toolsChanged := !syncedToolsEqual(oldTools, turn.Tools)
	thinkingChanged := !syncedThinkingEqual(oldThinking, turn.Thinking)
	if newText == msg.Text && !toolsChanged && !thinkingChanged {
		return false
	}
	// Only enrich when the transcript has genuinely grown or changed text/tools.
	if len(newText) < len(msg.Text) && len(turn.Tools) <= len(oldTools) && len(turn.Thinking) <= len(oldThinking) && !toolsChanged && !thinkingChanged {
		return false
	}
	msg.Text = newText
	msg.mdDisplayIn = ""
	a.populateSyncedAssistantWork(msg, turn)
	return true
}

func syncedToolsEqual(existing []*ToolCallItem, incoming []agent.SessionToolCall) bool {
	if len(existing) != len(incoming) {
		return false
	}
	for i, tc := range incoming {
		it := existing[i]
		if it.Label != tc.Label || it.Target != tc.Target || it.Summary != tc.Summary ||
			it.Detail != tc.Detail || it.Failed != tc.Failed {
			return false
		}
	}
	return true
}

func syncedThinkingEqual(existing []string, incoming []string) bool {
	var clean []string
	for _, s := range incoming {
		if s = strings.TrimSpace(s); s != "" {
			clean = append(clean, s)
		}
	}
	if len(existing) != len(clean) {
		return false
	}
	for i := range clean {
		if existing[i] != clean[i] {
			return false
		}
	}
	return true
}

func (a *App) populateSyncedAssistantWork(msg *Message, turn agent.SessionTurn) {
	if len(turn.Thinking) == 0 && len(turn.Tools) == 0 {
		msg.Reasoning = nil
		msg.Tools = nil
		return
	}
	groupID := a.nextID("tg")
	groupOpen := false
	prevToolOpen := map[string]bool{}
	if msg.Tools != nil {
		if msg.Tools.ID != "" {
			groupID = msg.Tools.ID
		}
		groupOpen = msg.Tools.Open
		for _, it := range msg.Tools.Items {
			if it != nil && it.ID != "" && it.Open {
				prevToolOpen[it.ID] = true
			}
		}
	}
	group := &ToolCallGroup{ID: groupID, Open: groupOpen}
	if len(turn.Thinking) > 0 {
		steps := make([]string, 0, len(turn.Thinking))
		for _, step := range turn.Thinking {
			step = strings.TrimSpace(step)
			if step == "" {
				continue
			}
			steps = append(steps, step)
			group.Items = append(group.Items, &ToolCallItem{
				ID:     a.nextID("rs-item"),
				Kind:   "reasoning",
				Detail: step,
			})
		}
		if len(steps) > 0 {
			rsID := a.nextID("rs")
			rsOpen := false
			if msg.Reasoning != nil {
				if msg.Reasoning.ID != "" {
					rsID = msg.Reasoning.ID
				}
				rsOpen = msg.Reasoning.Open
			}
			msg.Reasoning = &ReasoningBlock{ID: rsID, Steps: steps, Open: rsOpen}
		}
	} else {
		msg.Reasoning = nil
	}
	for _, tc := range turn.Tools {
		id := tc.ID
		if id == "" {
			id = a.nextID("tc")
		}
		kind := tc.Kind
		if kind == "" {
			kind = agent.KindForAction(tc.Action, "file")
		}
		group.Items = append(group.Items, &ToolCallItem{
			ID:      id,
			Kind:    kind,
			Action:  tc.Action,
			Target:  tc.Target,
			Summary: tc.Summary,
			Label:   tc.Label,
			Detail:  tc.Detail,
			Failed:  tc.Failed,
			Open:    prevToolOpen[id],
		})
	}
	if len(group.Items) > 0 {
		updateToolGroupLabel(group)
		msg.Tools = group
	} else {
		msg.Tools = nil
	}
}
