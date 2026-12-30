package coveui

import (
	"context"
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/harness"
	"cove/internal/i18n"
)

func engineEventThreadID(payload any) string {
	switch p := payload.(type) {
	case map[string]string:
		return p["thread_id"]
	case map[string]any:
		id, _ := p["thread_id"].(string)
		return id
	case core.Thread:
		return p.ID
	case core.Approval:
		return p.ThreadID
	default:
		return ""
	}
}

func (a *App) onEngineEvent(ev core.Event) {
	if a == nil {
		return
	}
	switch ev.Kind {
	case "repo.added", "repo.removed":
		a.postOnUI(func() {
			a.renderReposFromWorkspace()
			a.reconcileWorkspaceInvalidation(true)
			a.markSidebar()
		})
	case "workspace.updated":
		// Workspace index/revision reconciliation owns deletion effects rather
		// than payload-specific event handlers.
		a.postOnUI(func() {
			a.reconcileWorkspaceInvalidation(true)
			a.markSidebar()
			a.markTabs()
			a.markChat()
		})
	case "settings.updated":
		a.postOnUI(func() {
			if eng := a.Engine; eng != nil {
				if hs, err := eng.HostSettings(context.Background()); err == nil {
					a.applyHostSettingsFromEngine(hs)
				}
			}
			a.markSettings()
		})
	case "thread.created":
		if th, ok := ev.Payload.(core.Thread); ok {
			a.postOnUI(func() {
				if a.renderThreadFromEngine(th.ID) && a.ActiveThreadID == "" {
					a.selectThread(th.ID)
				}
				a.markSidebar()
				a.markTabs()
				a.markChat()
			})
			return
		}
		a.postOnUI(func() {
			a.markSidebar()
			a.markChat()
		})
	case "approval.requested":
		if ap, ok := ev.Payload.(core.Approval); ok {
			a.postOnUI(func() {
				a.renderThreadFromEngine(ap.ThreadID)
				if th := a.threadByID(ap.ThreadID); th != nil {
					th.touchActivity()
					a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.hookWaiting", map[string]any{"title": th.displayTitle()})
				}
				a.markChat()
				a.markSidebar()
			})
			return
		}
		a.postOnUI(func() {
			a.markChat()
			a.markSidebar()
		})
	case "approval.resolved":
		if ap, ok := ev.Payload.(core.Approval); ok {
			a.postOnUI(func() {
				a.renderThreadFromEngine(ap.ThreadID)
				a.markChat()
				a.markSidebar()
			})
			return
		}
		a.postOnUI(func() {
			a.markChat()
			a.markSidebar()
		})
	case "question.resolved":
		tid := engineEventThreadID(ev.Payload)
		a.postOnUI(func() {
			if tid != "" {
				a.renderThreadFromEngine(tid)
			}
			a.markChat()
			a.markSidebar()
		})
	case "question.updated":
		tid := engineEventThreadID(ev.Payload)
		a.postOnUI(func() {
			if tid != "" {
				a.renderThreadFromEngine(tid)
				if th := a.threadByID(tid); th != nil {
					th.touchActivity()
				}
			}
			a.markChat()
			a.markSidebar()
		})
	case "thread.error":
		tid := engineEventThreadID(ev.Payload)
		messageID := ""
		errText := ""
		if payload, ok := ev.Payload.(map[string]any); ok {
			messageID, _ = payload["message_id"].(string)
			errText, _ = payload["error"].(string)
		}
		a.postOnUI(func() {
			if tid != "" {
				a.renderThreadFromEngine(tid)
				if th := a.threadByID(tid); th != nil && strings.TrimSpace(errText) != "" {
					msg := threadMessageByID(th, messageID)
					if msg == nil && messageID == "" {
						msg = lastThreadMessage(th)
					}
					if msg != nil {
						msg.outcome = agent.TurnFailed
						msg.lastError = errText
					}
					th.appendTerminalLog("✕ " + errText)
					a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": errText})
				}
			}
			a.markChat()
			a.markSidebar()
		})
	case "thread.deleted":
		a.postOnUI(func() {
			a.reconcileWorkspaceInvalidation(true)
			a.markSidebar()
			a.markTabs()
			a.markChat()
		})
	case "thread.updated", "thread.status", "thread.finished", "thread.queue",
		"message.added", "message.created", "message.delta", "message.thinking", "message.plan",
		"tool.started", "tool.updated", "tool.finished":
		tid := engineEventThreadID(ev.Payload)
		a.postOnUI(func() {
			if tid != "" {
				a.renderThreadFromEngine(tid)
				if th := a.threadByID(tid); th != nil {
					th.touchActivity()
				}
			}
			a.markChat()
			a.markSidebar()
		})
	case "diff.updated", "pr.updated":
		a.postOnUI(func() {
			a.markDiff()
			a.markSidebar()
		})
	}
}

func (a *App) onEngineAgentEvent(threadID, messageID string, ev harness.Event) {
	if a == nil {
		return
	}
	switch typed := ev.(type) {
	case harness.LogEntry:
		line := strings.TrimSpace(typed.Text)
		if line == "" {
			return
		}
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil {
				th.appendTerminalLog(line)
				a.markChat()
			}
		})
	case harness.BackgroundTasksChanged:
		tasks := slices.Clone(typed.Tasks)
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil {
				th.tasks = tasks
				if len(tasks) > 0 {
					if msg := threadMessageByID(th, messageID); msg != nil {
						msg.completeActivity()
					}
				}
				a.engineContinueQueuedTasks(th)
				a.markChat()
			}
		})
	case harness.SessionBound:
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil {
				a.renderThreadFromEngine(threadID)
				bumpSig(th.terminalRev)
				bumpSig(th.sessionRev)
				a.markChat()
			}
		})
	case harness.InteractionRequested:
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil {
				th.touchActivity()
				a.markChat()
			}
		})
	}
}

func lastThreadMessage(th *Thread) *Message {
	if th == nil {
		return nil
	}
	var last *Message
	for _, msg := range th.Messages {
		if msg != nil {
			last = msg
		}
	}
	return last
}

func threadMessageByID(th *Thread, messageID string) *Message {
	if th == nil || messageID == "" {
		return nil
	}
	for _, msg := range th.Messages {
		if msg != nil && msg.ID == messageID {
			return msg
		}
	}
	return nil
}
