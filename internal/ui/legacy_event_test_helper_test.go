package coveui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/core"
	"cove/internal/i18n"
)

// applyAgentEventView updates a transient thread view from one agent event.
// Production turns receive canonical Engine updates and re-render; this view
// projection remains for stream-level UI fixtures.
func (a *App) applyAgentEventView(th *Thread, msg *Message, ev agent.Event, baseline turnDiffBaseline) {
	// A follow-up moves runningMessage, but live task events still belong
	// to the original reply. Route before syncing that reply's signals.
	if th != nil && (ev.Kind == agent.EventToolUpdate || ev.Kind == agent.EventToolEnd) {
		for _, task := range th.tasks {
			if matchesTask(ev.ToolID, task) {
				if owner, _ := th.taskTool(task, ev.ToolID); owner != nil {
					msg = owner
				}
				break
			}
		}
	}
	if ev.Kind == agent.EventGoal {
		a.applyGoalReport(th, msg, ev)
		return
	}
	// Claude repeats the session ID on each chunk. A pending fork still
	// needs the acknowledgement even when the ID happens to be unchanged.
	if ev.Kind == agent.EventSession && ev.SessionID == th.SessionID && !th.ForkPending {
		return
	}
	defer func() {
		a.syncAgentEvent(th, msg, ev.Kind)
	}()
	wasMonitoring := th.monitoringTasks()
	if !th.StartedAt.IsZero() {
		th.Elapsed = formatRunningElapsed(time.Since(th.StartedAt))
	}

	if msg.retry != nil {
		switch ev.Kind {
		case agent.EventText, agent.EventThinking, agent.EventToolStart, agent.EventTurnCompleted:
			// Pi may stream a partial response before auto_retry_end reports failure.
			if msg.retryNeedsResult {
				break
			}
			a.settleRetry(msg, a.t("chat.retryRecovered"), false)
			if a.canSyncSignals() {
				bumpSig(msg.activityRev)
			}
		case agent.EventError:
			a.settleRetry(msg, ev.Err, true)
		}
	}
	switch ev.Kind {
	case agent.EventSession:
		// Keep a failed fork pending for the next attempt.
		if ev.SessionID != "" {
			msg.handoff = nil
			a.setThreadSession(th, ev.SessionID)
		}

	case agent.EventSessionConfig:
		if ev.SessionConfig != nil && ev.SessionID == th.SessionID {
			a.applySessionConfig(th, msg, ev.SessionConfig)
		}

	case agent.EventThinking:
		a.applyThinking(th, msg, ev)

	case agent.EventText:
		msg.applyText(ev)

	case agent.EventToolStart, agent.EventToolUpdate, agent.EventToolEnd:
		var target *ToolCallItem
		if msg.Tools != nil {
			for i := len(msg.Tools.Items) - 1; i >= 0; i-- {
				it := msg.Tools.Items[i]
				if (ev.ToolID != "" && it.ID == ev.ToolID) ||
					(ev.ToolID == "" && ev.Kind != agent.EventToolStart && it.Running) {
					target = it
					break
				}
			}
		}
		if target == nil {
			if ev.Kind == agent.EventToolUpdate && ev.ToolKind != "subagent" {
				return
			}
			// Some providers emit a file change only when it completes.
			if msg.Tools == nil {
				msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: true}
			}
			target = &ToolCallItem{
				ID:       ev.ToolID,
				ParentID: ev.ToolParentID,
				Kind:     ev.ToolKind,
				Label:    i18n.T(a.currentLocaleTag(), "chat.toolCall"),
				Meta:     "running",
				Running:  true,
				blockID:  ev.BlockID,
			}
			if target.ID == "" {
				target.ID = a.nextID("tc")
			}
			if target.Kind == "" {
				target.Kind = "file"
			}
			msg.appendActivity(target)
		}
		if ev.ToolKind != "" {
			target.Kind = ev.ToolKind
		}
		if ev.ToolAction != "" {
			target.Action = ev.ToolAction
		}
		if ev.ToolTarget != "" {
			target.Target = ev.ToolTarget
		}
		if ev.ToolSummary != "" {
			target.Summary = ev.ToolSummary
		}
		if ev.ToolCommand != "" {
			target.command = ev.ToolCommand
		}
		if ev.ToolLabel != "" {
			target.Label = ev.ToolLabel
		}
		if ev.ToolHookName != "" {
			target.HookName = ev.ToolHookName
		}
		if ev.ToolParentID != "" {
			target.ParentID = ev.ToolParentID
		}
		if ev.ToolDetail != "" || ev.ToolImages != nil {
			target.Detail = ev.ToolDetail
			target.fullOutput = ev.ToolFullOutput
		}
		if ev.ToolImages != nil {
			target.Images = ev.ToolImages
		}
		if target.Kind == "subagent" && ev.ToolDetail != "" {
			if ev.Kind == agent.EventToolUpdate {
				target.workerText = ev.ToolDetail
			}
			if ev.Kind == agent.EventToolEnd && target.workerText != "" && !strings.Contains(ev.ToolDetail, target.workerText) {
				target.Detail = agent.WorkerPreview(target.workerText + "\n\n" + ev.ToolDetail)
			}
		}
		if ev.Kind == agent.EventToolUpdate && ev.ToolMeta != "" && target.Running {
			target.Meta = ev.ToolMeta
		}
		if ev.Kind == agent.EventToolEnd {
			target.Running = false
			target.Failed = ev.ToolError || (ev.ToolExitCode != nil && *ev.ToolExitCode != 0)
			target.Meta = ev.ToolMeta
			if target.Meta == "" {
				target.Meta = "done"
			}
			if ev.ToolExitCode != nil {
				code := *ev.ToolExitCode
				target.ExitCode = &code
			}
			if !target.Failed && target.Meta != "denied" && target.Meta != "stopped" {
				if pr := extractCreatedPR(target.command, ev.ToolDetail); pr != nil {
					// A reply can create several PRs. Keep its most recent creation.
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
					if branch, oid := pushedBranch(target.command, ev.ToolDetail, r.RemoteSlug); branch != "" {
						a.watchCI(th, msg, nil, branch, oid)
					}
				}
			}
		}
		updateToolGroupLabel(msg.Tools)

	case agent.EventToolDiscard:
		if msg.Tools != nil {
			msg.Tools.Items = slices.DeleteFunc(msg.Tools.Items, func(item *ToolCallItem) bool { return item.ID == ev.ToolID })
			updateToolGroupLabel(msg.Tools)
		}

	case agent.EventPlan:
		if len(ev.PlanSteps) > 0 {
			steps := make([]PlanStep, len(ev.PlanSteps))
			for i, s := range ev.PlanSteps {
				steps[i] = PlanStep{Title: s.Title, Status: s.Status}
			}
			if len(msg.PlanSteps) == 0 {
				msg.PlanOpen = true
			}
			msg.PlanSteps = steps
		}

	case agent.EventQuestions:
		th.touchActivity()
		if len(ev.Questions) > 0 {
			card := newQuestionCardState(ev.Questions, true)
			card.QuestionID = ev.QuestionID
			card.toolID = ev.ToolID
			card.offset = len(msg.Text)
			if msg.Tools != nil {
				card.toolIndex = len(msg.Tools.Items)
			}
			if ev.AsyncQuestionID != "" {
				card.ID = "async-" + ev.AsyncQuestionID
				card.ReplyAsMessage = true
				if ev.Text != "" && strings.HasSuffix(msg.Text, ev.Text) {
					card.SourceText = ev.Text
					card.SourceEnd = len(msg.Text)
				}
				msg.LiveQuestions = append(msg.LiveQuestions, card)
			} else if ev.QuestionRequest != nil {
				card.ID = a.nextID("q")
				card.Responder = ev.QuestionRequest
				msg.LiveQuestions = append(msg.LiveQuestions, card)
			} else {
				msg.Questions = card
			}
			if card.ReplyAsMessage || card.blocking(msg) {
				a.notifyThreadQuestion(th, msg, card)
			}
			a.markThreadUnreadAuto(th, true, false)
		} else {
			if ev.QuestionRequest != nil {
				// Decline an empty-question responder instead of dropping it
				// silently so the provider RPC never hangs waiting for a reply.
				ev.QuestionRequest.Reply(nil)
			}
			for _, card := range msg.LiveQuestions {
				if card.Responder != nil && !card.Responder.Pending() && !card.Submitted {
					a.applyQuestionDecision(th, card, nil, true)
				}
			}
		}
		// Set the state before syncAgentEvent publishes the sidebar signal.
		refreshLegacyEventStatus(th)

	case agent.EventUsage:
		if ev.Usage != nil {
			ctxUsed := ev.Usage.ContextUsed
			ctxWin := ev.Usage.ContextWindow
			if ctxWin == 0 && th.Provider == ProviderCodeBuddy && th.ContextOptions != nil {
				ctxWin = th.ContextWindow
			}
			if msg.Usage != nil {
				if ctxUsed == 0 {
					ctxUsed = msg.Usage.ContextUsed
				}
				if ctxWin == 0 {
					ctxWin = msg.Usage.ContextWindow
				}
			}
			msg.Usage = &MessageUsage{
				InputTokens:    ev.Usage.InputTokens,
				OutputTokens:   ev.Usage.OutputTokens,
				CachedTokens:   ev.Usage.CachedTokens,
				ThinkingTokens: ev.Usage.ThinkingTokens,
				TotalTokens:    ev.Usage.TotalTokens,
				ContextUsed:    ctxUsed,
				ContextWindow:  ctxWin,
				CostUSD:        ev.Usage.CostUSD,
			}
			if ctxUsed > 0 {
				th.ContextUsed = ctxUsed
			}
			if ctxWin > 0 {
				th.ContextWindow = ctxWin
			}
		}

	case agent.EventCommands:
		// A reported empty list differs from a session that has not reported yet.
		th.AvailableCommands = append([]agent.SlashCommand{}, ev.Commands...)
		if th.supportsGoal() {
			th.goalFallback = ""
		} else {
			a.discardGoalControls(th, true)
		}

	case agent.EventSessionInfo:
		if title := ev.TitleForSession(th.SessionID); title != "" && title != th.Title {
			if updated, ok := a.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
				return ws.SetThreadGeneratedTitle(context.Background(), th.ID, title)
			}); ok {
				applyThreadGeneratedTitleView(th, updated)
				if a.engineBackedThread(th) {
					a.savePreferences()
				}
				if th.CustomTitle == "" {
					// Session bindings update the labels without replacing a pressed tab.
					if a.CommandPalette.Open {
						a.markOverlays()
					}
				}
			}
		}

	case agent.EventSuggestions:
		if len(ev.Suggestions) > 0 {
			msg.Suggestions = append([]string(nil), ev.Suggestions...)
		}

	case agent.EventGoalFallback:
		th.goalFallback = ev.Text
		msg.outcome = agent.TurnFailed
		msg.lastError = a.t("goal.tuiOnly")
		msg.Text = msg.lastError
		msg.syncSignals()
	case agent.EventStatus:
		if ev.StatusKey != "" {
			// An explicit Codex action can echo the transition already recorded
			// from the goal notification. Keep the objective-bearing entry.
			if strings.HasPrefix(ev.StatusKey, "goal.") && msg.Tools != nil && len(msg.Tools.Items) > 0 {
				last := msg.Tools.Items[len(msg.Tools.Items)-1]
				if last.Kind == "status" && last.Label == a.t(ev.StatusKey) {
					return
				}
			}
			a.updateStatus(msg, ev)
			return
		}
		a.appendAgentStatus(msg, ev.Text)

	case agent.EventApproval:
		th.Status = StatusWaiting
		th.touchActivity()
		var params []ApprovalParam
		for _, p := range ev.ApprovalParams {
			params = append(params, ApprovalParam{Key: p.Key, Value: p.Value})
		}
		msg.Approvals = append(msg.Approvals, &ApprovalCard{
			ID:             a.nextID("ap"),
			HookApprovalID: ev.ApprovalID,
			ToolID:         ev.ToolID,
			Risk:           ev.ApprovalRisk,
			Headline:       ev.ApprovalHeadline,
			Note:           ev.ApprovalNote,
			Params:         params,
			Options:        ev.ApprovalOptions,
			State:          ApprovalPending,
		})
		a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.hookWaiting", map[string]any{"title": th.displayTitle()})
		if a.NotifyApproval {
			a.notifyThreadApproval(th, ev.ApprovalID, ev.ApprovalHeadline, ev.ApprovalNote, params)
		}
		a.markThreadUnreadAuto(th, true, false)

	case agent.EventLog:
		if ev.Text != "" {
			th.TerminalLogs = append(th.TerminalLogs, ev.Text)
			if len(th.TerminalLogs) > 300 {
				th.TerminalLogs = th.TerminalLogs[len(th.TerminalLogs)-300:]
			}
		}

	case agent.EventError:
		if ev.Outcome == agent.TurnInterrupted {
			if msg.outcome == "" {
				msg.outcome = agent.TurnInterrupted
			}
		} else {
			msg.outcome = agent.TurnFailed
		}
		if ev.Err != "" {
			msg.lastError = ev.Err
			if msg.Text != "" {
				msg.Text += "\n\n"
			}
			msg.Text += i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": ev.Err})
			th.TerminalLogs = append(th.TerminalLogs, "✕ "+ev.Err)
			a.pendingToast = i18n.Tf(a.currentLocaleTag(), "toast.agentError", map[string]any{"err": ev.Err})
		}

	case agent.EventBackgroundTasks:
		th.updateTasks(msg, ev.Tasks)
	case agent.EventTurnCompleted:
		msg.completeActivity()
		a.invalidateLocalImageChecks()

	case agent.EventDone:
		th.tasks = nil
		a.invalidateLocalImageChecks()
		if msg.outcome == "" {
			msg.outcome = ev.Outcome
		}
		if msg.outcome != agent.TurnFailed {
			msg.handoff = nil
		}
		msg.finishStream()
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
		if !th.StartedAt.IsZero() && msg.WorkDuration == "" {
			sec := max(1, int(time.Since(th.StartedAt).Seconds()))
			if sec >= 60 {
				msg.WorkDuration = fmt.Sprintf("%dm %ds", sec/60, sec%60)
			} else {
				msg.WorkDuration = fmt.Sprintf("%ds", sec)
			}
		}
		th.finishGoalTurn()
		th.RunHandle = nil
		th.runningMessage = nil
		th.Status = StatusReady
		if th.pendingApproval() != nil {
			th.Status = StatusWaiting
		}
		th.touchActivity()
		locale := a.currentLocaleTag()
		var interruptedReason string
		switch msg.outcome {
		case agent.TurnFailed:
			th.TerminalLogs = append(th.TerminalLogs, "✕ "+i18n.T(locale, "reply.turnFailed"))
		case agent.TurnCancelled, agent.TurnInterrupted:
			key := "reply.turnCancelled"
			if msg.outcome == agent.TurnInterrupted {
				key = "reply.turnInterrupted"
			}
			switch ev.Text {
			case "max_tokens":
				key = "reply.turnTokenLimit"
			case "max_turn_requests":
				key = "reply.turnRequestLimit"
			case "refusal":
				key = "reply.turnRefused"
			}
			status := i18n.T(locale, key)
			interruptedReason = status
			th.TerminalLogs = append(th.TerminalLogs, "■ "+status)
			a.appendAgentStatus(msg, status)
		default:
			th.TerminalLogs = append(th.TerminalLogs, "✓ "+i18n.Tf(locale, "toast.agentFinished", map[string]any{
				"model": th.ModelLabel, "title": th.displayTitle(),
			}))
		}
		// A queued follow-up keeps the session running until its final turn settles.
		// Explicitly cancelled turns should not trigger a new unread indicator.
		if msg.outcome != agent.TurnCancelled &&
			(len(th.Queue) == 0 || msg.outcome != "" || th.pendingApproval() != nil) {
			a.markThreadUnreadAuto(th, false, false)
		}
		if a.engineBackedThread(th) {
			a.savePreferences()
			if a.threadHasGitDiffs(th) {
				a.refreshThreadDiffsWithBaselineAsync(th, msg, baseline, false)
			}
		}
		if len(th.Queue) > 0 && msg.outcome == "" && th.pendingApproval() == nil {
			next := th.Queue[0]
			if a.engineRemoveQueuedMessage(th, next.ID) {
				a.dispatchQueuedMessage(nil, th, next)
				return
			}
		}
		// Tool updates and Markdown choices only become interactive after streaming.
		// The transcript resolver also filters out echoes of live questions.
		var question *QuestionCardState
		if msg.outcome == "" {
			_, question = pendingTextQuestion(msg, th)
			if question != nil {
				a.notifyThreadQuestion(th, msg, question)
			}
		}
		if a.NotifyComplete && (question == nil || !a.NotifyApproval) {
			switch msg.outcome {
			case "":
				a.notifyThreadCompleted(th, msg)
			case agent.TurnFailed:
				a.notifyThreadFailed(th, msg, msg.lastError)
			case agent.TurnInterrupted:
				a.notifyThreadInterrupted(th, msg, interruptedReason)
			}
		}
	}
	// Claude may announce tasks before turn completion, Codex after it.
	// Drain exactly one queued prompt when both signals have arrived.
	if !wasMonitoring && th.monitoringTasks() && len(th.Queue) > 0 && msg.outcome == "" {
		next := th.Queue[0]
		if a.continueWithTasks(nil, th, next) && a.engineThread(th) == nil {
			a.engineRemoveQueuedMessage(th, next.ID)
		}
	}
}

// refreshLegacyEventStatus mirrors the old stream-fixture status derivation so
// legacy event tests remain deterministic until issue #48 migrates them.
func refreshLegacyEventStatus(t *Thread) {
	prev := t.Status
	for _, m := range t.Messages {
		if m.pendingApproval() != nil || m.hasPendingQuestionRPC() {
			t.Status = StatusWaiting
			if prev != StatusWaiting {
				t.touchActivity()
			}
			return
		}
	}
	if busy, _ := threadActiveRun(t); busy {
		t.Status = StatusRunning
	} else {
		t.Status = StatusReady
	}
}
