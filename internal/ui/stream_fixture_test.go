package coveui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"cove/internal/agent"
	"cove/internal/config"
	"cove/internal/core"
	"cove/internal/i18n"
)

// applyStreamFixtureEvent updates a transient thread view from one agent event
// for UI-only stream rendering fixtures. Production turns receive canonical
// Engine updates and re-render through the workspace seam.
func (a *App) applyStreamFixtureEvent(th *Thread, msg *Message, ev agent.Event, baseline turnDiffBaseline) {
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
		refreshStreamFixtureStatus(th)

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
		if title := fixtureTitleForSession(ev, th.SessionID); title != "" && title != th.Title {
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

// refreshStreamFixtureStatus mirrors the stream-fixture status derivation for
// UI-only event rendering fixtures.
func refreshStreamFixtureStatus(t *Thread) {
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

func fixtureTitleForSession(ev agent.Event, sessionID string) string {
	if ev.SessionID != "" && sessionID != "" && ev.SessionID != sessionID {
		return ""
	}
	s := strings.TrimSpace(strings.Join(strings.Fields(ev.SessionTitle), " "))
	if r := []rune(s); len(r) > 48 {
		return string(r[:48]) + "…"
	}
	return s
}

func (m *Message) applyText(ev agent.Event) {
	var items []*ToolCallItem
	if m.Tools != nil {
		items = m.Tools.Items
	}
	m.Text = m.stream.ApplyTextDelta(m.Text, ev.TextID, ev.BlockID, ev.Text, ev.ReplaceBlock, len(items), func(i int) (string, string, *int) {
		return items[i].Kind, items[i].afterBlock, &items[i].textOffset
	})
}

func (a *App) applyThinking(th *Thread, msg *Message, ev agent.Event) bool {
	itemCount := func() int {
		if msg.Tools == nil {
			return 0
		}
		return len(msg.Tools.Items)
	}
	changed := msg.stream.ApplyReasoningDelta(len(msg.Text), ev.BlockID, ev.Text, ev.ReplaceBlock, agent.ReasoningOps{
		Count: itemCount,
		Item: func(i int) agent.ReasoningItem {
			it := msg.Tools.Items[i]
			return agent.ReasoningItem{
				IsReasoning: it.Kind == "reasoning",
				BlockID:     it.blockID,
				Text:        it.Detail,
				TextOffset:  it.textOffset,
			}
		},
		Set:    func(i int, text string) { msg.Tools.Items[i].Detail = text },
		Delete: func(i int) { msg.Tools.Items = slices.Delete(msg.Tools.Items, i, i+1) },
		Insert: func(insertAt int, blockID, afterBlock string, textOffset int, text string) {
			if msg.Tools == nil {
				msg.Tools = &ToolCallGroup{ID: a.nextID("tg"), Open: msg.ThinkingLive}
			}
			msg.timelineRecorded = true
			id := blockID
			label := ""
			if id == "" {
				id = a.nextID("rs")
				label = "Reasoning"
			}
			msg.Tools.Items = slices.Insert(msg.Tools.Items, insertAt, &ToolCallItem{
				ID:         id,
				Kind:       "reasoning",
				Label:      label,
				Detail:     text,
				blockID:    blockID,
				afterBlock: afterBlock,
				textOffset: textOffset,
			})
		},
	})
	if !changed {
		return false
	}
	if msg.Reasoning == nil {
		msg.Reasoning = &ReasoningBlock{ID: a.nextID("rs"), Duration: "1s"}
	}
	msg.Reasoning.Steps = msg.Reasoning.Steps[:0]
	if msg.Tools != nil {
		for _, item := range msg.Tools.Items {
			if item.Kind == "reasoning" {
				msg.Reasoning.Steps = append(msg.Reasoning.Steps, item.Detail)
			}
		}
	}
	if len(msg.Reasoning.Steps) == 0 {
		msg.Reasoning = nil
	} else if !th.StartedAt.IsZero() {
		msg.Reasoning.Duration = fmt.Sprintf("%ds", max(1, int(time.Since(th.StartedAt).Seconds())))
	}
	return true
}

func (a *App) updateStatus(m *Message, ev agent.Event) {
	label := a.tf(ev.StatusKey, ev.StatusArgs)
	switch ev.StatusKey {
	case "pi.status.retry", "chat.retrying", "chat.rateRetry", "chat.retryDelay":
		if m.retry == nil {
			a.addStatusItem(m, label, ev.ToolDetail)
			m.retry = m.Tools.Items[len(m.Tools.Items)-1]
		}
		m.retry.Label, m.retry.Detail, m.retry.Running = label, ev.ToolDetail, true
		m.retryNeedsResult = ev.StatusKey == "pi.status.retry"
		updateToolGroupLabel(m.Tools)
	case "pi.status.retryRecovered", "pi.status.retryFailed":
		if m.retry != nil {
			m.retry.Detail = ev.ToolDetail
			a.settleRetry(m, label, ev.StatusKey == "pi.status.retryFailed")
			return
		}
		a.addStatusItem(m, label, ev.ToolDetail)
	default:
		a.addStatusItem(m, label, ev.ToolDetail)
	}
}

func (a *App) settleRetry(m *Message, label string, failed bool) {
	m.retry.Label, m.retry.Failed, m.retry.Running, m.retry.Open = label, failed, false, false
	m.retry = nil
	m.retryNeedsResult = false
	updateToolGroupLabel(m.Tools)
}

func sameGoal(prev, next *agent.Goal) bool {
	return prev != nil && next != nil && prev.ID == next.ID && prev.Objective == next.Objective
}

func (a *App) applyGoalReport(t *Thread, msg *Message, ev agent.Event) {
	if t == nil || ev.SessionID == "" || ev.SessionID != t.SessionID {
		return
	}
	failed := ev.Err != ""
	if failed != t.goalUnsupported {
		t.goalUnsupported = failed
		if a.canSyncSignals() {
			bumpSig(t.sessionRev)
		}
	}
	prev, reported := t.goal, ev.Goal
	if reported == nil && prev == nil || reported != nil && prev != nil && *prev == *reported {
		return
	}
	now := time.Now()
	next := reported
	if next != nil {
		cp := *next
		next = &cp
	}
	same := sameGoal(prev, next)
	// Claude and OpenCode don't report elapsed time. Count only active turns.
	if same && next.TimeUsedSeconds == 0 && (t.Provider == ProviderClaude || t.Provider == ProviderOpenCode) {
		snapshot := *next
		snapshot.TimeUsedSeconds = t.goalSeconds(now)
		next = &snapshot
	}
	if !same || next.Status != "usageLimited" {
		t.resumeOnQuota = false
	}
	var saved *config.SavedGoal
	if next != nil {
		cp := config.SavedGoal(*next)
		saved = &cp
	}
	if updated, ok := a.commitThreadMutation(t, func(ws workspaceMutator) (core.Thread, error) {
		return ws.SetThreadGoal(context.Background(), t.ID, saved)
	}); !ok {
		return
	} else {
		applyThreadGoalView(t, updated)
	}
	// Render the committed canonical goal (including provider-specific time
	// preservation and normalization) as the basis for UI transitions.
	next = t.goal
	transition := !same || prev == nil || next == nil || prev.Status != next.Status
	if transition {
		t.pendingGoal = ""
		// Ignore accounting revisions. A new objective invalidates all old
		// controls, a status change only invalidates pending pause/resume.
		a.discardGoalControls(t, !same)
		if !same || next == nil || next.Status == "complete" {
			for _, pane := range a.Panes {
				if i := pane.threadTabIndex(t.ID); i >= 0 {
					pane.Tabs[i].goalExpanded = false
				}
			}
		}
	}
	t.goalAt = now
	check := same && next != nil && prev != nil && next.LastCheck != "" && next.Checks > prev.Checks
	// Accounting revisions don't affect the timeline. Rebuilding a whole
	// turn for each counter update can cancel unrelated pointer clicks.
	if !transition && !check {
		if a.canSyncSignals() {
			bumpSig(t.goalRev)
		}
		a.markChat()
		a.markSidebar()
		return
	}
	// A session restore is a snapshot, not work performed in the current reply.
	if msg != nil && !failed {
		if prev != nil && transition {
			if next == nil {
				a.addStatusItem(msg, a.t("goal.none"), prev.Objective)
			} else {
				a.addStatusItem(msg, a.t(goalStatusKey(t.Provider, next.Status)), next.Objective)
			}
		}
		if check {
			a.addStatusItem(msg, a.tf("goal.checkNumber", map[string]any{"count": next.Checks}), next.LastCheck)
		}
	}
	a.syncAgentEvent(t, msg, agent.EventGoal)
	a.markChat()
	a.markSidebar()
}

func (a *App) applySessionConfig(th *Thread, msg *Message, config *agent.SessionConfig) {
	if th == nil || config == nil {
		return
	}
	if updated, ok := a.commitThreadMutation(th, func(ws workspaceMutator) (core.Thread, error) {
		return ws.ApplyThreadSessionConfig(context.Background(), th.ID, *config)
	}); !ok {
		return
	} else {
		applyThreadSessionConfigView(th, updated)
	}
	if agent.UsesWorkspaceModes(agent.Provider(th.Provider)) && len(config.Modes) > 0 {
		key := modelCatalogKey{th.Provider, a.effectiveWorkDir(th)}
		catalog := a.workspaceCatalog(key, a.CLIStatus[agent.Provider(th.Provider)])
		catalog.modes = config.Modes
		a.publishWorkspaceModesUpdated(th.Provider, key.workDir, th.ID)
	}
	if config.Mode != "" {
		th.SessionMode = config.Mode
	}
	if window := config.ContextWindow; window != nil && th.Provider == ProviderCodeBuddy && msg != nil && msg.Usage != nil {
		if size := th.ContextWindow; size > 0 {
			msg.Usage.ContextWindow = size
		} else if parsed, err := strconv.Atoi(window.Current); err == nil && parsed > 0 {
			msg.Usage.ContextWindow = parsed
		}
	}
	a.markChat()
}

func (t *Thread) updateTasks(m *Message, tasks []agent.BackgroundTask) {
	t.tasks = tasks
	if m.Tools == nil {
		return
	}
	// A tool handed off to the provider is no longer foreground work.
	// Only a real tool result can say whether it failed or was stopped.
	for _, item := range m.Tools.Items {
		if !item.Running {
			continue
		}
		for _, task := range tasks {
			if matchesTask(item.ID, task) {
				item.Running, item.Meta = false, ""
				break
			}
		}
	}
	updateToolGroupLabel(m.Tools)
}

func (a *App) syncAgentEvent(th *Thread, msg *Message, kind agent.EventKind) {
	if !a.canSyncSignals() {
		return
	}
	setIfDiff(th.statusSig, th.Status)
	switch kind {
	case agent.EventText, agent.EventThinking, agent.EventToolUpdate:
		update := a.sig.streamMessages[msg]
		update.thread = th
		update.activity = update.activity || kind != agent.EventText
		a.sig.streamMessages[msg] = update
		a.sig.streamFrame.Start()
		return
	case agent.EventToolStart, agent.EventToolEnd,
		agent.EventToolDiscard, agent.EventStatus, agent.EventPlan, agent.EventTurnCompleted:
		bumpSig(msg.activityRev)
	case agent.EventLog:
		bumpSig(th.terminalRev)
	case agent.EventSession:
		bumpSig(th.terminalRev)
		bumpSig(th.sessionRev)
	case agent.EventSessionConfig:
		bumpSig(th.sessionRev)
		fallthrough
	case agent.EventUsage, agent.EventSuggestions:
		// Usage and suggestions only appear in the footer after the reply finishes.
		if msg != nil && !msg.ThinkingLive {
			bumpSig(th.turnRev)
		}
	case agent.EventCommands, agent.EventSessionInfo:
		bumpSig(th.sessionRev)
		return
	default:
		bumpSig(msg.activityRev)
		a.syncThreadTurn(th)
		return
	}
	bumpSig(th.outputRev)
}

func (a *App) enqueueMessage(t *Thread, msg QueuedMessage) {
	_, _ = a.addQueuedMessage(t, msg)
}

func slashCommandPrompt(t *Thread, prompt string) string {
	if t == nil {
		return prompt
	}
	name, args := agent.SplitSlashCommand(prompt)
	if name != "review" || t.Provider == ProviderCodex {
		return prompt
	}
	for _, command := range t.AvailableCommands {
		if command.Name == name && command.Builtin != "review" {
			return prompt
		}
	}
	const reviewPrompt = "Review the changes on the current branch. Report actionable findings with file and line references where available. Do not edit files."
	if args != "" {
		return reviewPrompt + "\n\n" + args
	}
	return reviewPrompt
}

// applyStreamFixtureEventForTest is a UI-only stream fixture helper that feeds
// one synthetic agent event into a transient view. Production turns route
// through *core.Engine and re-render from canonical workspace reads.
func (a *App) applyStreamFixtureEventForTest(th *Thread, msg *Message, ev agent.Event, beforeDiffSnap map[string]string, hasDiffBaseline bool) {
	a.applyStreamFixtureEvent(th, msg, ev, turnDiffBaseline{Snap: beforeDiffSnap, Valid: hasDiffBaseline})
}

func applyThreadGoalView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	if src.Goal != nil {
		g := agent.Goal(*src.Goal)
		th.goal = &g
	} else {
		th.goal = nil
	}
}

func applyThreadSessionConfigView(th *Thread, src core.Thread) {
	if th == nil {
		return
	}
	th.ServiceTier = src.ServiceTier
	th.ServiceTiers = slices.Clone(src.ServiceTiers)
	th.CurrentTier = src.CurrentTier
	th.ContextOptions = cloneContextWindowConfig(src.ContextOptions)
	th.ContextWindow = src.ContextWindow
}
