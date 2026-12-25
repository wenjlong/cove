package coveui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/git"
	"cove/internal/i18n"
)

func (a *App) prepareEngineTurn(ctx context.Context, threadID string, req *agent.RunRequest) func() {
	if a == nil || req == nil {
		return nil
	}
	var (
		terminalDone  <-chan struct{}
		wtPath        string
		baseBranch    string
		hasGitDiffs   bool
		isMultiRepo   bool
		multiSubRepos []string
		isDemo        bool
		startedAt     = time.Now()
		prompt        = req.Prompt
	)
	// Prefer the canonical raw user prompt so hidden handoff context never
	// leaks into the desktop terminal log.
	if canonical, err := a.workspaceReader().ThreadByID(threadID); err == nil {
		for i := len(canonical.Messages) - 1; i >= 0; i-- {
			if m := canonical.Messages[i]; m.Role == "user" && strings.TrimSpace(m.Text) != "" {
				prompt = m.Text
				break
			}
		}
	}
	_ = a.runOnUISync(ctx, true, func() {
		th := a.engineCallbackThread(threadID)
		if th == nil {
			return
		}
		isDemo = th.IsDemo
		cacheGeneration := th.cacheGeneration
		terminalDone = th.closeAgentTUI()
		th.AgentTermCmd = ""
		th.AgentTermErr = ""
		th.cancelPendingTUISync()
		th.StartedAt = startedAt
		th.syncEphemeralSidecar()
		th.lastActivity = startedAt
		th.resumeOnQuota = false
		logPrompt := prompt
		if logPrompt == "" {
			for i := len(th.Messages) - 1; i >= 0; i-- {
				if m := th.Messages[i]; m != nil && m.IsUser && strings.TrimSpace(m.Text) != "" {
					logPrompt = m.Text
					break
				}
			}
		}
		th.pendingGoal = th.goalControlKey(logPrompt)
		wtPath = a.effectiveWorkDir(th)
		baseBranch = th.BaseBranch
		hasGitDiffs = a.threadHasGitDiffs(th)
		isMultiRepo, multiSubRepos = a.threadMultiSubRepos(th)
		th.TerminalLogs = append(th.TerminalLogs, fmt.Sprintf("$ %s %q", agent.BinaryName(req.Provider), logPrompt))
		th.syncEphemeralSidecar()
		// Only TUI close rotates the warm-worker generation; expose that side
		// effect to the Engine before it rebuilds the outgoing request.
		if th.cacheGeneration != cacheGeneration && !th.IsDemo {
			a.workspaceMutator().SetThreadCacheGeneration(threadID, th.cacheGeneration)
		}
	})
	if terminalDone != nil {
		select {
		case <-terminalDone:
		case <-ctx.Done():
			return nil
		}
	}
	baseline := turnDiffBaseline{StartedAt: startedAt}
	if !isDemo && hasGitDiffs && wtPath != "" {
		if acquireDiffWorker(ctx) == nil {
			if isMultiRepo {
				if changes, err := git.MultiRepoStatusAndDiffs(ctx, wtPath, multiSubRepos); err == nil {
					baseline.Snap = fileChangesSnapshot(changes)
					baseline.Valid = true
				}
			} else {
				baseline.Head = git.HeadSHA(ctx, wtPath)
				baseline.ReflogCount = git.HeadReflogCount(ctx, wtPath)
				if changes, err := git.StatusAndDiffs(ctx, wtPath, baseBranch); err == nil {
					baseline.Snap = fileChangesSnapshot(changes)
					baseline.Valid = true
				}
			}
			releaseDiffWorker()
		}
	}
	return func() {
		if isDemo || !hasGitDiffs {
			return
		}
		// Resolve the completed assistant message synchronously before a queued
		// follow-up can append new messages; the UI callback may run after it.
		msgID := ""
		if canonical, err := a.workspaceReader().ThreadByID(threadID); err == nil {
			for i := len(canonical.Messages) - 1; i >= 0; i-- {
				if canonical.Messages[i].Role == "assistant" {
					msgID = canonical.Messages[i].ID
					break
				}
			}
		}
		a.postOnUI(func() {
			if th := a.threadByID(threadID); th != nil && !th.IsDemo {
				msg := threadMessageByID(th, msgID)
				if msg == nil && len(th.Messages) > 0 {
					msg = th.Messages[len(th.Messages)-1]
				}
				a.refreshThreadDiffsWithBaselineAsync(th, msg, baseline, false)
			}
		})
	}
}

func (a *App) onEngineTurnStart(threadID, _ string, req agent.RunRequest) {
	if a == nil {
		return
	}
	a.postOnUI(func() {
		a.renderThreadFromEngine(threadID)
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		// TUI tray sync: the tray was closed before the turn by BeforeTurn;
		// keep stale command/error sidecars and running status aligned.
		th.AgentTermCmd = ""
		th.AgentTermErr = ""
		th.syncEphemeralSidecar()
		if th.StartedAt.IsZero() {
			th.StartedAt = time.Now()
		}
		th.touchActivity()
		if th.pendingGoal == "" {
			th.pendingGoal = th.goalControlKey(req.Prompt)
		}
		a.markChat()
		a.markSidebar()
	})
}

func (a *App) onEngineTurnFinish(threadID, messageID string, outcome agent.TurnOutcome) {
	if a == nil {
		return
	}
	a.postOnUI(func() {
		if th := a.threadByID(threadID); th != nil && !th.IsDemo {
			th.finishGoalTurn()
		}
		a.renderThreadFromEngine(threadID)
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		msg := threadMessageByID(th, messageID)
		if msg == nil && len(th.Messages) > 0 {
			msg = th.Messages[len(th.Messages)-1]
		}
		if msg != nil {
			if outcome != "" {
				msg.outcome = outcome
			}
			msg.finishStream()
			if !th.StartedAt.IsZero() && msg.WorkDuration == "" {
				sec := max(1, int(time.Since(th.StartedAt).Seconds()))
				if sec >= 60 {
					msg.WorkDuration = fmt.Sprintf("%dm %ds", sec/60, sec%60)
				} else {
					msg.WorkDuration = fmt.Sprintf("%ds", sec)
				}
			}
			if msg.outcome != agent.TurnFailed {
				msg.handoff = nil
			}
			if len(msg.PlanSteps) > 0 {
				allDone := true
				for _, st := range msg.PlanSteps {
					if st.Status != "done" && st.Status != "skipped" {
						allDone = false
						break
					}
				}
				if allDone {
					msg.PlanOpen = false
				}
			}
		}
		locale := a.currentLocaleTag()
		switch outcome {
		case agent.TurnCancelled:
			th.appendTerminalLog("■ " + i18n.T(locale, "reply.turnCancelled"))
		case agent.TurnFailed:
			th.appendTerminalLog("✕ " + i18n.T(locale, "reply.turnFailed"))
		case agent.TurnInterrupted:
			th.appendTerminalLog("■ " + i18n.T(locale, "reply.turnInterrupted"))
		default:
			th.appendTerminalLog("✓ " + i18n.Tf(locale, "toast.agentFinished", map[string]any{
				"model": th.ModelLabel, "title": th.displayTitle(),
			}))
		}
		a.markChat()
		a.markSidebar()
	})
}

func (a *App) onEnginePlan(threadID, messageID string, steps []core.PlanStep) {
	if a == nil {
		return
	}
	plan := make([]PlanStep, len(steps))
	for i, step := range steps {
		plan[i] = PlanStep{Title: step.Title, Status: step.Status}
	}
	a.postOnUI(func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		msg := threadMessageByID(th, messageID)
		if msg == nil {
			a.renderThreadFromEngine(threadID)
			th = a.threadByID(threadID)
			if th == nil || th.IsDemo {
				return
			}
			msg = threadMessageByID(th, messageID)
		}
		if msg != nil {
			if len(plan) > 0 && !msg.planSeen {
				msg.PlanOpen = true
			}
			if len(plan) > 0 {
				msg.planSeen = true
			}
			msg.PlanSteps = slices.Clone(plan)
		}
		a.markChat()
	})
}

func (a *App) onEngineBackgroundTasks(threadID string, tasks []agent.BackgroundTask) {
	if a == nil {
		return
	}
	next := slices.Clone(tasks)
	a.postOnUI(func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		th.tasks = slices.Clone(next)
		a.engineContinueQueuedTasks(th)
		a.markChat()
		a.markSidebar()
	})
}

func (a *App) onEngineGoal(threadID, _ string, goal *agent.Goal, errText string) {
	if a == nil {
		return
	}
	var next *agent.Goal
	if goal != nil {
		g := *goal
		next = &g
	}
	a.postOnUI(func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		prev := th.goal
		a.renderThreadFromEngine(threadID)
		th = a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		same := prev != nil && next != nil && prev.ID == next.ID && prev.Objective == next.Objective
		th.goalAt = time.Now()
		th.goalUnsupported = errText != ""
		if !same {
			th.pendingGoal = ""
			th.resumeOnQuota = false
		}
		bumpSig(th.goalRev)
		a.markChat()
		a.markSidebar()
	})
}

func (a *App) onEngineToolFinished(threadID, messageID string, tool core.ToolCall) {
	if a == nil {
		return
	}
	command, output, meta, failed := tool.Command, tool.Output, tool.DurationText, tool.Failed
	a.postOnUI(func() {
		th := a.threadByID(threadID)
		if th == nil || th.IsDemo {
			return
		}
		msg := threadMessageByID(th, messageID)
		if msg == nil {
			a.renderThreadFromEngine(threadID)
			th = a.threadByID(threadID)
			if th == nil || th.IsDemo {
				return
			}
			msg = threadMessageByID(th, messageID)
		}
		if msg == nil || failed || meta == "denied" || meta == "stopped" {
			return
		}
		if pr := extractCreatedPR(command, output); pr != nil {
			if a.setMessageCreatedPRCanonical(th, msg, pr) {
				if cur := threadMessageByID(th, msg.ID); cur != nil {
					msg = cur
				}
				if a.canSyncSignals() {
					bumpSig(th.sessionRev)
				}
			}
			a.watchCI(th, msg, pr, "", "")
		} else if r := a.repoByID(th.RepoID); r != nil {
			if branch, oid := pushedBranch(command, output, r.RemoteSlug); branch != "" {
				a.watchCI(th, msg, nil, branch, oid)
			}
		}
	})
}

func (a *App) handleEngineHookFallback(ev agent.HookEvent) bool {
	if a == nil {
		return false
	}
	a.handleHookEvent(ev)
	return true
}

func (a *App) steerQueuedMessageForEngine(ctx context.Context, threadID, messageID string) bool {
	if a == nil {
		return false
	}
	var steered bool
	err := a.runOnUISync(ctx, true, func() {
		th := a.engineCallbackThread(threadID)
		if th == nil || th.IsDemo {
			return
		}
		idx := slices.IndexFunc(th.Queue, func(msg QueuedMessage) bool { return msg.ID == messageID })
		if idx < 0 {
			return
		}
		steered = a.steerQueuedMessage(nil, nil, th, idx)
	})
	return err == nil && steered
}

func (a *App) onEngineDiffChanges(threadID string, changes []git.FileChange) {
	if a == nil {
		return
	}
	uiFiles := buildDiffFiles(changes)
	_ = a.runOnUISync(context.Background(), true, func() {
		if th := a.engineCallbackThread(threadID); th != nil && !th.IsDemo {
			th.Files = uiFiles
			th.syncEphemeralSidecar()
			a.markSidebar()
			a.markDiff()
		}
	})
}

func throttleDiffWorkerForEngine(ctx context.Context) (func(), error) {
	if err := acquireDiffWorker(ctx); err != nil {
		return nil, err
	}
	return releaseDiffWorker, nil
}
