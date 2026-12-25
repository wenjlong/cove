package coveui

import (
	"context"
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/components"
	"cove/internal/core"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type messageEdit struct {
	target       *Message
	messageCount int
	draft        QueuedMessage
}

func (a *App) editableMessage(tab *ChatTab, t *Thread) *Message {
	if t == nil || t.Status != StatusReady || t.WorktreeCreating || a.isRemovingWorktree(t) ||
		tab.pendingSwitch != nil || len(t.Queue) != 0 || t.cancelTUIStart != nil || t.AgentTerm != nil {
		return nil
	}
	if busy, _ := threadActiveRun(t); busy {
		return nil
	}
	for _, m := range slices.Backward(t.Messages) {
		if m.IsUser {
			if strings.TrimSpace(m.Text) == "" && len(m.Attachments) == 0 {
				return nil
			}
			return m
		}
	}
	return nil
}

func (a *App) beginMessageEdit(pane *ChatPane, tab *ChatTab, t *Thread, m *Message) bool {
	if m == nil || tab.edit != nil || a.editableMessage(tab, t) != m {
		return false
	}
	a.focusPane(pane)
	tab.edit = &messageEdit{
		target:       m,
		messageCount: len(t.Messages),
		draft:        QueuedMessage{Text: tab.ComposerInput, QuotedRefs: tab.QuotedRefs, Attachments: tab.Attachments},
	}
	tab.ComposerInput, tab.QuotedRefs, tab.Attachments = m.Text, nil, cloneAttachments(m.Attachments)
	a.markChat()
	return true
}

func (a *App) finishMessageEdit(tab *ChatTab) {
	draft := tab.edit.draft
	tab.edit = nil
	tab.ComposerInput, tab.QuotedRefs, tab.Attachments = draft.Text, draft.QuotedRefs, draft.Attachments
	a.markChat()
}

func (a *App) sendMessageEdit(tab *ChatTab, t *Thread, msg QueuedMessage) {
	if tab == nil || tab.edit == nil || t == nil {
		return
	}
	// Another pane or a remote client can advance this thread while the draft is open.
	target := tab.edit.target
	if len(t.Messages) != tab.edit.messageCount || a.editableMessage(tab, t) != target {
		a.toast(a.t("chat.editUnavailable"))
		return
	}
	index := slices.Index(t.Messages, target)
	if index < 0 {
		a.toast(a.t("chat.editUnavailable"))
		return
	}
	// Resuming the original session would silently give the agent both requests.
	msg.handoff = a.editHistoryFrom(t, t.Messages[:index], target, msg.Text)
	if !t.IsDemo {
		if _, err := a.ensureEngineThread(t); err != nil {
			a.reportMutationFailure(t, err)
			return
		}
		_, err := a.workspaceMutator().EditMessage(context.Background(), t.ID, target.ID, core.EditMessageInput{
			Text:             strings.TrimSpace(msg.Text),
			LocalAttachments: savedAttachmentsFromView(msg.Attachments),
			QuotedFiles:      slices.Clone(msg.QuotedRefs),
			PermissionMode:   string(msg.PermissionMode),
			Handoff:          coreHandoffFromUI(t, msg.handoff),
		})
		if err != nil {
			a.reportMutationFailure(t, err)
			return
		}
		a.finishMessageEdit(tab)
		a.renderThreadFromEngine(t.ID)
		tab.ForceScrollBottom = true
		a.markChat()
		a.markSidebar()
		return
	}
	t.Messages = t.Messages[:index]
	t.resetAgentSession()
	a.finishMessageEdit(tab)
	a.dispatchQueuedMessage(tab, t, msg)
}

func (a *App) deleteThreadMessage(t *Thread, m *Message) {
	if a == nil || t == nil || m == nil || m.ThinkingLive {
		return
	}
	if !t.IsDemo {
		if _, err := a.ensureEngineThread(t); err != nil {
			a.reportMutationFailure(t, err)
			return
		}
	}
	if _, err := a.workspaceMutator().DeleteMessage(context.Background(), t.ID, m.ID); err != nil {
		a.reportMutationFailure(t, err)
		return
	}
	a.renderThreadFromEngine(t.ID)
	a.markChat()
	a.markSidebar()
}

func (a *App) editHistory(t *Thread, target *Message, text string) *handoffInput {
	return a.editHistoryFrom(t, t.Messages, target, text)
}

func (a *App) editHistoryFrom(t *Thread, messages []*Message, target *Message, text string) *handoffInput {
	// Preserve the switch marker, but never retransmit another agent's history.
	if target.HandoffFrom != "" {
		return &handoffInput{sourceID: t.ID, messages: len(messages) + 1, from: target.HandoffFrom, target: target.HandoffTo}
	}
	// A prefix would turn a slash command into an ordinary prompt.
	if command, _ := agent.SplitSlashCommand(text); command != "" || len(messages) == 0 {
		return nil
	}
	start := 0
	for i, m := range slices.Backward(messages) {
		if m.HandoffFrom != "" {
			start = i
			break
		}
	}
	history := handoffExcerpt(&Thread{Messages: messages[start:]}, handoffBudget)
	return &handoffInput{context: "[Cove] " + a.t("handoff.reference") + "\n" + history + "\n[/Cove]\n\n"}
}

func (a *App) renderUserActions(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, m *Message) {
	c := ui.Current()
	ui.Dynamic(func() {
		a.trackChat(&t.turnRev)
		_ = a.sig.locale.Get()
		canEdit := tab.edit == nil && a.editableMessage(tab, t) == m
		canCopy := strings.TrimSpace(m.Text) != ""
		if !canEdit && !canCopy {
			return
		}
		key := pane.ID + "-" + tab.ID + "-" + m.ID
		ui.Row().Key("user-actions-"+key).Style(
			style.Padding(4, 0, 0, 0),
			style.Gap(2),
			style.Align(style.Center),
			style.NoShrink(true),
			style.Opacity(0),
			style.GroupHover(style.Opacity(1)),
			style.Hover(style.Opacity(1)),
			components.HoverTransition,
		).Children(func() {
			if canCopy {
				copyKey := "copy-user-" + key
				icon, label := icons.copyIcon, a.t("chat.copyMessage")
				if a.isCopied(copyKey) {
					icon, label = icons.check, a.t("common.copied")
				}
				components.IconButton(pal, label, icon, false).Key(copyKey).OnClick(func() {
					c.WriteClipboard(m.Text)
					a.markCopied(copyKey)
				})
			}
			if canEdit {
				components.IconButton(pal, a.t("chat.editLast"), icons.edit, false).Key("edit-user-" + key).OnClick(func() {
					a.beginMessageEdit(pane, tab, t, m)
				})
			}
			components.IconButton(pal, a.t("chat.deleteMessage"), icons.trash, false).Key("delete-user-" + key).OnClick(func() {
				a.deleteThreadMessage(t, m)
				a.Sync()
			})
		})
	})
}
