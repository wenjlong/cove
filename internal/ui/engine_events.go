package coveui

import (
	"context"
	"slices"
	"strings"

	"cove/internal/agent"
	"cove/internal/core"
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
	if a == nil || a.suppressEngineEcho.Load() {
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
		var deletedIDs []string
		if p, ok := ev.Payload.(map[string]any); ok {
			if ids, ok := p["deleted_thread_ids"].([]string); ok {
				deletedIDs = slices.Clone(ids)
			} else if id, ok := p["deleted_thread_id"].(string); ok && id != "" {
				deletedIDs = []string{id}
			}
		}
		a.postOnUI(func() {
			if len(deletedIDs) > 0 {
				a.removeRenderedThreads(deletedIDs)
			}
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
				th := a.threadByID(ap.ThreadID)
				a.renderThreadFromEngine(ap.ThreadID)
				th = a.threadByID(ap.ThreadID)
				if th != nil && !th.IsDemo {
					renderEngineApprovalRequested(th, ap)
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
				if th := a.threadByID(ap.ThreadID); th != nil && !th.IsDemo {
					if renderEngineApprovalResolved(th, ap) {
						a.persistResolvedApprovalHistory(th)
					}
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
	case "question.resolved":
		tid := engineEventThreadID(ev.Payload)
		a.postOnUI(func() {
			if tid != "" {
				a.renderThreadFromEngine(tid)
				if th := a.threadByID(tid); th != nil && !th.IsDemo {
					a.markLegacyEngineQuestionsResolved(th)
					th.refreshRequestStatus()
				}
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
	case "thread.deleted":
		a.postOnUI(func() {
			a.reconcileWorkspaceInvalidation(true)
			a.markSidebar()
			a.markTabs()
			a.markChat()
		})
	case "thread.updated", "thread.status", "thread.finished", "thread.error", "thread.queue",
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

func (a *App) onEngineAgentEvent(threadID, messageID string, ev agent.Event) {
	if a == nil {
		return
	}
	switch ev.Kind {
	case agent.EventLog:
		line := strings.TrimSpace(ev.Text)
		if line == "" {
			return
		}
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				th.appendTerminalLog(line)
				a.markChat()
			}
		})
	case agent.EventBackgroundTasks:
		tasks := slices.Clone(ev.Tasks)
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				th.tasks = tasks
				a.engineContinueQueuedTasks(th)
				a.markChat()
			}
		})
	case agent.EventSession:
		sessionID := strings.TrimSpace(ev.SessionID)
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				a.renderThreadFromEngine(threadID)
				if sessionID != "" {
					th.SessionID = sessionID
				}
				bumpSig(th.terminalRev)
				bumpSig(th.sessionRev)
				a.markChat()
			}
		})
	case agent.EventTurnCompleted:
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				if msg := threadMessageByID(th, messageID); msg != nil {
					msg.completeActivity()
				}
				a.invalidateLocalImageChecks()
				a.engineContinueQueuedTasks(th)
				a.markChat()
			}
		})
	case agent.EventError:
		errText := strings.TrimSpace(ev.Err)
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				msg := threadMessageByID(th, messageID)
				if msg == nil && len(th.Messages) > 0 {
					msg = th.Messages[len(th.Messages)-1]
				}
				if msg != nil {
					if ev.Outcome == agent.TurnInterrupted {
						if msg.outcome == "" {
							msg.outcome = agent.TurnInterrupted
						}
					} else {
						msg.outcome = agent.TurnFailed
					}
					if errText != "" {
						msg.lastError = errText
						th.appendTerminalLog("✕ " + errText)
						a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": errText})
					}
				}
				a.markChat()
			}
		})
	case agent.EventDone:
		outcome := ev.Outcome
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				if msg := threadMessageByID(th, messageID); msg != nil {
					if msg.outcome == "" {
						msg.outcome = outcome
					}
				}
				a.markChat()
			}
		})
	case agent.EventApproval:
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				th.touchActivity()
				a.markChat()
			}
		})
	case agent.EventQuestions:
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				th.touchActivity()
				a.markChat()
			}
		})
	}
}

// markLegacyEngineQuestionsResolved handles UI-built question cards that were
// mirrored into Engine before the first Engine projection assigned IDs.
func (a *App) markLegacyEngineQuestionsResolved(th *Thread) {
	if a == nil || th == nil {
		return
	}
	canonical, err := a.workspaceReader().ThreadByID(th.ID)
	if err != nil {
		return
	}
	pending := make(map[string]bool)
	for _, m := range canonical.Messages {
		for _, q := range m.Questions {
			pending[q.ID] = true
		}
	}
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		for _, card := range m.questionCards() {
			if card == nil || card.engineQuestionID != "" || card.Submitted || card.Skipped {
				continue
			}
			if !pending[questionCardID(m, card)] && !pending[card.QuestionID] {
				if card.ReplyAsMessage || card.Responder != nil && !card.Responder.Pending() {
					card.Submitted = true
				}
			}
		}
	}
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
