package core

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/config"
	"cove/internal/harness"
	"cove/internal/i18n"
)

func (e *Engine) publishEvent(kind string, payload any) Event {
	e.recordEventRevision(kind, payload)
	ev := e.bus.Publish(kind, payload)
	e.mu.RLock()
	obs := e.observer
	e.mu.RUnlock()
	if obs != nil {
		obs(ev)
	}
	return ev
}

func (e *Engine) localize(key string) string {
	e.mu.RLock()
	fn := e.localizer
	locale := e.prefs.Locale
	e.mu.RUnlock()
	if fn != nil {
		if val := strings.TrimSpace(fn(key)); val != "" {
			return val
		}
	}
	return i18n.T(locale, key)
}

func (e *Engine) localizeLocked(key string) string {
	if e.localizer != nil {
		if val := strings.TrimSpace(e.localizer(key)); val != "" {
			return val
		}
	}
	return i18n.T(e.prefs.Locale, key)
}

func sessionTitleText(raw string) string {
	title := strings.Join(strings.Fields(raw), " ")
	if len([]rune(title)) <= 48 {
		return title
	}
	return string([]rune(title)[:48]) + "…"
}

func (e *Engine) applyEngineEvent(threadID, assistantID string, ev harness.Event) {
	if requested, ok := ev.(harness.InteractionRequested); ok && requested.Request.Kind == harness.InteractionApproval && requested.Request.Approval != nil {
		req := requested.Request
		toolName, cmd := approvalToolAndCommand(*req.Approval)
		var adapter harness.Adapter
		var journalBacked bool
		e.mu.RLock()
		if run := e.activeRuns[threadID]; run != nil {
			adapter = run.adapter
			journalBacked = run.journal != nil
		}
		e.mu.RUnlock()
		if journalBacked {
			adapter = nil
		}
		ref := req.Ref
		registered := e.registerApprovalWithInteraction(threadID, assistantID, ref.ID, toolName, cmd, req.Approval.ToolID, &ref, adapter)
		if !registered && adapter != nil {
			// Never leave an adapter approval request hanging when canonical
			// registration fails (for example after Engine close).
			go rejectOutOfBandInteraction(func(response harness.InteractionResponse) (harness.ResolutionStatus, error) {
				return adapter.ResolveInteraction(context.Background(), ref, response)
			}, req)
		}
		return
	}
	if closed, ok := ev.(harness.InteractionClosed); ok {
		e.applyInteractionClosed(closed.Ref)
		return
	}

	e.mu.Lock()
	run := e.activeRuns[threadID]
	if run == nil || run.messageID != assistantID {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	if th == nil || len(th.Messages) == 0 {
		e.mu.Unlock()
		return
	}
	msg := &th.Messages[len(th.Messages)-1]
	threadSnap := cloneThreadForRollback(th)

	var pubKind string
	var pubPayload any
	var persistIndex, persistTranscript bool
	var (
		planHook       []PlanStep
		planHookSet    bool
		tasksHook      []harness.BackgroundTask
		tasksSet       bool
		goalHook       *harness.Goal
		goalHookErr    string
		goalHookSet    bool
		toolHook       ToolCall
		toolHookSet    bool
		questionNotify *Questionnaire
	)

	switch typed := ev.(type) {
	case harness.SessionBound:
		if typed.Session.ID != "" && applyThreadSessionLocked(th, typed.Session.ID, false) {
			persistIndex = true
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case harness.SessionConfigChanged:
		sessionMatches := typed.Session.ID == th.SessionID
		if typed.Session.ID == "" && th.SessionID == "" {
			sessionMatches = true
		}
		if sessionMatches {
			changed := applyThreadSessionConfigLocked(e, th, typed)
			msgDirty := false
			if typed.ContextWindow != nil && msg.Usage != nil && th.ContextWindow > 0 && msg.Usage.ContextWindow != th.ContextWindow {
				msg.Usage.ContextWindow = th.ContextWindow
				msgDirty = true
				changed = true
			}
			if changed {
				if msgDirty {
					persistTranscript = true
				}
				persistIndex = true
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case harness.CommandsChanged:
		commands := slashCommandsFromHarness(typed.Commands)
		th.AvailableCommands = append([]harness.SlashCommand{}, commands...)
		e.recordCachedCommandsLocked(th.Provider, th.WorktreePath, commands)
		persistIndex = true
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case harness.UsageUpdated:
		usage := typed.Usage
		ctxUsed := usage.ContextUsed
		ctxWin := usage.ContextWindow
		if ctxWin == 0 && th.ContextWindow > 0 {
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
		msg.Usage = &config.SavedUsage{
			InputTokens:    usage.InputTokens,
			OutputTokens:   usage.OutputTokens,
			CachedTokens:   usage.CachedTokens,
			ThinkingTokens: usage.ThinkingTokens,
			TotalTokens:    usage.TotalTokens,
			ContextUsed:    ctxUsed,
			ContextWindow:  ctxWin,
			CostUSD:        usage.CostUSD,
		}
		if ctxUsed > 0 {
			th.ContextUsed = ctxUsed
		}
		if ctxWin > 0 {
			th.ContextWindow = ctxWin
		}
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case harness.SuggestionsUpdated:
		if len(typed.Suggestions) > 0 {
			msg.Suggestions = slices.Clone(typed.Suggestions)
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case harness.BackgroundTasksChanged:
		th.Tasks = slices.Clone(typed.Tasks)
		tasksHook = slices.Clone(th.Tasks)
		tasksSet = true
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case harness.SessionInfo:
		sessionMatches := typed.Session == nil || typed.Session.ID == "" || typed.Session.ID == th.SessionID
		if sessionMatches {
			if title := sessionTitleText(typed.Title); title != "" && title != th.Title {
				th.Title = title
				persistIndex = true
				if th.customTitle == "" {
					pubKind = "thread.updated"
					pubPayload = map[string]string{"thread_id": threadID}
				}
			}
		}
	case harness.ReasoningDelta:
		if run.applyReasoning(msg, typed) {
			pubKind = "message.thinking"
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "text": strings.TrimSpace(typed.Text)}
		}
	case harness.TextDelta:
		run.applyText(msg, typed)
		th.Snippet = truncate(strings.TrimSpace(msg.Text), 64)
		pubKind = "message.delta"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": typed.Text}
	case harness.InteractionRequested:
		req := typed.Request
		if req.Kind == harness.InteractionQuestion && req.Question != nil {
			var ref *harness.InteractionRef
			if req.Ref.ID != "" {
				copied := req.Ref
				ref = &copied
			}
			adapter := run.adapter
			if run.journal != nil {
				// Journal runs keep their detached control seam (#68 migrates it).
				adapter = nil
			}
			if adapter == nil && run.journal == nil && req.Ref.Harness != "" {
				if resolved, err := e.resolveHarness(string(req.Ref.Harness)); err == nil {
					adapter = resolved
				}
			}
			var journalResponder harness.QuestionResponder
			if adapter == nil && ref != nil && run.journalQuestions != nil {
				journalResponder = run.journalQuestions[ref.ID]
				if journalResponder == nil {
					journalResponder = run.journalQuestions[req.Ref.ID]
				}
			}
			q, added := e.applyQuestionRequestLocked(th, msg, req.Question, ref, adapter, journalResponder, "", len(msg.Text))
			if added {
				questionNotify = &q
				th.Unread = true
				persistTranscript = true
				persistIndex = true
			}
			if len(req.Question.Items) > 0 {
				pubKind = "question.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case harness.PlanUpdated:
		steps := make([]PlanStep, 0, len(typed.Steps))
		for i, st := range typed.Steps {
			steps = append(steps, PlanStep{
				ID:     fmt.Sprintf("step-%d", i+1),
				Title:  st.Title,
				Status: st.Status,
			})
		}
		msg.PlanSteps = steps
		planHook = slices.Clone(steps)
		planHookSet = true
		pubKind = "message.plan"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "plan_steps": steps}
	case harness.ToolEvent:
		if tool, ok := run.applyTool(msg, typed); ok {
			switch typed.Phase {
			case harness.ToolStarted:
				th.Snippet = "执行 " + truncate(tool.Label, 48)
				pubKind = "tool.started"
			case harness.ToolUpdated:
				pubKind = "tool.updated"
			case harness.ToolFinished:
				pubKind = "tool.finished"
				toolHook = tool
				toolHookSet = true
			}
			pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "tool": tool}
		}
	case harness.ToolDiscarded:
		msg.Tools = slices.DeleteFunc(msg.Tools, func(tool ToolCall) bool { return tool.ID == typed.ID })
		pubKind = "thread.updated"
		pubPayload = map[string]string{"thread_id": threadID}
	case harness.StatusNote:
		label := strings.TrimSpace(typed.Text)
		if typed.Key != "" {
			label = i18n.Tf(e.prefs.Locale, typed.Key, typed.Args)
		}
		if label != "" {
			run.appendActivity(msg, ToolCall{ID: "status-" + randomHex(6), Kind: "status", Label: label, Output: typed.Detail})
			pubKind = "thread.updated"
			pubPayload = map[string]string{"thread_id": threadID}
		}
	case harness.GoalChanged:
		if typed.Session != nil && typed.Session.ID != "" && typed.Session.ID == th.SessionID {
			goalHookSet = true
			goalHookErr = typed.Err
			if typed.Goal != nil {
				copy := *typed.Goal
				goalHook = &copy
			}
			var next *config.SavedGoal
			if typed.Goal != nil {
				cp := config.SavedGoal(*typed.Goal)
				next = &cp
			}
			if applyThreadGoalLocked(th, next) {
				persistIndex = true
				pubKind = "thread.updated"
				pubPayload = map[string]string{"thread_id": threadID}
			}
		}
	case harness.GoalUnsupported:
		run.outcome = harness.OutcomeFailed
		fallback := i18n.T(e.prefs.Locale, "goal.tuiOnly")
		msg.Text = fallback
		th.Snippet = truncate(fallback, 64)
		pubKind = "message.delta"
		pubPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "delta": fallback}
	}
	th.UpdatedAt = time.Now().UTC()
	if persistTranscript || persistIndex {
		if err := e.commitThreadLocked(th, threadSnap, persistTranscript); err != nil {
			e.mu.Unlock()
			return
		}
	}
	e.bumpMessageRevision(threadID, assistantID)
	evObs := e.eventObserver
	planObs := e.onPlan
	tasksObs := e.onBackgroundTasks
	goalObs := e.onGoal
	toolObs := e.onToolFinished
	notifier := e.notifier
	var notifyThread Thread
	var notifyMessage Message
	if questionNotify != nil {
		notifyThread = cloneThread(th, false)
		notifyMessage = cloneNotificationMessage(*msg)
		questionCopy := cloneNotificationQuestion(*questionNotify)
		questionNotify = &questionCopy
	}
	e.mu.Unlock()

	if evObs != nil {
		evObs(threadID, assistantID, cloneHarnessEvent(ev))
	}
	if planHookSet && planObs != nil {
		planObs(threadID, assistantID, slices.Clone(planHook))
	}
	if tasksSet && tasksObs != nil {
		tasksObs(threadID, slices.Clone(tasksHook))
	}
	if goalHookSet && goalObs != nil {
		var copy *harness.Goal
		if goalHook != nil {
			g := *goalHook
			copy = &g
		}
		goalObs(threadID, assistantID, copy, goalHookErr)
	}
	if toolHookSet && toolObs != nil {
		toolObs(threadID, assistantID, toolHook)
	}

	if pubKind == "message.delta" {
		if payload, ok := pubPayload.(map[string]any); ok {
			if delta, _ := payload["delta"].(string); delta != "" {
				e.deltas.add(threadID, assistantID, delta)
				return
			}
		}
	}
	if pubKind != "" {
		e.deltas.flushThread(threadID)
		e.publishEvent(pubKind, pubPayload)
	}
	if questionNotify != nil && notifier != nil {
		notifier.OnThreadNotification(ThreadNotification{
			Kind:             ThreadNotificationQuestion,
			Thread:           notifyThread,
			Message:          notifyMessage,
			Question:         *questionNotify,
			QuestionOptional: questionNotify.Async,
		})
	}
}

func (e *Engine) countsLocked() (running int, pending int) {
	for _, t := range e.threads {
		if t.Status == "running" || t.Status == "waiting" {
			running++
		}
	}
	for _, a := range e.approvals {
		if a.Decision == "" {
			pending++
		}
	}
	return running, pending
}
