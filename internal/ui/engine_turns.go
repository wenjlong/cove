package coveui

import (
	"context"
	"errors"
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"
)

// usingBackgroundClient reports whether turns for t are executed by the
// detached desktop-run service. That client mode keeps its original path.
func (a *App) usingBackgroundClient() bool {
	return a != nil && a.BackgroundRuns && a.background.client != nil && a.PrefsPath != ""
}

// engineTurnEligible reports whether a desktop turn for t must execute on
// *core.Engine. Demo fixtures and the background-run client mode stay local.
func (a *App) engineTurnEligible(t *Thread) bool {
	return a != nil && t != nil && !t.IsDemo && a.Runner != nil && !a.usingBackgroundClient()
}

// engineThread returns the App's Engine when it already owns thread t.
func (a *App) engineThread(t *Thread) *core.Engine {
	if a == nil || t == nil || t.IsDemo || a.Engine == nil {
		return nil
	}
	if _, err := a.Engine.ThreadByID(t.ID); err != nil {
		return nil
	}
	return a.Engine
}

// syncEngineForThreadTurn refreshes runner/prefs/metadata before sending a
// desktop turn through the Engine. Existing Engine transcripts are never
// overwritten by the UI projection.
func (a *App) syncEngineForThreadTurn(t *Thread) *core.Engine {
	if a == nil || t == nil || t.IsDemo {
		return nil
	}
	eng := a.ensureEngine()
	if eng == nil {
		return nil
	}
	a.configureEnginePersistence(eng)
	eng.SyncPresentation(a.workspacePresentation())
	eng.SyncRepos(a.realReposForEngine())
	_, existedErr := eng.ThreadByID(t.ID)
	meta := a.realThreadMetaForEngine()
	active := eng.HasActiveRun(t.ID)
	if !active {
		for i := range meta {
			if meta[i].ID == t.ID && meta[i].Status == "running" && !threadHasLiveMessage(t) {
				meta[i].Status = "ready"
			}
		}
	}
	eng.SyncThreadMeta(meta)
	if existedErr != nil {
		qm := make([]core.Message, 0, len(t.Queue))
		for _, q := range t.Queue {
			qm = append(qm, syncQueuedMessageForEngine(q))
		}
		eng.SyncThreadQueue(t.ID, qm)
		if len(t.Messages) > 0 {
			eng.MirrorThreadMessages(t.ID, convertDesktopMessagesWithQuestions(t))
		}
	} else if !active {
		// Desktop-side metadata edits (review notes, titles, model fields,
		// queue edits) ride the Engine's single-writer persistence path.
		eng.MirrorThreadMessages(t.ID, convertDesktopMessagesWithQuestions(t))
	}
	return eng
}

func savedAttachmentsFromUI(atts []Attachment) []core.StagedAttachment {
	if len(atts) == 0 {
		return nil
	}
	out := make([]core.StagedAttachment, 0, len(atts))
	for _, att := range atts {
		out = append(out, config.SavedAttachment{
			ID:      att.ID,
			Name:    att.Name,
			Path:    att.Path,
			Size:    att.Size,
			IsImage: att.IsImage,
			IsDir:   att.IsDir,
		})
	}
	return out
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
		LocalAttachments: savedAttachmentsFromUI(msg.Attachments),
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
			t.Title = promptTitle(titleSrc)
		}
	}
	if msg.PermissionMode != "" {
		t.Mode = msg.PermissionMode
	}
	eng := a.syncEngineForThreadTurn(t)
	if eng == nil {
		return false, false
	}
	msg.Attachments = atts
	input := coreSendInputFromUI(t, msg)
	userMsg, err := eng.SendMessage(context.Background(), t.ID, input)
	if err != nil {
		a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": err.Error()})
		a.markChat()
		return true, false
	}
	a.syncThreadFromEngine(t.ID)
	a.mergeEngineSentSidecars(t, userMsg.ID, msg, input)
	if tab != nil {
		tab.ForceScrollBottom = true
	} else {
		for _, p := range a.Panes {
			for _, pt := range p.Tabs {
				if pt.ThreadID == t.ID {
					pt.ForceScrollBottom = true
				}
			}
		}
	}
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
	eng := a.syncEngineForThreadTurn(th)
	if eng == nil {
		return false
	}
	if !eng.HasActiveRun(th.ID) {
		eng.MirrorThreadMessages(th.ID, convertDesktopMessagesWithQuestions(th))
	}
	eng.AnnounceThreadCreated(th.ID)
	input := coreSendInputFromUI(th, msg)
	userMsg, err := eng.SendMessage(context.Background(), th.ID, input)
	if err != nil {
		a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": err.Error()})
		a.markChat()
		return true
	}
	a.syncThreadFromEngine(th.ID)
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
	if !th.IsDemo {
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
	if eng == nil || !eng.HasActiveRun(t.ID) {
		return false
	}
	input := coreSendInputFromUI(t, msg)
	userMsg, err := eng.SendMessage(context.Background(), t.ID, input)
	if err != nil {
		a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": err.Error()})
		a.markChat()
		return true
	}
	_, _ = eng.UpdateQueue(context.Background(), t.ID, userMsg.ID, "steer")
	a.syncThreadFromEngine(t.ID)
	a.mergeEngineSentSidecars(t, userMsg.ID, msg, input)
	a.markChat()
	a.markSidebar()
	return true
}

// engineContinueQueuedTasks drains one Engine-owned queued prompt into an
// active task-monitoring turn using native steering.
func (a *App) engineContinueQueuedTasks(th *Thread) {
	if th == nil || th.IsDemo || !th.monitoringTasks() || len(th.Queue) == 0 {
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
	if eng == nil || !eng.HasActiveRun(th.ID) {
		return
	}
	if ok, err := eng.UpdateQueue(context.Background(), th.ID, first.ID, "steer"); err != nil || !ok {
		return
	}
	a.syncThreadFromEngine(th.ID)
	a.markChat()
	a.markSidebar()
}

// engineSteerPrompt interrupts the active Engine turn (or falls back to a new
// turn inside Engine) and starts prompt immediately.
func (a *App) engineSteerPrompt(t *Thread, prompt QueuedMessage) bool {
	if !a.engineTurnEligible(t) {
		return false
	}
	eng := a.syncEngineForThreadTurn(t)
	if eng == nil {
		return false
	}
	input := coreSendInputFromUI(t, prompt)
	userMsg, err := eng.SendMessage(context.Background(), t.ID, input)
	if err != nil {
		a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": err.Error()})
		return false
	}
	ok, err := eng.UpdateQueue(context.Background(), t.ID, userMsg.ID, "send")
	if err != nil {
		// The turn may have finished between queueing and steering; if the
		// message was already promoted by normal draining it is still handled.
		_ = ok
	}
	a.syncThreadFromEngine(t.ID)
	a.mergeEngineSentSidecars(t, userMsg.ID, prompt, input)
	a.markChat()
	a.markSidebar()
	return true
}

func (a *App) engineMoveQueuedMessage(t *Thread, messageID string, to int) bool {
	eng := a.engineThread(t)
	if eng == nil {
		return false
	}
	if ok, err := eng.MoveQueuedMessage(context.Background(), t.ID, messageID, to); err != nil || !ok {
		return false
	}
	a.syncThreadFromEngine(t.ID)
	a.markChat()
	return true
}

func (a *App) engineQueueAction(t *Thread, messageID, action string) bool {
	eng := a.engineThread(t)
	if eng == nil {
		return false
	}
	ok, err := eng.UpdateQueue(context.Background(), t.ID, messageID, action)
	if err != nil || !ok {
		return false
	}
	a.syncThreadFromEngine(t.ID)
	a.markChat()
	a.markSidebar()
	return true
}

func (a *App) engineClearQueue(t *Thread) bool {
	eng := a.engineThread(t)
	if eng == nil {
		return false
	}
	ids := make([]string, 0, len(t.Queue))
	for _, q := range t.Queue {
		if q.ID != "" {
			ids = append(ids, q.ID)
		}
	}
	// Read the engine's canonical queue in case the UI projection lags.
	if snapshot, err := eng.ThreadByID(t.ID); err == nil {
		if len(snapshot.QueuedMessages) > 0 {
			ids = ids[:0]
			for _, q := range snapshot.QueuedMessages {
				if q.ID != "" {
					ids = append(ids, q.ID)
				}
			}
		}
	}
	for _, id := range ids {
		_, _ = eng.UpdateQueue(context.Background(), t.ID, id, "remove")
	}
	a.syncThreadFromEngine(t.ID)
	a.markChat()
	return true
}

func (a *App) engineResolveApproval(t *Thread, ap *ApprovalCard, decision agent.ApprovalDecision) (handled bool, resolved bool) {
	if a == nil || t == nil || ap == nil {
		return false, false
	}
	eng := a.engineThread(t)
	if eng == nil {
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
	if _, err := eng.ResolveApproval(id, decStr); err != nil {
		if errors.Is(err, core.ErrApprovalResolved) {
			a.syncThreadFromEngine(t.ID)
			return true, false
		}
		return true, false
	}
	a.syncThreadFromEngine(t.ID)
	return true, true
}

func (a *App) engineAnswerQuestion(t *Thread, card *QuestionCardState, answers []agent.QuestionAnswer, cancel bool) (handled bool, resolved bool) {
	if a == nil || t == nil || card == nil {
		return false, false
	}
	eng := a.engineThread(t)
	if eng == nil {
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
	in := core.AnswerQuestionInput{Cancel: cancel}
	if !cancel {
		in.Answers = answers
	}
	err := eng.AnswerQuestion(context.Background(), t.ID, questionID, in)
	if err != nil {
		a.syncThreadFromEngine(t.ID)
		return true, false
	}
	a.syncThreadFromEngine(t.ID)
	return true, true
}

func (a *App) engineCancelThread(t *Thread) bool {
	eng := a.engineThread(t)
	if eng == nil {
		return false
	}
	_ = eng.CancelThread(t.ID)
	a.syncThreadFromEngine(t.ID)
	a.markChat()
	a.markSidebar()
	return true
}

func (a *App) engineStopTask(t *Thread, taskID string) bool {
	eng := a.engineThread(t)
	if eng == nil {
		return false
	}
	ok := eng.StopTask(t.ID, taskID)
	a.syncThreadFromEngine(t.ID)
	return ok
}

// engineThreadActive reports whether Engine currently runs a turn for t.
func (a *App) engineThreadActive(t *Thread) bool {
	if eng := a.engineThread(t); eng != nil {
		return eng.HasActiveRun(t.ID)
	}
	return false
}

// updateEngineThreadFields sends desktop-originated thread metadata mutations
// (title, pin, unread) through the Engine so persistence and paired-client
// events stay canonical.
func (a *App) updateEngineThreadFields(th *Thread, in core.UpdateThreadInput) (core.Thread, bool) {
	if a == nil || th == nil || th.IsDemo || a.Engine == nil {
		return core.Thread{}, false
	}
	if _, err := a.Engine.ThreadByID(th.ID); err != nil {
		return core.Thread{}, false
	}
	if len(th.Messages) > 0 {
		a.Engine.MirrorThreadMessages(th.ID, convertDesktopMessagesWithQuestions(th))
	}
	updated, err := a.Engine.UpdateThread(context.Background(), th.ID, in)
	if err != nil {
		return core.Thread{}, false
	}
	return updated, true
}

// updateEngineThreadUnread sends explicit desktop unread changes through the
// Engine, which owns canonical unread state and single-writer persistence.
func (a *App) updateEngineThreadUnread(th *Thread, unread, manual bool) bool {
	updated, ok := a.updateEngineThreadFields(th, core.UpdateThreadInput{Unread: &unread})
	if !ok {
		return false
	}
	if cur := a.threadByID(th.ID); cur != nil {
		projectCoreThread(cur, updated)
		cur.manualUnread = manual
		bumpSig(cur.turnRev)
	}
	return true
}

// deleteEngineThreadRecord removes a host-deleted thread from the Engine (when
// present) so the Engine owns persistence and workspace.updated delivery.
func (a *App) deleteEngineThreadRecord(threadID string) bool {
	if a == nil || a.Engine == nil || threadID == "" {
		return false
	}
	if _, err := a.Engine.ThreadByID(threadID); err != nil {
		return false
	}
	_ = a.Engine.DeleteThread(context.Background(), threadID, false, false)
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
