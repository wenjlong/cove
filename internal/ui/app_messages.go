package coveui

import (
	"context"
	"slices"
	"strings"
)

func (a *App) addQuoteRefToTab(tab *ChatTab, ref string) {
	if tab == nil {
		return
	}
	if !slices.Contains(tab.QuotedRefs, ref) {
		tab.QuotedRefs = append(tab.QuotedRefs, ref)
	}
}

func (a *App) removeQuoteRefFromTab(tab *ChatTab, ref string) {
	if tab == nil {
		return
	}
	tab.QuotedRefs = slices.DeleteFunc(tab.QuotedRefs, func(v string) bool { return v == ref })
}

func threadActiveRun(t *Thread) (busy bool, liveMsg *Message) {
	if t == nil {
		return false, nil
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if t.Messages[i].ThinkingLive {
			liveMsg = t.Messages[i]
			break
		}
	}
	return t.RunHandle != nil || liveMsg != nil, liveMsg
}

func formatPromptDisplay(text string, refs []string) string {
	displayText := strings.TrimSpace(text)
	if len(refs) == 0 {
		return displayText
	}
	tags := make([]string, 0, len(refs))
	for _, r := range refs {
		if strings.TrimSpace(r) != "" {
			tags = append(tags, "@"+strings.TrimSpace(r))
		}
	}
	if len(tags) == 0 {
		return displayText
	}
	if displayText != "" {
		return strings.Join(tags, " ") + " " + displayText
	}
	return strings.Join(tags, " ")
}

func (a *App) sendMessageInTab(pane *ChatPane, tab *ChatTab) {
	if th := a.threadByID(tab.ThreadID); th != nil && th.ImportedDir != nil {
		if strings.TrimSpace(tab.ComposerInput) != "" || len(tab.Attachments) > 0 {
			// A slow filesystem or a native picker may outlive the submitted draft.
			text, refs, atts := tab.ComposerInput, slices.Clone(tab.QuotedRefs), slices.Clone(tab.Attachments)
			edit, change := tab.edit, tab.pendingSwitch
			a.checkHistoryDir(th, func() {
				current, _, mounted := a.findPaneAndTab(pane.ID, tab.ID)
				if current != pane || mounted != tab || tab.ThreadID != th.ID || pane.currentTab() != tab ||
					tab.ComposerInput != text || tab.edit != edit || tab.pendingSwitch != change ||
					!slices.Equal(refs, tab.QuotedRefs) || !slices.EqualFunc(atts, tab.Attachments, func(x, y Attachment) bool { return x.ID == y.ID && x.Path == y.Path }) {
					return
				}
				a.sendCheckedMessage(pane, tab)
			})
		}
		return
	}
	a.sendCheckedMessage(pane, tab)
}

func (a *App) sendCheckedMessage(pane *ChatPane, tab *ChatTab) {
	text := strings.TrimSpace(tab.ComposerInput)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	if text == "" && len(atts) == 0 {
		return
	}
	a.focusPane(pane)
	t := a.threadByID(tab.ThreadID)
	if t != nil && t.worktreeMissing {
		a.toast(a.t("chat.worktreeMissing"))
		return
	}
	if h := tab.pendingSwitch; h != nil {
		if !a.canStartHandoff(t, h) {
			a.toast(a.t("handoff.busy"))
			return
		}
		tab.pendingSwitch = nil
		tab.ComposerInput, tab.QuotedRefs, tab.Attachments = "", nil, nil
		if !a.switchAgent(t, h) {
			a.Sync()
			return
		}
		a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts, handoff: h})
		a.Sync()
		return
	}
	if t == nil || a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	goalCommand := a.isGoalCommandForThread(t, text)
	if goalCommand {
		if len(atts) > 0 || len(refs) > 0 {
			a.toast(a.t("goal.textOnly"))
			return
		}
		// Claude reports terminal-only commands after reading its first prompt.
		if t.Provider == ProviderClaude && t.AvailableCommands != nil && !t.supportsGoal() {
			a.toast(a.t("goal.tuiOnly"))
			return
		}
	}
	a.setThreadUnread(t, false)
	if tab.edit != nil {
		a.sendMessageEdit(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts})
		return
	}
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.Attachments = nil
	if goalCommand && t.Provider == ProviderCodex {
		a.sendGoalCommand(tab, t, text)
		return
	}
	a.sendOrQueuePrompt(tab, t, text, refs, atts)
}

func (a *App) sendOrQueuePrompt(tab *ChatTab, t *Thread, text string, refs []string, atts []Attachment) {
	if a.engineTurnEligible(t) {
		msg := QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}
		if t.monitoringTasks() && a.continueWithTasks(tab, t, msg) {
			return
		}
		if t.goalActionPending(t.goalControlKey(text)) {
			return
		}
		if handled, queued := a.dispatchEngineQueuedMessage(tab, t, msg); handled {
			if queued {
				a.toast(a.tf("toast.queuedMessage", map[string]any{"pos": len(t.Queue)}))
			}
			return
		}
	}
	if busy, _ := threadActiveRun(t); busy {
		if t.monitoringTasks() && a.continueWithTasks(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}) {
			return
		}
		if t.goalActionPending(t.goalControlKey(text)) {
			return
		}
		a.addQueuedMessage(t, QueuedMessage{
			Text:        text,
			QuotedRefs:  refs,
			Attachments: atts,
		})
		a.toast(a.tf("toast.queuedMessage", map[string]any{"pos": len(t.Queue)}))
		return
	}
	a.dispatchPromptToThread(tab, t, text, refs, atts)
}

// steerMessageInTab interrupts the active turn on tab's thread (when busy) and
// immediately sends the composer draft as the next turn.
func (a *App) steerMessageInTab(pane *ChatPane, tab *ChatTab) {
	t := a.threadByID(tab.ThreadID)
	if tab.pendingSwitch != nil || tab.edit != nil || t != nil && a.isGoalCommandForThread(t, tab.ComposerInput) {
		a.sendMessageInTab(pane, tab)
		return
	}
	c := a.uiCtx
	text := strings.TrimSpace(tab.ComposerInput)
	atts := cloneAttachments(tab.Attachments)
	refs := append([]string(nil), tab.QuotedRefs...)
	if text == "" && len(atts) == 0 {
		return
	}
	a.focusPane(pane)
	if t == nil || a.isRemovingWorktree(t) || !a.checkAgentCLI(t.Provider) {
		return
	}
	a.setThreadUnread(t, false)
	tab.ComposerInput = ""
	tab.QuotedRefs = nil
	tab.Attachments = nil

	if busy, _ := threadActiveRun(t); busy {
		prompt := QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts}
		if a.engineThread(t) != nil {
			if a.engineSteerPrompt(t, prompt) {
				if c != nil {
					c.Toast(a.t("toast.steeredMessage"))
				}
			}
			a.Sync()
			return
		}
	}
	a.dispatchPromptToThread(tab, t, text, refs, atts)
}

func (a *App) steerQueuedMessage(pane *ChatPane, tab *ChatTab, t *Thread, idx int) bool {
	c := a.uiCtx
	if t == nil || idx < 0 || idx >= len(t.Queue) || !a.checkAgentCLI(t.Provider) {
		return false
	}
	if pane != nil {
		a.focusPane(pane)
	}
	a.setThreadUnread(t, false)
	qm := t.Queue[idx]
	busy, _ := threadActiveRun(t)
	if busy && a.isGoalCommandForThread(t, qm.Text) {
		return false
	}
	if a.engineSendQueuedMessage(t, qm.ID) {
		if c != nil {
			c.Toast(a.t("toast.steeredMessage"))
		}
		return true
	}
	return false
}

func (a *App) moveQueuedMessage(t *Thread, from, to int) {
	if t == nil || from < 0 || from >= len(t.Queue) || to < 0 || to >= len(t.Queue) || from == to {
		return
	}
	a.engineMoveQueuedMessage(t, t.Queue[from].ID, to)
}

func (a *App) editQueuedMessage(tab *ChatTab, t *Thread, idx int) {
	if tab == nil || tab.edit != nil || t == nil || idx < 0 || idx >= len(t.Queue) {
		return
	}
	qm := t.Queue[idx]
	if !a.engineRemoveQueuedMessage(t, qm.ID) {
		return
	}
	tab.ComposerInput = qm.Text
	tab.QuotedRefs = append([]string(nil), qm.QuotedRefs...)
	tab.Attachments = cloneAttachments(qm.Attachments)
	a.Sync()
}

func (a *App) removeQueuedMessage(t *Thread, idx int) {
	if t == nil || idx < 0 || idx >= len(t.Queue) {
		return
	}
	a.engineRemoveQueuedMessage(t, t.Queue[idx].ID)
}

func (a *App) dispatchPromptToThread(tab *ChatTab, t *Thread, text string, refs []string, atts []Attachment) {
	a.dispatchQueuedMessage(tab, t, QueuedMessage{Text: text, QuotedRefs: refs, Attachments: atts})
}

func (a *App) dispatchQueuedMessage(tab *ChatTab, t *Thread, msg QueuedMessage) {
	if t == nil {
		return
	}
	if a.isRemovingWorktree(t) {
		a.toast(a.t("confirm.worktreeBusy"))
		return
	}
	text := strings.TrimSpace(msg.Text)
	atts := cloneAttachments(msg.Attachments)
	if text == "" && len(atts) == 0 {
		return
	}
	if a.engineTurnEligible(t) {
		if handled, _ := a.dispatchEngineQueuedMessage(tab, t, msg); handled {
			return
		}
	}

	if msg.PermissionMode != "" && !a.setThreadPermissionUI(t, string(msg.PermissionMode)) {
		return
	}
	// Upgrade a standalone worktree's placeholder branch title to the user's first prompt.
	if len(t.Messages) == 0 {
		curTitle := strings.TrimSpace(t.Title)
		if curTitle == "" || strings.EqualFold(curTitle, t.Branch) || strings.EqualFold(curTitle, t.shortBranch()) {
			titleSrc := text
			if titleSrc == "" && len(atts) > 0 {
				titleSrc = atts[0].Name
			}
			if !a.setThreadGeneratedTitleUI(t, promptTitle(titleSrc)) {
				return
			}
		}
	}
	if err := a.ensureSeamThread(t); err != nil {
		a.reportMutationFailure(t, err)
		return
	}
	input := coreSendInputFromUI(t, msg)
	result, err := a.workspaceMutator().PreviewTurn(context.Background(), t.ID, input, a.currentLocaleTag())
	if err != nil {
		a.reportMutationFailure(t, err)
		return
	}
	if len(result.TerminalLogs) > 0 {
		sc := a.sidecarStore().lookupThread(t.ID)
		if sc == nil {
			sc = a.sidecarStore().thread(t.ID)
		}
		if sc != nil {
			sc.TerminalLogs = append(sc.TerminalLogs, result.TerminalLogs...)
		}
	}
	a.renderThreadFromEngine(t.ID)
	a.syncThreadStatusFromWorkspace(t)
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
	a.markChat()
	a.markSidebar()
}
