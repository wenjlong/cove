package coveui

import (
	"strings"

	"cove/internal/core"
	"cove/internal/i18n"
)

// desktopNotifier implements core.Notifier for the desktop host. The Engine
// owns the decision of when to notify and the unread/waiting transitions; this
// adapter renders the OS notification on the UI thread and preserves the
// notification-click thread/question IDs.
type desktopNotifier struct {
	app *App
}

func (n desktopNotifier) OnApprovalRequested(ap core.Approval, _, _ int) {
	a := n.app
	if a == nil {
		return
	}
	var thSnap core.Thread
	if a.Engine != nil {
		thSnap, _ = a.workspaceReader().ThreadByID(ap.ThreadID)
	}
	a.postOnUI(func() {
		if !a.NotifyApproval {
			return
		}
		th := a.notificationThread(ap.ThreadID, thSnap)
		if th == nil {
			return
		}
		approvalID := strings.TrimSpace(ap.HookApprovalID)
		if approvalID == "" {
			approvalID = strings.TrimSpace(ap.ID)
		}
		a.notifyThreadApproval(th, approvalID, ap.Command, "", nil)
	})
}

func (n desktopNotifier) OnThreadStatusChanged(core.Thread, int, int) {
	// APNs uses this callback for Live Activity updates. Desktop renders
	// user-facing notifications from OnApprovalRequested/OnThreadNotification.
}

func (n desktopNotifier) OnThreadNotification(ev core.ThreadNotification) {
	a := n.app
	if a == nil {
		return
	}
	a.postOnUI(func() {
		th := a.notificationThread(ev.Thread.ID, ev.Thread)
		if th == nil {
			return
		}
		msg := a.notificationMessage(th, ev.Message)
		switch ev.Kind {
		case core.ThreadNotificationCompleted:
			if a.NotifyComplete {
				a.notifyThreadCompleted(th, msg)
			}
		case core.ThreadNotificationFailed:
			if a.NotifyComplete {
				a.notifyThreadFailed(th, msg, ev.ErrorText)
			}
		case core.ThreadNotificationInterrupted:
			if a.NotifyComplete {
				reason := interruptedNotificationReason(a.currentLocaleTag(), ev.Reason)
				a.notifyThreadInterrupted(th, msg, reason)
			}
		case core.ThreadNotificationQuestion:
			if msg == nil {
				msg = &Message{ID: ev.Message.ID}
			}
			card := engineNotificationQuestionCard(msg, ev.Question)
			if card != nil {
				a.notifyThreadQuestion(th, msg, card)
			}
		}
	})
}

func (a *App) notificationThread(id string, src core.Thread) *Thread {
	if id == "" {
		id = src.ID
	}
	if th := a.threadByID(id); th != nil {
		if th.IsDemo {
			return th
		}
		return th
	}
	if id == "" {
		return nil
	}
	th := applyEngineThreadView(nil, src)
	th.ID = id
	th.IsDemo = false
	return th
}

func (a *App) notificationMessage(th *Thread, src core.Message) *Message {
	if th != nil && src.ID != "" {
		if msg := threadMessageByID(th, src.ID); msg != nil {
			return msg
		}
	}
	if src.ID == "" && strings.TrimSpace(src.Text) == "" {
		return nil
	}
	msg := applyEngineMessageView(nil, src)
	if msg.ID == "" {
		msg.ID = src.ID
	}
	return msg
}

func engineNotificationQuestionCard(msg *Message, q core.Questionnaire) *QuestionCardState {
	if msg != nil {
		for _, card := range msg.questionCards() {
			if card != nil && card.engineQuestionID == q.ID {
				return card
			}
		}
	}
	card := newQuestionCardState(q.Items, true)
	card.Structured = true
	card.Parsed = true
	card.engineQuestionID = q.ID
	card.engineCanCancel = q.CanCancel || q.Async
	card.ReplyAsMessage = q.Async
	card.BeforeText = ""
	if q.BeforeText != nil {
		card.BeforeText = *q.BeforeText
	}
	card.AfterText = q.AfterText
	if q.SourceEnd > 0 {
		card.SourceEnd = q.SourceEnd
	}
	if q.Echo != "" {
		card.SourceText = q.Echo
	}
	if q.Async {
		card.ID = q.ID
	} else if strings.HasSuffix(q.ID, "-text") {
		if msg != nil {
			card.SourceText = msg.Text
		}
	} else if q.RunnerID != "" {
		card.QuestionID = q.RunnerID
	}
	return card
}

func interruptedNotificationReason(locale, raw string) string {
	switch strings.TrimSpace(raw) {
	case "max_tokens":
		return i18n.T(locale, "reply.turnTokenLimit")
	case "max_turn_requests":
		return i18n.T(locale, "reply.turnRequestLimit")
	case "refusal":
		return i18n.T(locale, "reply.turnRefused")
	default:
		return strings.TrimSpace(raw)
	}
}
