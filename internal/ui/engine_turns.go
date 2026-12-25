package coveui

import (
	"context"
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/i18n"
)

// usingBackgroundClient reports whether new turns use the detached
// desktop-run service through the Engine journal adapter.
func (a *App) usingBackgroundClient() bool {
	if a == nil || !a.BackgroundRuns || a.PrefsPath == "" {
		return false
	}
	j := a.backgroundRunJournal()
	return j != nil && j.hasClient()
}

// engineTurnEligible reports whether a desktop turn for t must execute on
// *core.Engine. Demo fixtures stay local.
func (a *App) engineTurnEligible(t *Thread) bool {
	return a != nil && t != nil && a.engineBackedThread(t) && (a.Runner != nil || a.usingBackgroundClient())
}

// engineThread returns the App's Engine when it already owns thread t.
func (a *App) engineThread(t *Thread) *core.Engine {
	if a == nil || t == nil || !a.engineOwnsThreadID(t.ID) {
		return nil
	}
	eng := a.engineSnapshot()
	if eng == nil {
		return nil
	}
	if _, err := a.workspaceReader().ThreadByID(t.ID); err != nil {
		return nil
	}
	return eng
}

func coreHandoffFromUI(t *Thread, h *handoffInput) *core.Handoff {
	if h == nil {
		return nil
	}
	out := &core.Handoff{
		Context:  h.context,
		Snapshot: h.snapshot,
		AutoNote: h.autoNote,
	}
	if len(t.Messages) == 0 || (h.sourceID == t.ID && h.messages == len(t.Messages)) {
		out.From = string(h.from)
		out.To = string(h.target)
	}
	return out
}

func coreSendInputFromUI(t *Thread, msg QueuedMessage) core.SendMessageInput {
	input := core.SendMessageInput{
		Text:             strings.TrimSpace(msg.Text),
		QuotedFiles:      slices.Clone(msg.QuotedRefs),
		LocalAttachments: savedAttachmentsFromView(msg.Attachments),
	}
	if msg.PermissionMode != "" {
		input.PermissionMode = string(msg.PermissionMode)
	}
	input.Handoff = coreHandoffFromUI(t, msg.handoff)
	return input
}

// dispatchEngineQueuedMessage sends one desktop prompt through Engine. It
// returns handled=false when the caller should use the legacy local path.
func (a *App) dispatchEngineQueuedMessage(tab *ChatTab, t *Thread, msg QueuedMessage) (handled, queued bool) {
	if t == nil {
		return false, false
	}
	text := strings.TrimSpace(msg.Text)
	atts := cloneAttachments(msg.Attachments)
	if text == "" && len(atts) == 0 {
		return true, false
	}
	if a.isRemovingWorktree(t) {
		a.toast(a.t("confirm.worktreeBusy"))
		return true, false
	}
	if !a.engineTurnEligible(t) {
		return false, false
	}
	// Upgrade a standalone worktree's placeholder branch title before the
	// Engine persists and exposes the thread.
	if len(t.Messages) == 0 {
		curTitle := strings.TrimSpace(t.Title)
		if curTitle == "" || strings.EqualFold(curTitle, t.Branch) || strings.EqualFold(curTitle, t.shortBranch()) {
			titleSrc := text
			if titleSrc == "" && len(atts) > 0 {
				titleSrc = atts[0].Name
			}
			if !a.setThreadGeneratedTitleUI(t, promptTitle(titleSrc)) {
				return true, false
			}
		}
	}
	if msg.PermissionMode != "" {
		if !a.setThreadPermissionUI(t, string(msg.PermissionMode)) {
			return true, false
		}
	}
	eng := a.prepareEngineThreadForTurn(t)
	if eng == nil {
		return false, false
	}
	ws := a.workspaceMutator()
	msg.Attachments = atts
	input := coreSendInputFromUI(t, msg)
	busy, _ := threadActiveRun(t)
	if busy || ws.HasActiveRun(t.ID) {
		userMsg, err := ws.AddQueuedMessage(context.Background(), t.ID, input)
		if err != nil {
			a.reportQueueMutationFailure(t, err)
			return true, false
		}
		a.renderThreadFromEngine(t.ID)
		a.mergeEngineSentSidecars(t, userMsg.ID, msg, input)
		a.scrollThreadIntoTab(tab, t)
		a.markChat()
		a.markSidebar()
		return true, true
	}
	userMsg, err := ws.SendMessage(context.Background(), t.ID, input)
	if err != nil {
		a.reportMutationFailure(t, err)
		return true, false
	}
	_ = eng
	a.reloadThreadFromEngine(t.ID)
	a.mergeEngineSentSidecars(t, userMsg.ID, msg, input)
	a.scrollThreadIntoTab(tab, t)
	if userMsg.ID != "" {
		for _, q := range t.Queue {
			if q.ID == userMsg.ID {
				queued = true
				break
			}
		}
	}
	a.markChat()
	a.markSidebar()
	return true, queued
}

// mergeEngineSentSidecars restores UI-only fields the Engine projection
// cannot represent (attachment chips, quoted refs, hidden handoff context).
func (a *App) mergeEngineSentSidecars(t *Thread, messageID string, msg QueuedMessage, input core.SendMessageInput) {
	if t == nil || messageID == "" {
		return
	}
	atts := cloneAttachments(msg.Attachments)
	if uiMsg := threadMessageByID(t, messageID); uiMsg != nil {
		if len(atts) > 0 {
			uiMsg.Attachments = atts
		}
		if msg.handoff != nil {
			uiMsg.handoff = msg.handoff
			uiMsg.autoHandoff = msg.handoff.autoNote
			// Retry reuses the hidden handoff context stored on the failed reply.
			if idx := slices.Index(t.Messages, uiMsg); idx >= 0 && idx+1 < len(t.Messages) {
				if reply := t.Messages[idx+1]; reply != nil && !reply.IsUser {
					reply.handoff = msg.handoff
					reply.autoHandoff = msg.handoff.autoNote
				}
			}
		}
	}
	for i := range t.Queue {
		q := &t.Queue[i]
		if q.ID != messageID {
			continue
		}
		if q.Text == "" {
			q.Text = input.Text
		}
		q.QuotedRefs = slices.Clone(msg.QuotedRefs)
		if len(atts) > 0 {
			q.Attachments = atts
		}
		q.handoff = msg.handoff
		q.asyncAnswer = msg.asyncAnswer
		if msg.PermissionMode != "" {
			q.PermissionMode = msg.PermissionMode
		}
		break
	}
}

// startEngineNewThreadTurn registers a newly created desktop thread with the
// Engine and starts its initial turn through SendMessage.
func (a *App) startEngineNewThreadTurn(tab *ChatTab, th *Thread, msg QueuedMessage) bool {
	if th == nil || !a.engineTurnEligible(th) {
		return false
	}
	th.Status = StatusReady
	eng := a.prepareEngineThreadForTurn(th)
	if eng == nil {
		return false
	}
	ws := a.workspaceMutator()
	ws.AnnounceThreadCreated(th.ID)
	input := coreSendInputFromUI(th, msg)
	userMsg, err := ws.SendMessage(context.Background(), th.ID, input)
	if err != nil {
		a.reportMutationFailure(th, err)
		return true
	}
	a.renderThreadFromEngine(th.ID)
	a.mergeEngineSentSidecars(th, userMsg.ID, msg, input)
	if tab != nil {
		tab.ForceScrollBottom = true
	} else {
		for _, p := range a.Panes {
			for _, pt := range p.Tabs {
				if pt.ThreadID == th.ID {
					pt.ForceScrollBottom = true
				}
			}
		}
	}
	if a.engineBackedThread(th) {
		a.savePreferences()
	}
	a.markChat()
	a.markSidebar()
	return true
}

// engineContinueTaskPrompt keeps a task-monitoring follow-up live through
// Engine's native steer path, leaving it queued if the runner cannot steer.
func (a *App) engineContinueTaskPrompt(t *Thread, msg QueuedMessage) bool {
	if t == nil || !a.engineTurnEligible(t) {
		return false
	}
	eng := a.engineThread(t)
	ws := a.workspaceMutator()
	if eng == nil || !ws.HasActiveRun(t.ID) {
		return false
	}
	if msg.ID != "" {
		if header, err := a.workspaceReader().ThreadHeaderByID(t.ID); err == nil &&
			slices.ContainsFunc(header.QueuedMessages, func(m core.Message) bool { return m.ID == msg.ID }) {
			if ok, err := ws.SteerQueuedMessage(context.Background(), t.ID, msg.ID); err == nil && ok {
				a.renderThreadFromEngine(t.ID)
				a.markChat()
				a.markSidebar()
			}
			return true
		}
	}
	input := coreSendInputFromUI(t, msg)
	userMsg, err := ws.AddQueuedMessage(context.Background(), t.ID, input)
	if err != nil {
		a.reportQueueMutationFailure(t, err)
		return true
	}
	_, _ = ws.SteerQueuedMessage(context.Background(), t.ID, userMsg.ID)
	a.renderThreadFromEngine(t.ID)
	a.mergeEngineSentSidecars(t, userMsg.ID, msg, input)
	a.markChat()
	a.markSidebar()
	return true
}

// engineContinueQueuedTasks drains one Engine-owned queued prompt into an
// active task-monitoring turn using native steering.
func (a *App) engineContinueQueuedTasks(th *Thread) {
	if th == nil || !th.monitoringTasks() || len(th.Queue) == 0 {
		return
	}
	if msg := th.runningMessage; msg != nil && msg.outcome != "" {
		return
	}
	first := th.Queue[0]
	if first.ID == "" || agent.IsGoalCommand(agent.Provider(th.Provider), first.Text) {
		return
	}
	if first.PermissionMode != "" && first.PermissionMode != th.Mode {
		return
	}
	eng := a.engineThread(th)
	ws := a.workspaceMutator()
	if eng == nil || !ws.HasActiveRun(th.ID) {
		return
	}
	if ok, err := ws.SteerQueuedMessage(context.Background(), th.ID, first.ID); err != nil || !ok {
		return
	}
	a.renderThreadFromEngine(th.ID)
	a.markChat()
	a.markSidebar()
}

// engineSteerPrompt interrupts the active Engine turn (or falls back to a new
// turn inside Engine) and starts prompt immediately.
func (a *App) engineSteerPrompt(t *Thread, prompt QueuedMessage) bool {
	if !a.engineTurnEligible(t) {
		return false
	}
	eng := a.prepareEngineThreadForTurn(t)
	if eng == nil {
		return false
	}
	ws := a.workspaceMutator()
	input := coreSendInputFromUI(t, prompt)
	userMsg, err := ws.AddQueuedMessage(context.Background(), t.ID, input)
	if err != nil {
		a.reportQueueMutationFailure(t, err)
		return false
	}
	_, err = ws.SendQueuedMessage(context.Background(), t.ID, userMsg.ID)
	if err != nil {
		// The turn may have finished between queueing and steering; if the
		// message was already promoted by normal draining it is still handled.
		_ = err
	}
	a.renderThreadFromEngine(t.ID)
	a.mergeEngineSentSidecars(t, userMsg.ID, prompt, input)
	a.markChat()
	a.markSidebar()
	return true
}

func (a *App) scrollThreadIntoTab(tab *ChatTab, t *Thread) {
	if tab != nil {
		tab.ForceScrollBottom = true
		return
	}
	if a == nil || t == nil {
		return
	}
	for _, p := range a.Panes {
		for _, pt := range p.Tabs {
			if pt.ThreadID == t.ID {
				pt.ForceScrollBottom = true
			}
		}
	}
}

func (a *App) ensureQueueWorkspaceThread(t *Thread) error {
	if a == nil || t == nil || t.ID == "" {
		return errWorkspaceUnavailable
	}
	ws := a.workspaceAdapter()
	if ws.ownsDemoThread(t.ID) || ws.engineOwnsThread(t.ID) {
		return nil
	}
	_, err := a.ensureEngineThread(t)
	return err
}

// syncQueuedMessagesFromWorkspace refreshes only the transient queue
// projection from the committed canonical thread value.
func (a *App) syncQueuedMessagesFromWorkspace(t *Thread) bool {
	if a == nil || t == nil || t.ID == "" {
		return false
	}
	header, err := a.workspaceReader().ThreadHeaderByID(t.ID)
	if err != nil {
		return false
	}
	applyEngineQueuedMessages(t, header.QueuedMessages)
	return true
}

func (a *App) finishQueueMutation(t *Thread, fullRender bool) {
	if a == nil || t == nil {
		return
	}
	if fullRender {
		a.renderThreadFromEngine(t.ID)
	} else {
		a.syncQueuedMessagesFromWorkspace(t)
	}
	a.markChat()
	a.markSidebar()
}

// reportQueueMutationFailure refreshes the canonical queue into the visible
// view and shows feedback without leaving speculative state behind.
func (a *App) reportQueueMutationFailure(t *Thread, err error) {
	if a == nil {
		return
	}
	if t != nil {
		a.syncQueuedMessagesFromWorkspace(t)
	}
	if err != nil {
		a.toast(i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": err.Error()}))
	}
	a.markChat()
	a.markSidebar()
}

// addQueuedMessage appends one draft to the workspace-owned queue through the
// typed semantic mutation seam and updates the visible queue from canonical.
func (a *App) addQueuedMessage(t *Thread, msg QueuedMessage) (core.Message, bool) {
	if a == nil || t == nil {
		return core.Message{}, false
	}
	if err := a.ensureQueueWorkspaceThread(t); err != nil {
		a.reportQueueMutationFailure(t, err)
		return core.Message{}, false
	}
	input := coreSendInputFromUI(t, msg)
	added, err := a.workspaceMutator().AddQueuedMessage(context.Background(), t.ID, input)
	if err != nil {
		a.reportQueueMutationFailure(t, err)
		return core.Message{}, false
	}
	a.syncQueuedMessagesFromWorkspace(t)
	a.mergeEngineSentSidecars(t, added.ID, msg, input)
	a.markChat()
	a.markSidebar()
	return added, true
}

func (a *App) mutateQueueThread(t *Thread, fullRender bool, fn func(ws workspaceMutator, ctx context.Context) (bool, error)) bool {
	if a == nil || t == nil {
		return false
	}
	if err := a.ensureQueueWorkspaceThread(t); err != nil {
		a.reportQueueMutationFailure(t, err)
		return false
	}
	ok, err := fn(a.workspaceMutator(), context.Background())
	if err != nil {
		a.reportQueueMutationFailure(t, err)
		return false
	}
	if !ok {
		a.syncQueuedMessagesFromWorkspace(t)
		return false
	}
	a.finishQueueMutation(t, fullRender)
	return true
}

func (a *App) engineMoveQueuedMessage(t *Thread, messageID string, to int) bool {
	return a.mutateQueueThread(t, false, func(ws workspaceMutator, ctx context.Context) (bool, error) {
		return ws.MoveQueuedMessage(ctx, t.ID, messageID, to)
	})
}

func (a *App) enginePromoteQueuedMessage(t *Thread, messageID string) bool {
	return a.mutateQueueThread(t, false, func(ws workspaceMutator, ctx context.Context) (bool, error) {
		return ws.PromoteQueuedMessage(ctx, t.ID, messageID)
	})
}

func (a *App) engineRemoveQueuedMessage(t *Thread, messageID string) bool {
	return a.mutateQueueThread(t, false, func(ws workspaceMutator, ctx context.Context) (bool, error) {
		return ws.RemoveQueuedMessage(ctx, t.ID, messageID)
	})
}

func (a *App) deliverQueuedMessage(t *Thread, messageID string, steer bool) bool {
	if a == nil || t == nil {
		return false
	}
	var queued QueuedMessage
	haveQueued := false
	for _, q := range t.Queue {
		if q.ID == messageID {
			queued = q
			haveQueued = true
			break
		}
	}
	if err := a.ensureQueueWorkspaceThread(t); err != nil {
		a.reportQueueMutationFailure(t, err)
		return false
	}
	ws := a.workspaceMutator()
	var (
		ok  bool
		err error
	)
	if steer {
		ok, err = ws.SteerQueuedMessage(context.Background(), t.ID, messageID)
	} else {
		ok, err = ws.SendQueuedMessage(context.Background(), t.ID, messageID)
	}
	if err != nil {
		a.reportQueueMutationFailure(t, err)
		return false
	}
	if !ok {
		a.syncQueuedMessagesFromWorkspace(t)
		return false
	}
	a.renderThreadFromEngine(t.ID)
	if haveQueued {
		input := coreSendInputFromUI(t, queued)
		a.mergeEngineSentSidecars(t, messageID, queued, input)
	}
	a.markChat()
	a.markSidebar()
	return true
}

func (a *App) engineSendQueuedMessage(t *Thread, messageID string) bool {
	return a.deliverQueuedMessage(t, messageID, false)
}

func (a *App) engineSteerQueuedMessage(t *Thread, messageID string) bool {
	return a.deliverQueuedMessage(t, messageID, true)
}

func (a *App) engineClearQueue(t *Thread) bool {
	return a.mutateQueueThread(t, false, func(ws workspaceMutator, ctx context.Context) (bool, error) {
		return ws.ClearQueue(ctx, t.ID)
	})
}

func (a *App) workspacePendingApproval(threadID, approvalID string) bool {
	if a == nil || threadID == "" || approvalID == "" {
		return false
	}
	for _, ap := range a.workspaceReader().PendingApprovals(threadID) {
		if ap.ID == approvalID || (ap.HookApprovalID != "" && ap.HookApprovalID == approvalID) {
			return true
		}
	}
	return false
}

func (a *App) engineResolveApproval(t *Thread, ap *ApprovalCard, decision agent.ApprovalDecision) (handled bool, resolved bool) {
	if a == nil || t == nil || ap == nil {
		return false, false
	}
	if !a.workspaceReader().HasThread(t.ID) {
		return false, false
	}
	if a.engineThread(t) == nil && !a.workspacePendingApproval(t.ID, strings.TrimSpace(ap.ID)) &&
		!a.workspacePendingApproval(t.ID, strings.TrimSpace(ap.HookApprovalID)) {
		return false, false
	}
	id := strings.TrimSpace(ap.HookApprovalID)
	if id == "" {
		id = strings.TrimSpace(ap.ID)
	}
	if id == "" {
		return true, false
	}
	decStr := "approved"
	switch decision {
	case agent.ApprovalAllowAlways:
		decStr = "always_allowed"
	case agent.ApprovalDeny:
		decStr = "denied"
	}
	resolvedApproval, err := a.workspaceMutator().ResolveApproval(context.Background(), t.ID, id, decStr)
	if err != nil {
		a.reportMutationFailure(t, err)
		return true, false
	}
	_ = resolvedApproval
	a.renderThreadFromEngine(t.ID)
	return true, true
}

func (a *App) engineAnswerQuestion(t *Thread, card *QuestionCardState, answers []agent.QuestionAnswer, cancel bool) (handled bool, resolved bool) {
	if a == nil || t == nil || card == nil {
		return false, false
	}
	if !a.workspaceReader().HasThread(t.ID) {
		return false, false
	}
	questionID := strings.TrimSpace(card.engineQuestionID)
	if questionID == "" {
		questionID = strings.TrimSpace(card.QuestionID)
	}
	if questionID == "" {
		questionID = strings.TrimSpace(card.ID)
	}
	if questionID == "" {
		return true, false
	}
	// Only route through the workspace mutation seam when the canonical
	// transcript actually holds this pending question. Transient view-only
	// question responders remain handled by the local card path.
	canonical, err := a.workspaceReader().ThreadByID(t.ID)
	if err != nil {
		return false, false
	}
	pending := false
	for _, msg := range canonical.Messages {
		for _, q := range msg.Questions {
			if q.ID == questionID || q.ID+"-text" == questionID {
				pending = true
				break
			}
		}
		if pending {
			break
		}
	}
	if !pending {
		return false, false
	}
	in := core.AnswerQuestionInput{Cancel: cancel}
	if !cancel {
		in.Answers = answers
	}
	if _, err := a.workspaceMutator().AnswerQuestion(context.Background(), t.ID, questionID, in); err != nil {
		a.reportMutationFailure(t, err)
		return true, false
	}
	a.renderThreadFromEngine(t.ID)
	return true, true
}

func (a *App) engineCancelThread(t *Thread) bool {
	if a.engineThread(t) == nil {
		return false
	}
	_ = a.workspaceMutator().CancelThread(t.ID)
	a.renderThreadFromEngine(t.ID)
	a.markChat()
	a.markSidebar()
	return true
}

// cancelThreadTurn stops any live turn owned by t through Engine.
func (a *App) cancelThreadTurn(t *Thread) bool {
	if t == nil {
		return false
	}
	if a.engineThread(t) == nil {
		return false
	}
	ws := a.workspaceMutator()
	if !ws.HasActiveRun(t.ID) {
		return false
	}
	_ = ws.CancelThread(t.ID)
	a.renderThreadFromEngine(t.ID)
	return true
}

// stopActiveThreadTurn handles the desktop Stop control for the active tab.
func (a *App) stopActiveThreadTurn(t *Thread, m *Message) {
	if th := t; th != nil {
		if a.engineCancelThread(th) {
			return
		}
		if th.runningMessage != nil {
			m = th.runningMessage
		}
		if th.RunHandle != nil {
			th.sessionRelease = th.RunHandle.Done()
			th.syncEphemeralSidecar()
			th.RunHandle.Cancel()
			th.tasks = nil
			th.finishGoalTurn()
			th.RunHandle = nil
		}
		if m != nil {
			m.outcome = agent.TurnCancelled
			m.finishStream()
			a.appendAgentStatus(m, a.t("reply.agentStopped"))
		}
		th.runningMessage = nil
		th.Status = StatusReady
		th.touchActivity()
		th.appendTerminalLog("■ " + a.t("reply.agentStopped"))
		if !a.engineOwnsThreadID(th.ID) && a.workspaceReader().HasThread(th.ID) {
			a.muteEngineEcho(func() {
				_ = a.workspaceMutator().CancelThread(th.ID)
			})
			a.markThreadViewSynced(th.ID)
		}
		a.syncThreadTurn(th)
	}
}

// engineThreadActive reports whether Engine currently runs a turn for t.
func (a *App) engineThreadActive(t *Thread) bool {
	if a.engineThread(t) != nil {
		return a.workspaceMutator().HasActiveRun(t.ID)
	}
	return false
}

// updateEngineThreadFields sends desktop-originated thread metadata mutations
// (title, pin, unread) through the Engine so persistence and paired-client
// events stay canonical.
func (a *App) updateEngineThreadFields(th *Thread, in core.UpdateThreadInput) (core.Thread, bool) {
	if a == nil || th == nil || !a.engineBackedThread(th) {
		return core.Thread{}, false
	}
	return a.persistEngineThreadUpdate(th, in)
}

// updateEngineThreadUnread sends explicit desktop unread changes through the
// Engine, which owns canonical unread state and single-writer persistence.
func (a *App) updateEngineThreadUnread(th *Thread, unread, manual bool) bool {
	updated, ok := a.updateEngineThreadFields(th, core.UpdateThreadInput{Unread: &unread})
	if !ok {
		return false
	}
	if cur := a.threadByID(th.ID); cur != nil {
		cur.Unread = updated.Unread
		cur.Status = uiThreadStatusFromCore(updated.Status)
		if sc := a.sidecarStore().thread(cur.ID); sc != nil {
			sc.ManualUnread = manual
		}
		a.markThreadViewSynced(cur.ID)
		bumpSig(cur.turnRev)
	}
	return true
}

// deleteEngineThreadRecord removes a host-deleted thread from the Engine (when
// present) so the Engine owns persistence and workspace.updated delivery.
func (a *App) deleteEngineThreadRecord(threadID string) bool {
	if a == nil || threadID == "" {
		return false
	}
	if a.ensureEngine() == nil {
		return false
	}
	ws := a.workspaceMutator()
	if _, err := a.workspaceReader().ThreadByID(threadID); err != nil {
		return false
	}
	a.muteEngineEcho(func() {
		_ = ws.DeleteThread(context.Background(), threadID, false, false)
	})
	return true
}

// engineTurnActiveAt reports whether a desktop thread has a live or waiting turn.
func engineTurnActiveAt(t *Thread) bool {
	if t == nil {
		return false
	}
	busy, _ := threadActiveRun(t)
	return busy || t.Status == StatusRunning || t.Status == StatusWaiting
}

func threadHasLiveMessage(t *Thread) bool {
	if t == nil {
		return false
	}
	for _, m := range t.Messages {
		if m != nil && m.ThinkingLive {
			return true
		}
	}
	return false
}
