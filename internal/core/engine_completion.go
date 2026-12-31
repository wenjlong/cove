package core

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"cove/internal/harness"
)

func (e *Engine) applyCompletion(threadID, assistantID string, run *activeRun, completion harness.Completion) {
	e.mu.Lock()
	if e.activeRuns[threadID] != run {
		e.mu.Unlock()
		return
	}
	th := e.findThreadLocked(threadID)
	if th == nil || len(th.Messages) == 0 {
		e.mu.Unlock()
		return
	}
	msg := &th.Messages[len(th.Messages)-1]
	if msg.ID != assistantID {
		e.mu.Unlock()
		return
	}
	var publishKind string
	var publishPayload any
	var cancelQuestions []Questionnaire
	switch completion.Outcome {
	case harness.OutcomeFailed:
		run.outcome = harness.OutcomeFailed
		errText := firstNonEmptyStr(completion.Err, completion.Reason)
		if errText == "" {
			errText = "agent turn failed"
		}
		run.errText = errText
		cancelQuestions = e.applyFailureLocked(threadID, th, msg)
		if strings.TrimSpace(errText) != "" {
			if msg.Text != "" {
				msg.Text += "\n\n"
			}
			msg.Text += "Error: " + errText
		}
		th.Snippet = "执行失败: " + truncate(errText, 48)
		publishKind = "thread.error"
		publishPayload = map[string]any{"thread_id": threadID, "message_id": assistantID, "error": errText}
	case harness.OutcomeCancelled:
		if run.outcome == "" {
			run.outcome = harness.OutcomeCancelled
		}
		if completion.Reason != "" {
			run.reason = strings.TrimSpace(completion.Reason)
		}
		if msg.Outcome == "" {
			msg.Outcome = string(run.outcome)
		}
	case harness.OutcomeInterrupted:
		if run.outcome == "" {
			run.outcome = harness.OutcomeInterrupted
		}
		if completion.Reason != "" {
			run.reason = strings.TrimSpace(completion.Reason)
		}
		if msg.Outcome == "" {
			msg.Outcome = string(run.outcome)
		}
	default:
		if run.outcome == "" {
			if completion.Reason != "" {
				run.reason = strings.TrimSpace(completion.Reason)
			}
		} else if msg.Outcome == "" {
			msg.Outcome = string(run.outcome)
		}
	}
	th.UpdatedAt = time.Now().UTC()
	if publishKind == "thread.error" {
		e.bumpMessageRevision(threadID, assistantID)
	}
	e.mu.Unlock()
	cancelQuestionInteractions(cancelQuestions)
	if publishKind != "" {
		e.deltas.flushThread(threadID)
		e.publishEvent(publishKind, publishPayload)
	}
}

func (e *Engine) applyFailureLocked(threadID string, th *Thread, msg *Message) []Questionnaire {
	msg.Outcome = string(harness.OutcomeFailed)
	msg.IsStreaming = false
	removedQuestions := slices.Clone(msg.Questions)
	cancelPendingQuestions(removedQuestions)
	msg.Questions = nil
	if len(removedQuestions) > 0 {
		e.recordSkippedQuestionsLocked(threadID, msg, removedQuestions)
	}
	th.Status = "ready"
	return removedQuestions
}

func (e *Engine) applyTurnBeginError(threadID, assistantID string, err error) {
	e.mu.Lock()
	th := e.findThreadLocked(threadID)
	run := e.activeRuns[threadID]
	if th == nil || len(th.Messages) == 0 || run == nil || run.messageID != assistantID {
		e.mu.Unlock()
		return
	}
	msg := &th.Messages[len(th.Messages)-1]
	if msg.ID != assistantID {
		e.mu.Unlock()
		return
	}
	errText := "agent turn failed"
	if err != nil {
		errText = err.Error()
	}
	run.outcome = harness.OutcomeFailed
	run.errText = errText
	cancelQuestions := e.applyFailureLocked(threadID, th, msg)
	if errText != "" {
		if msg.Text != "" {
			msg.Text += "\n\n"
		}
		msg.Text += "Error: " + errText
	}
	th.Snippet = "执行失败: " + truncate(errText, 48)
	th.UpdatedAt = time.Now().UTC()
	e.bumpMessageRevision(threadID, assistantID)
	e.mu.Unlock()
	cancelQuestionInteractions(cancelQuestions)
	e.deltas.flushThread(threadID)
	e.publishEvent("thread.error", map[string]any{"thread_id": threadID, "error": errText})
}
func (e *Engine) finishTurn(threadID string, run *activeRun) {
	e.mu.Lock()
	if e.activeRuns[threadID] != run {
		e.mu.Unlock()
		// A stopped run may have made edits before its process exited.
		_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)
		return
	}
	delete(e.activeRuns, threadID)
	th := e.findThreadLocked(threadID)
	if th == nil {
		e.mu.Unlock()
		return
	}
	threadSnap := cloneThreadForRollback(th)
	prevApprovals := cloneApprovalsForRollback(e.approvals)
	cleanupApprovals := e.clearRunApprovalsLocked(threadID, run.messageID)
	// A failed or explicitly cancelled turn leaves its follow-ups paused.
	advance := !e.closed && len(th.queue) > 0 && run.outcome == "" && th.Status == "running" && !e.hasPendingApprovalLocked(threadID)
	message := &th.Messages[len(th.Messages)-1]
	if !advance && (th.Status == "running" || len(message.Questions) > 0 && th.Status == "waiting" && !e.hasPendingApprovalLocked(threadID)) {
		th.Status = "ready"
	}
	message.IsStreaming = false
	if message.Outcome == "" {
		message.Outcome = string(run.outcome)
	}
	if message.WorkDuration == "" && !run.startedAt.IsZero() {
		sec := max(1, int(time.Since(run.startedAt).Seconds()))
		if sec >= 60 {
			message.WorkDuration = fmt.Sprintf("%dm %ds", sec/60, sec%60)
		} else {
			message.WorkDuration = fmt.Sprintf("%ds", sec)
		}
	}
	for _, q := range message.Questions {
		if (!q.Async || run.outcome != "" || advance) && q.response != nil && q.response.Pending() {
			q.response.Reply(nil)
		}
	}
	var keptQuestions []Questionnaire
	var removedQuestions []Questionnaire
	for _, q := range message.Questions {
		if !q.Async || run.outcome != "" || advance {
			removedQuestions = append(removedQuestions, q)
		} else {
			keptQuestions = append(keptQuestions, q)
		}
	}
	message.Questions = keptQuestions
	if len(removedQuestions) > 0 {
		appendSkippedQuestions(message, removedQuestions)
	}
	adapterQuestionsToCancel := slices.Clone(removedQuestions)
	th.UpdatedAt = time.Now().UTC()
	var (
		next         queuedMessage
		hasNext      bool
		notification *ThreadNotification
		saveErr      error
		thSnap       Thread
		runCount     int
		pendCount    int
		notifier     = e.notifier
	)
	if advance {
		next = th.queue[0]
		th.queue = slices.Delete(th.queue, 0, 1)
		hasNext = true
	} else {
		if run.outcome != harness.OutcomeCancelled {
			th.Unread = true
			if notifier != nil {
				var n ThreadNotification
				if run.outcome == "" {
					if parsed, ok := harness.ExtractQuestionPrompt(message.Text); ok &&
						message.Role == "assistant" {
						q := Questionnaire{ID: message.ID + "-text", Items: parsed.Questions}
						n = ThreadNotification{
							Kind:     ThreadNotificationQuestion,
							Thread:   cloneThread(th, false),
							Message:  cloneNotificationMessage(*message),
							Question: cloneNotificationQuestion(q),
						}
					} else if len(message.Questions) > 0 {
						// Async questions were already announced when raised; a
						// pending follow-up still suppresses a completion alert.
					} else {
						n = ThreadNotification{
							Kind:    ThreadNotificationCompleted,
							Thread:  cloneThread(th, false),
							Message: cloneNotificationMessage(*message),
						}
					}
				} else {
					kind := ThreadNotificationFailed
					if run.outcome == harness.OutcomeInterrupted {
						kind = ThreadNotificationInterrupted
					}
					n = ThreadNotification{
						Kind:      kind,
						Thread:    cloneThread(th, false),
						Message:   cloneNotificationMessage(*message),
						ErrorText: run.errText,
						Reason:    run.reason,
					}
				}
				if n.Kind != "" {
					notification = &n
				}
			}
		}
	}
	saveErr = e.commitThreadLocked(th, threadSnap, true)
	if saveErr != nil {
		e.activeRuns[threadID] = run
		e.approvals = prevApprovals
		e.mu.Unlock()
		return
	}
	e.bumpMessageRevision(threadID, message.ID)
	thSnap = cloneThread(th, false)
	runCount, pendCount = e.countsLocked()
	e.mu.Unlock()
	rejectCleanupApprovals(cleanupApprovals)
	cancelQuestionInteractions(adapterQuestionsToCancel)

	if advance {
		// Finish the desktop turn hooks for the completed run before starting
		// the queued follow-up so its inline diff card and finish sidecars are
		// attached to the right message.
		if run.afterTurn != nil {
			run.afterTurn()
		}
		e.deltas.flushThread(threadID)
		if e.onTurnFinish != nil {
			e.onTurnFinish(threadID, run.messageID, run.outcome)
		}
		e.mu.Lock()
		cur := e.findThreadLocked(threadID)
		canStart := cur != nil && !e.closed && cur.Status == "running" && !e.hasPendingApprovalLocked(threadID)
		if !canStart {
			if cur != nil && hasNext {
				cur.queue = append([]queuedMessage{next}, cur.queue...)
				if err := e.persistLocked(); err != nil {
					cur.queue = cur.queue[1:]
				}
			}
			e.mu.Unlock()
			return
		}
		startErr := e.startTurnLocked(e.closeCtx, cur, next.message, next.input, next.attachments, false, nil)
		if startErr == nil && run.journal != nil && run.journalRunner != nil {
			run.journalRunner.Acknowledge(run.journal.ID)
		}
		return
	}

	if run.journal != nil && run.journalRunner != nil {
		run.journalRunner.Acknowledge(run.journal.ID)
	}
	if run.afterTurn != nil {
		run.afterTurn()
	}
	// Refresh git diffs asynchronously after turn finishes.
	_, _ = e.RefreshThreadDiffs(e.closeCtx, threadID)

	e.deltas.flushThread(thSnap.ID)
	e.publishEvent("thread.finished", map[string]any{
		"thread_id": thSnap.ID,
		"status":    thSnap.Status,
		"snippet":   thSnap.Snippet,
	})
	if notifier != nil {
		notifier.OnThreadStatusChanged(thSnap, runCount, pendCount)
	}
	if e.onTurnFinish != nil {
		e.onTurnFinish(thSnap.ID, run.messageID, run.outcome)
	}
	if notification != nil && notifier != nil {
		notifier.OnThreadNotification(*notification)
	}
}
